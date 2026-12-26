package handlers_test

// Whose word an account's address is, end to end: a person asks for another
// address on their own page (handlers.AuthSelf.UpdateProfile) and somebody
// with that address signs in through SSO (the oidc driver against a fake
// identity provider, on the same store); and an account an earlier version let
// write its address (dbtest.OwnAddress).
//
// Red before the rule: Bob's account was given to Alice's identity, and made
// an administrator.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth"
	authlocal "github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/auth/drivers/oidc"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
	"github.com/brf-tech/filex/backend/internal/testutil/fakeidp"
)

type ownAddressFix struct {
	store db.Store
	idp   *fakeidp.IdP
	drv   *oidc.Driver
}

func newOwnAddressFix(t *testing.T, extra map[string]any) ownAddressFix {
	t.Helper()
	_, store := testutil.NewTestDB(t)
	idp := fakeidp.New(t)
	drv := oidc.New(store)
	cfg := map[string]any{"issuer": idp.Issuer(), "client_id": "filex", "client_secret": "s3cret",
		"redirect_url": "https://files.example.test/api/auth/oidc/callback", "role_claim": "groups", "admin_group": "filex-admins"}
	for k, v := range extra {
		cfg[k] = v
	}
	require.NoError(t, drv.Init(context.Background(), cfg))
	return ownAddressFix{store: store, idp: idp, drv: drv}
}

// sso is one browser sign-in through the identity provider, which says the
// address is verified and the person is in the administrators' group unless
// told otherwise.
func (f ownAddressFix) sso(t *testing.T, email, sub string, groups ...any) (*model.User, error) {
	t.Helper()
	f.idp.SignIn(email, sub)
	f.idp.SetExtraClaims(map[string]any{"email_verified": true, "groups": append([]any{}, groups...)})
	start := httptest.NewRecorder()
	require.NoError(t, f.drv.StartFlow(start, httptest.NewRequest(http.MethodGet, "/api/auth/oidc/start", nil)))
	cb := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/callback", nil)
	for _, c := range start.Result().Cookies() {
		cb.AddCookie(c)
		if c.Name == "filex_oidc_state" {
			cb.URL.RawQuery = url.Values{"code": {"any"}, "state": {c.Value}}.Encode()
		}
	}
	require.NotEmpty(t, cb.URL.RawQuery)
	u, _, err := f.drv.HandleCallback(httptest.NewRecorder(), cb)
	return u, err
}

// personPassword is the password of every account person makes.
const personPassword = "Own-Pa55-word!"

// setOwnAddress is the person's own PATCH /api/auth/profile.
func (f ownAddressFix) setOwnAddress(t *testing.T, id int64, email string) *httptest.ResponseRecorder {
	t.Helper()
	u, err := f.store.GetUser(context.Background(), id)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPatch, "/api/auth/profile", strings.NewReader(`{"email":"`+email+`","current_password":"`+personPassword+`"}`))
	rec := httptest.NewRecorder()
	handlers.NewAuthSelf(f.store).UpdateProfile(rec, req.WithContext(auth.WithUser(req.Context(), u)))
	return rec
}

func (f ownAddressFix) person(t *testing.T, email string) *model.User {
	t.Helper()
	hash, err := authlocal.HashPassword(personPassword)
	require.NoError(t, err)
	u, err := f.store.CreateUser(context.Background(), email, hash, model.RoleUser, "en", model.TimezoneUnset)
	require.NoError(t, err)
	return u
}

func (f ownAddressFix) now(t *testing.T, id int64) *model.User {
	t.Helper()
	u, err := f.store.GetUser(context.Background(), id)
	require.NoError(t, err)
	return u
}

// An address nobody else has: whoever signs in with their own gets their own
// account, and the role the group gives is theirs alone.
func TestOwnAddress_AnAddressOfNobodyChangesNothingForAnybody(t *testing.T) {
	f := newOwnAddressFix(t, nil)
	bob := f.person(t, "bob@example.test")
	require.Equal(t, http.StatusOK, f.setOwnAddress(t, bob.ID, "nobody@example.test").Code)

	alice, err := f.sso(t, "alice@example.test", "sub-alice", "filex-admins")
	require.NoError(t, err)
	assert.NotEqual(t, bob.ID, alice.ID)
	assert.Equal(t, model.RoleAdmin, f.now(t, alice.ID).Role)
	assert.Equal(t, model.RoleUser, f.now(t, bob.ID).Role)
}

// The address of an account that exists: refused to the one who writes it,
// and its owner keeps signing in to it.
func TestOwnAddress_AnotherAccountsAddressIsRefused(t *testing.T) {
	f := newOwnAddressFix(t, nil)
	alice, bob := f.person(t, "alice@example.test"), f.person(t, "bob@example.test")
	require.Equal(t, http.StatusConflict, f.setOwnAddress(t, bob.ID, "alice@example.test").Code)

	got, err := f.sso(t, "alice@example.test", "sub-alice", "filex-admins")
	require.NoError(t, err)
	assert.Equal(t, alice.ID, got.ID, "an address an administrator wrote still finds its account")
	assert.Equal(t, model.RoleAdmin, f.now(t, alice.ID).Role)
	assert.Equal(t, model.RoleUser, f.now(t, bob.ID).Role)
}

// ⚠⚠ Asking for the address of somebody with no account yet gives nobody
// anything: the account keeps its own, and that person's first sign-in opens
// an account of their own, with the role their group gives.
func TestOwnAddress_AnAddressThatWasOnlyAskedForIsStillItsOwners(t *testing.T) {
	f := newOwnAddressFix(t, nil)
	bob := f.person(t, "bob@example.test")
	rec := f.setOwnAddress(t, bob.ID, "alice@example.test")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"email_change":{"email":"alice@example.test","mailed":false`, "the answer says what waits")
	assert.Equal(t, "bob@example.test", f.now(t, bob.ID).Email)

	alice, err := f.sso(t, "alice@example.test", "sub-alice", "filex-admins")
	require.NoError(t, err)
	assert.NotEqual(t, bob.ID, alice.ID, "signed in to the account of whoever asked for the address")
	assert.Equal(t, model.RoleAdmin, f.now(t, alice.ID).Role)
	after := f.now(t, bob.ID)
	assert.Equal(t, model.RoleUser, after.Role)
	assert.False(t, after.SSOLinked)
}

// ⚠⚠ The same person and an account an earlier version let write their
// address: they are refused, with a reason they can act on, and the account is
// neither bound nor raised.
func TestOwnAddress_AnAccountIsNotGivenAwayByAnAddressItsUserWrote(t *testing.T) {
	for _, tc := range []struct {
		name   string
		extra  map[string]any
		groups []any
	}{
		{"an administrator at the identity provider", nil, []any{"filex-admins"}},
		// Withholding the role alone would leave two people in one account.
		{"an ordinary person", nil, nil},
		{"a provider whose addresses are trusted", map[string]any{"trust_email": true}, []any{"filex-admins"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newOwnAddressFix(t, tc.extra)
			bob := f.person(t, "bob@example.test")
			dbtest.OwnAddress(t, f.store, bob.ID, "alice@example.test")

			got, err := f.sso(t, "alice@example.test", "sub-alice", tc.groups...)
			require.Error(t, err, "signed in to the account of whoever wrote the address")
			assert.Nil(t, got)
			assert.Equal(t, "address_unconfirmed", auth.SSOReason(err))
			after := f.now(t, bob.ID)
			assert.Equal(t, model.RoleUser, after.Role, "the group's role went to the wrong person")
			assert.Empty(t, after.OIDCSubject)
			assert.False(t, after.SSOLinked)

			// The administrator reads why, and about which account.
			rows, err := f.store.ListAuditRecent(context.Background(), 50)
			require.NoError(t, err)
			var row *model.AuditEntry
			for _, r := range rows {
				if r.Action == "auth.first_login_refused" {
					row = r
				}
			}
			require.NotNil(t, row, "a refused sign-in leaves an audit row")
			assert.Equal(t, "address_unconfirmed", row.Metadata["reason"])
			assert.Equal(t, itoa(bob.ID), row.TargetID)
			assert.Equal(t, "alice@example.test", row.Metadata["email"])
		})
	}
}

// An account that is already bound is found by its bind: its person goes on
// changing their address as they like.
func TestOwnAddress_ABoundAccountKeepsSigningIn(t *testing.T) {
	f := newOwnAddressFix(t, nil)
	alice, err := f.sso(t, "alice@example.test", "sub-alice")
	require.NoError(t, err)
	require.NoError(t, f.store.UpdateUserEmail(context.Background(), alice.ID, "alice.new@example.test"))
	again, err := f.sso(t, "alice@example.test", "sub-alice")
	require.NoError(t, err)
	assert.Equal(t, alice.ID, again.ID)
}

// Confirmed by an administrator, the account is its person's as before; what
// it had stays (the bind changes neither its password nor its keys).
func TestOwnAddress_ConfirmedItIsBoundAsBefore(t *testing.T) {
	f := newOwnAddressFix(t, nil)
	ctx := context.Background()
	alice := f.person(t, "alice.old@example.test")
	dbtest.OwnAddress(t, f.store, alice.ID, "alice@example.test")
	assert.True(t, f.now(t, alice.ID).EmailUnconfirmed)
	_, err := f.sso(t, "alice@example.test", "sub-alice")
	require.Error(t, err)

	ok, err := f.store.ConfirmUserEmail(ctx, alice.ID, "somebody.else@example.test")
	require.NoError(t, err)
	assert.False(t, ok, "an address the account does not have confirms nothing")
	assert.True(t, f.now(t, alice.ID).EmailUnconfirmed)

	ok, err = f.store.ConfirmUserEmail(ctx, alice.ID, "alice@example.test")
	require.NoError(t, err)
	require.True(t, ok)
	got, err := f.sso(t, "alice@example.test", "sub-alice")
	require.NoError(t, err)
	assert.Equal(t, alice.ID, got.ID)
	after := f.now(t, alice.ID)
	assert.True(t, after.SSOLinked)
	assert.Equal(t, alice.PasswordHash, after.PasswordHash)
}

// An administrator's own word is an administrator's; an account opened for an
// address the provider did not verify carries nobody's.
func TestOwnAddress_WhoseWordItIs(t *testing.T) {
	f := newOwnAddressFix(t, nil)
	ctx := context.Background()
	boss := f.person(t, "boss@example.test")
	require.NoError(t, f.store.UpdateUserRole(ctx, boss.ID, model.RoleAdmin))
	require.Equal(t, http.StatusOK, f.setOwnAddress(t, boss.ID, "chief@example.test").Code)
	assert.Equal(t, "chief@example.test", f.now(t, boss.ID).Email, "an administrator's own word is enough")
	assert.False(t, f.now(t, boss.ID).EmailUnconfirmed)

	// The same address again is no change.
	bob := f.person(t, "bob@example.test")
	require.Equal(t, http.StatusOK, f.setOwnAddress(t, bob.ID, "bob@example.test").Code)
	assert.False(t, f.now(t, bob.ID).EmailUnconfirmed)

	// And the administrator's writes clear the mark.
	dbtest.OwnAddress(t, f.store, bob.ID, "bob2@example.test")
	require.NoError(t, f.store.UpdateUserEmail(ctx, bob.ID, "bob3@example.test"))
	assert.False(t, f.now(t, bob.ID).EmailUnconfirmed)

	f.idp.SignIn("eve@example.test", "sub-eve")
	f.idp.SetExtraClaims(map[string]any{"email_verified": false})
	start := httptest.NewRecorder()
	require.NoError(t, f.drv.StartFlow(start, httptest.NewRequest(http.MethodGet, "/api/auth/oidc/start", nil)))
	cb := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/callback", nil)
	for _, c := range start.Result().Cookies() {
		cb.AddCookie(c)
		if c.Name == "filex_oidc_state" {
			cb.URL.RawQuery = url.Values{"code": {"any"}, "state": {c.Value}}.Encode()
		}
	}
	_, _, err := f.drv.HandleCallback(httptest.NewRecorder(), cb)
	assert.Equal(t, "account_pending", auth.SSOReason(err))
	eve, err := f.store.GetUserByEmail(ctx, "eve@example.test")
	require.NoError(t, err)
	assert.True(t, eve.EmailUnconfirmed)
}

// ── a sign-up ───────────────────────────────────────────────────────────────

// A sign-up picks its address: until the mailed link is opened nobody is given
// the account by it, whether it opened at once or an administrator let it in.
func TestOwnAddress_ASignUpsAddressIsItsOwnWordUntilTheLink(t *testing.T) {
	ctx := context.Background()
	open := newSignupFix(t, on(auth.RegistrationSetting, true), on(auth.RegistrationApprovalSetting, false), on(auth.RegistrationVerifySetting, false))
	require.Equal(t, "active", statusOf(t, open.signUp(t, map[string]any{"email": "ada@example.test", "password": signupPassword})))
	u, err := open.store.GetUserByEmail(ctx, "ada@example.test")
	require.NoError(t, err)
	assert.True(t, u.EmailUnconfirmed)

	held := newSignupFix(t, on(auth.RegistrationSetting, true), on(auth.RegistrationVerifySetting, false))
	require.Equal(t, "pending_approval", statusOf(t, held.signUp(t, map[string]any{"email": "ada@example.test", "password": signupPassword})))
	u, err = held.store.GetUserByEmail(ctx, "ada@example.test")
	require.NoError(t, err)
	require.NoError(t, held.store.SetUserEnabled(ctx, u.ID, true))
	u, err = held.store.GetUser(ctx, u.ID)
	require.NoError(t, err)
	assert.True(t, u.EmailUnconfirmed, "letting somebody in does not say whose the address is")

	mailed := newSignupFix(t, on(auth.RegistrationSetting, true), on(auth.RegistrationApprovalSetting, false))
	sink := newSMTPSink(t)
	mailed.reg.Mailer = sink.mailer(t, mailed.store)
	require.Equal(t, "verify_email", statusOf(t, mailed.signUp(t, map[string]any{"email": "ada@example.test", "password": signupPassword, "locale": "en"})))
	u, err = mailed.store.GetUserByEmail(ctx, "ada@example.test")
	require.NoError(t, err)
	assert.True(t, u.EmailUnconfirmed)
	_, body := mailParts(t, sink.only(t))
	_, token, found := strings.Cut(body, "#verify=")
	require.True(t, found, body)
	token = strings.FieldsFunc(token, func(r rune) bool { return strings.ContainsRune(" \r\n\t\"<", r) })[0]
	require.Equal(t, http.StatusOK, mailed.verify(t, token).Code)
	u, err = mailed.store.GetUser(ctx, u.ID)
	require.NoError(t, err)
	assert.False(t, u.EmailUnconfirmed, "the mailbox answered")
	assert.True(t, u.Enabled)
}

// ── the administrator's confirmation ────────────────────────────────────────

func TestConfirmEmail_TheAdministratorConfirmsWhatTheyRead(t *testing.T) {
	base, client, store := multiLiveServer(t)
	ctx := context.Background()
	testutil.SeedRegularUser(t, store, "bob@x.test", "Bob-Pa55-word!")
	bob, err := store.GetUserByEmail(ctx, "bob@x.test")
	require.NoError(t, err)
	dbtest.OwnAddress(t, store, bob.ID, "alice@x.test")
	path := base + "/api/admin/users/" + itoa(bob.ID)
	marked := func() bool {
		u, err := store.GetUser(ctx, bob.ID)
		require.NoError(t, err)
		return u.EmailUnconfirmed
	}

	status, raw := doReq(t, client, http.MethodGet, path, nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.Contains(t, string(raw), `"email_unconfirmed":true`, "the Users page shows it")

	// Not the person themselves, and not a person who administers nothing.
	own := browser(base)
	loginIn(t, base, own, "", "alice@x.test", "Bob-Pa55-word!")
	status, _ = doReq(t, own, http.MethodPatch, path, map[string]any{"confirm_email": "alice@x.test"})
	assert.Equal(t, http.StatusForbidden, status)
	assert.True(t, marked())

	// Not another tenant's administrator.
	_, betaAdmin, betaPassword := seedTenant(t, store, "beta", "admin@beta.test", false)
	tc := browser(base)
	loginIn(t, base, tc, "beta", betaAdmin, betaPassword)
	status, _ = doReq(t, tc, http.MethodPatch, path, map[string]any{"confirm_email": "alice@x.test"})
	assert.NotEqual(t, http.StatusOK, status)
	assert.True(t, marked())

	// Not an address the account does not have (any more), and nothing else in
	// that request is written either.
	status, raw = doReq(t, client, http.MethodPatch, path, map[string]any{"confirm_email": "bob@x.test", "display_name": "Changed"})
	assert.Equal(t, http.StatusConflict, status, string(raw))
	assert.Contains(t, string(raw), "email_changed")
	assert.True(t, marked())
	u, err := store.GetUser(ctx, bob.ID)
	require.NoError(t, err)
	assert.NotEqual(t, "Changed", u.DisplayName)

	// Switching the account on or off confirms nothing.
	for _, on := range []bool{false, true} {
		status, _ = doReq(t, client, http.MethodPatch, path, map[string]any{"enabled": on})
		require.Equal(t, http.StatusOK, status)
	}
	assert.True(t, marked())

	status, raw = doReq(t, client, http.MethodPatch, path, map[string]any{"confirm_email": " Alice@x.test "})
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.False(t, marked())
	rows, _, err := store.ListAuditFiltered(ctx, nil, "user.update", nil, nil, 20, 0)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	assert.Equal(t, "alice@x.test", rows[0].Entry.Metadata["email_confirmed"], "who confirmed which address is in the audit trail")
	// Again: already confirmed is confirmed.
	status, raw = doReq(t, client, http.MethodPatch, path, map[string]any{"confirm_email": "alice@x.test"})
	assert.Equal(t, http.StatusOK, status, string(raw))
}

// The request is in the audit trail as a request.
func TestConfirmEmail_APersonsOwnChangeIsAudited(t *testing.T) {
	base, _, store := multiLiveServer(t)
	ctx := context.Background()
	testutil.SeedRegularUser(t, store, "bob@x.test", "Bob-Pa55-word!")
	own := browser(base)
	loginIn(t, base, own, "", "bob@x.test", "Bob-Pa55-word!")
	status, raw := doReq(t, own, http.MethodPatch, base+"/api/auth/profile", map[string]any{"email": "bobby@x.test", "current_password": "Bob-Pa55-word!"})
	require.Equal(t, http.StatusOK, status, string(raw))
	rows, _, err := store.ListAuditFiltered(ctx, nil, "profile.update", nil, nil, 5, 0)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	assert.Equal(t, "bobby@x.test", rows[0].Entry.Metadata["email_requested"])
	assert.NotContains(t, rows[0].Entry.Metadata, "email_to", "nothing changed yet")
}

// An administrator's account is what an API key may not hand out, here as for
// the SSO bind.
func TestConfirmEmail_AnAdministratorsAddressNeedsASession(t *testing.T) {
	f := newTokenGateFixture(t)
	ctx := context.Background()
	key := testutil.NewAPIToken(t, f.store, f.adminID, "read,write,delete,mcp,admin")
	second, err := f.store.CreateUser(ctx, "second-admin@test.local", "", model.RoleAdmin, "en", "UTC")
	require.NoError(t, err)
	require.NoError(t, f.store.SetUserEmailUnconfirmed(ctx, second.ID))
	body := `{"confirm_email":"second-admin@test.local"}`
	for _, base := range []string{"/api/admin", "/api/ai/admin"} {
		code, out := f.adminCall(t, key, http.MethodPatch, base+"/users/"+itoa(second.ID), body)
		refusedWithoutSession(t, code, out, "confirm an administrator's address")
	}
	u, err := f.store.GetUser(ctx, second.ID)
	require.NoError(t, err)
	assert.True(t, u.EmailUnconfirmed)
	code, out := f.adminCall(t, "", http.MethodPatch, "/api/admin/users/"+itoa(second.ID), body)
	assert.Equal(t, http.StatusOK, code, out)
}

// An administrator's own address decides who an outside sign-in makes one: an
// API key does not change it, whatever it may do, and a session needs the
// account's password.
func TestOwnAddress_AnAdministratorsNeedsASessionAndThePassword(t *testing.T) {
	f := newTokenGateFixture(t)
	ctx := context.Background()
	hash, err := authlocal.HashPassword(personPassword)
	require.NoError(t, err)
	require.NoError(t, f.store.UpdateUserPassword(ctx, f.adminID, hash))
	before, err := f.store.GetUser(ctx, f.adminID)
	require.NoError(t, err)
	address := func() string {
		u, err := f.store.GetUser(ctx, f.adminID)
		require.NoError(t, err)
		return u.Email
	}
	key := testutil.NewAPIToken(t, f.store, f.adminID, "read,write,delete,mcp,admin")
	for _, body := range []string{`{"email":"chief@test.local"}`, `{"email":"chief@test.local","current_password":"` + personPassword + `"}`} {
		code, out := f.adminCall(t, key, http.MethodPatch, "/api/auth/profile", body)
		refusedWithoutSession(t, code, out, "change an administrator's address")
	}
	assert.Equal(t, before.Email, address())
	code, out := f.adminCall(t, key, http.MethodPatch, "/api/auth/profile", `{"email":"`+before.Email+`","display_name":"Chief"}`)
	assert.Equal(t, http.StatusOK, code, "the rest of the profile: %s", out)

	browser := browser(f.srv.URL)
	loginIn(t, f.srv.URL, browser, "", before.Email, personPassword)
	for given, want := range map[string]string{"": "password_required", "not it": "password_wrong"} {
		status, raw := doReq(t, browser, http.MethodPatch, f.srv.URL+"/api/auth/profile", map[string]any{"email": "chief@test.local", "current_password": given})
		assert.Equal(t, http.StatusForbidden, status)
		assert.Contains(t, string(raw), want)
	}
	assert.Equal(t, before.Email, address())
	status, raw := doReq(t, browser, http.MethodPatch, f.srv.URL+"/api/auth/profile", map[string]any{"email": "chief@test.local", "current_password": personPassword})
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.Equal(t, "chief@test.local", address())
}

// ── switching an operating-system provider on ───────────────────────────────

// The account the test signed in with becomes an administrator: never one that
// only says it has that address.
func TestWindowsProvider_ATestAccountAtAnAddressNobodyConfirmedIsNotPromoted(t *testing.T) {
	windowsMachine(t)
	srv, client, store, _, _ := liveServer(t, nil)
	ctx := context.Background()
	bob, err := store.CreateUser(ctx, "bob@example.test", "", model.RoleUser, "en", model.TimezoneUnset)
	require.NoError(t, err)
	dbtest.OwnAddress(t, store, bob.ID, "can@local")
	status, out := patchProvider(t, client, srv.URL, "windows", map[string]any{
		"enabled": true, "config": map[string]any{}, "test_account": testAccount("can", winPw),
	})
	require.Equal(t, http.StatusConflict, status, "%v", out)
	assert.Equal(t, "test_account_address_unconfirmed", out["error"])
	assert.NotEmpty(t, out["message"])
	u, err := store.GetUser(ctx, bob.ID)
	require.NoError(t, err)
	assert.Equal(t, model.RoleUser, u.Role)
	_, list := listProviders(t, client, srv.URL)
	assert.Equal(t, "off", list["windows"]["state"], "nothing is saved either")
}

// Nor one another person of the machine signs in to, who had the name before.
func TestWindowsProvider_ATestAccountIsNotSomebodyElseOfTheMachine(t *testing.T) {
	windowsMachine(t)
	srv, client, store, _, _ := liveServer(t, nil)
	ctx := context.Background()
	bob, err := store.CreateUser(ctx, "can@local", "", model.RoleUser, "en", model.TimezoneUnset)
	require.NoError(t, err)
	ok, err := store.BindUserIdentity(ctx, model.UserIdentity{UserID: bob.ID, Provider: model.IdentityWindows, Subject: "S-1-5-21-1-1-1-1001", LoginAddress: "can@local"})
	require.NoError(t, err)
	require.True(t, ok)
	status, out := patchProvider(t, client, srv.URL, "windows", map[string]any{
		"enabled": true, "config": map[string]any{}, "test_account": testAccount("can", winPw),
	})
	require.Equal(t, http.StatusConflict, status, "%v", out)
	assert.Equal(t, "test_account_other_person", out["error"])
	assert.NotEmpty(t, out["message"])
	u, err := store.GetUser(ctx, bob.ID)
	require.NoError(t, err)
	assert.Equal(t, model.RoleUser, u.Role)
}

// Nobody vouches for themselves: a delegated administrator confirms other
// people's addresses, never their own.
func TestConfirmEmail_ADelegatedAdministratorNotTheirOwn(t *testing.T) {
	pf := newPermFix(t)
	ctx := context.Background()
	other := seedUserIn(t, pf.Store, mustSupertenant(t, pf), "colleague@alpha.test")
	pf.override(t, map[string]string{"admin.users": model.PermAllow})
	session := loginSession(t, pf.URL, "member@alpha.test", mtUserPass)
	for _, id := range []int64{other, pf.UserA} {
		require.NoError(t, pf.Store.SetUserEmailUnconfirmed(ctx, id))
	}

	status, body := sessionJSON(t, session, http.MethodPatch, pf.URL+"/api/admin/users/"+idStr(pf.UserA), map[string]any{"confirm_email": "member@alpha.test"})
	require.Equal(t, http.StatusForbidden, status, body)
	assert.Contains(t, body, "own_email")
	me, err := pf.Store.GetUser(ctx, pf.UserA)
	require.NoError(t, err)
	assert.True(t, me.EmailUnconfirmed)

	status, body = sessionJSON(t, session, http.MethodPatch, pf.URL+"/api/admin/users/"+idStr(other), map[string]any{"confirm_email": "colleague@alpha.test"})
	require.Equal(t, http.StatusOK, status, body)
	them, err := pf.Store.GetUser(ctx, other)
	require.NoError(t, err)
	assert.False(t, them.EmailUnconfirmed)
}
