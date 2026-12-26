package handlers_test

// Open registration (task #400, GitHub discussion #148): a person creates
// their own local account on the sign-in page - when, and only when, an
// administrator opened it - and the account starts with what every account
// filex opens by itself starts with (auth.StartNewAccount).
//
// RED PROOF (before task #400): there was no sign-up at all
// (POST /api/auth/register answered the router's 404), and a password sign-in
// of an account waiting for approval said "account_disabled" - the account an
// administrator switched off - instead of why it waits.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth"
	authlocal "github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/dbsetting"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/testutil/newaccounttest"
)

const signupPassword = "a-long-enough-password"

type signupFix struct {
	store db.Store
	reg   *handlers.Registration
	login *handlers.Auth
}

func newSignupFix(t *testing.T, switches ...[2]any) signupFix {
	t.Helper()
	t.Cleanup(perm.Invalidate)
	_, store := testutil.NewTestDB(t)
	ctx := context.Background()
	for _, kv := range switches {
		require.NoError(t, store.UpsertSetting(ctx, kv[0].(dbsetting.BoolSpec).Key, dbsetting.FormatBool(kv[1].(bool))))
	}
	local := authlocal.New(store)
	reg := handlers.NewRegistration(store)
	reg.LocalAuth = local
	return signupFix{store: store, reg: reg, login: handlers.NewAuth(store, local, nil, "https://files.example.test", false, "")}
}

func on(spec dbsetting.BoolSpec, v bool) [2]any { return [2]any{spec, v} }

func (f signupFix) signUp(t *testing.T, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/auth/register", strings.NewReader(string(b)))
	req.RemoteAddr = "203.0.113.7:4000"
	rec := httptest.NewRecorder()
	f.reg.Register(rec, req)
	return rec
}

func (f signupFix) verify(t *testing.T, token string) *httptest.ResponseRecorder {
	t.Helper()
	return f.verifyWith(t, token, signupPassword)
}

func (f signupFix) verifyWith(t *testing.T, token, password string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/register/verify",
		strings.NewReader(`{"token":`+strconvQuote(token)+`,"password":`+strconvQuote(password)+`}`))
	rec := httptest.NewRecorder()
	f.reg.Verify(rec, req)
	return rec
}

func (f signupFix) signIn(t *testing.T, email string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"email":`+strconvQuote(email)+`,"password":"`+signupPassword+`"}`))
	rec := httptest.NewRecorder()
	f.login.Login(rec, req)
	var body struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body.Reason
}

func statusOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), rec.Body.String())
	if body.Status != "" {
		return body.Status
	}
	return body.Reason
}

func TestRegister_ClosedUnlessOpened(t *testing.T) {
	f := newSignupFix(t)
	req := httptest.NewRequest(http.MethodGet, "/api/capabilities", nil)
	assert.False(t, f.reg.Open(req), "off by default")
	rec := f.signUp(t, map[string]any{"email": "ada@example.test", "password": signupPassword})
	require.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, "registration_closed", statusOf(t, rec))
	_, err := f.store.GetUserByEmail(context.Background(), "ada@example.test")
	assert.Error(t, err, "a closed sign-up makes no account")

	f = newSignupFix(t, on(auth.RegistrationSetting, true))
	assert.True(t, f.reg.Open(req))
	f.reg.LocalAuth = nil
	assert.False(t, f.reg.Open(req), "without filex's own password sign-in there is nothing to sign up for")
	f.reg.LocalAuth, f.reg.MultiTenant = authlocal.New(f.store), true
	assert.False(t, f.reg.Open(req), "a multi-tenant install never opens it")
	rec = f.signUp(t, map[string]any{"email": "ada@example.test", "password": signupPassword})
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

// With approval on (the default) nobody gets in before an administrator
// switches the account on. Without verified SMTP no address can be
// confirmed, so the step is skipped.
func TestRegister_ApprovalHoldsTheAccount(t *testing.T) {
	f := newSignupFix(t, on(auth.RegistrationSetting, true))
	fix := newaccounttest.Arrange(t, f.store)
	ctx := context.Background()

	rec := f.signUp(t, map[string]any{"email": " Ada@Example.test ", "password": signupPassword, "display_name": "Ada", "locale": "tr"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "pending_approval", statusOf(t, rec), "no SMTP: verification is skipped, approval is not")

	u, err := f.store.GetUserByEmail(ctx, "ada@example.test")
	require.NoError(t, err)
	assert.False(t, u.Enabled)
	assert.Equal(t, model.DisabledPendingApproval, u.DisabledReason)
	assert.Equal(t, model.AuthSourceLocal, u.AuthSource)
	assert.Equal(t, "tr", u.Locale, "the account reads the language the form was in")
	assert.Equal(t, "Ada", u.DisplayName)
	assert.Equal(t, model.RoleUser, u.Role)
	fix.AssertOwed(t, f.store, u.ID)

	code, reason := f.signIn(t, "ada@example.test")
	assert.Equal(t, http.StatusForbidden, code, "no sign-in before approval")
	assert.Equal(t, auth.SSOReasonAccountPending, reason)
	assert.Nil(t, lastSignIn(t, f.store, u.ID), "Admin -> Users shows no sign-in for an account that never got in")

	require.NoError(t, f.store.SetUserEnabled(ctx, u.ID, true))
	code, _ = f.signIn(t, "ada@example.test")
	assert.Equal(t, http.StatusOK, code, "approved: in")
	assert.NotNil(t, lastSignIn(t, f.store, u.ID))
	fix.AssertGiven(t, f.store, u.ID)
	assert.EqualValues(t, 1, fix.Made.Load(), "its own folder: made at the first sign-in, not at the sign-up")
}

func TestRegister_ConfirmsTheAddressWhenMailWorks(t *testing.T) {
	f := newSignupFix(t, on(auth.RegistrationSetting, true))
	sink := newSMTPSink(t)
	f.reg.Mailer = sink.mailer(t, f.store)
	ctx := context.Background()

	rec := f.signUp(t, map[string]any{"email": "ada@example.test", "password": signupPassword, "locale": "tr"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "verify_email", statusOf(t, rec))
	u, err := f.store.GetUserByEmail(ctx, "ada@example.test")
	require.NoError(t, err)
	assert.Equal(t, model.DisabledEmailUnconfirmed, u.DisabledReason)

	h, body := mailParts(t, sink.only(t))
	assert.Equal(t, "tr", h["Content-Language"], "the mail reads the language of the form")
	assert.Equal(t, "E-posta adresinizi doğrulayın", h["Subject"])
	m := regexp.MustCompile(`/drive/register#verify=([0-9]+\.[0-9]+\.[A-Za-z0-9_-]+)`).FindStringSubmatch(body)
	require.NotNil(t, m, "the mail carries the link: %s", body)
	assert.Contains(t, body, "bir yönetici hesabı onaylar", "it says an administrator approves next")

	code, reason := f.signIn(t, "ada@example.test")
	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, auth.SSOReasonEmailUnconfirmed, reason, "the sign-in says the address is not confirmed yet")
	assert.Nil(t, lastSignIn(t, f.store, u.ID), "a refused sign-in is not a sign-in")

	assert.Equal(t, http.StatusBadRequest, f.verify(t, m[1]+"x").Code, "a forged link")
	rec = f.verify(t, m[1])
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "pending_approval", statusOf(t, rec), "confirmed, then an administrator approves")
	rec = f.verify(t, m[1])
	assert.Equal(t, http.StatusBadRequest, rec.Code, "the link is spent")
	assert.Equal(t, "verify_invalid", statusOf(t, rec))

	code, reason = f.signIn(t, "ada@example.test")
	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, auth.SSOReasonAccountPending, reason)
}

func TestRegister_OpenStraightAwayWhenBothStepsAreOff(t *testing.T) {
	f := newSignupFix(t, on(auth.RegistrationSetting, true), on(auth.RegistrationApprovalSetting, false), on(auth.RegistrationVerifySetting, false))
	sink := newSMTPSink(t)
	f.reg.Mailer = sink.mailer(t, f.store)

	rec := f.signUp(t, map[string]any{"email": "ada@example.test", "password": signupPassword})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "active", statusOf(t, rec), "verification off: no mail, even with SMTP working")
	assert.Equal(t, 0, sink.count())
	code, _ := f.signIn(t, "ada@example.test")
	assert.Equal(t, http.StatusOK, code)
}

func TestRegister_VerificationWithoutApproval(t *testing.T) {
	f := newSignupFix(t, on(auth.RegistrationSetting, true), on(auth.RegistrationApprovalSetting, false))
	sink := newSMTPSink(t)
	f.reg.Mailer = sink.mailer(t, f.store)

	rec := f.signUp(t, map[string]any{"email": "ada@example.test", "password": signupPassword, "locale": "en"})
	require.Equal(t, "verify_email", statusOf(t, rec))
	_, body := mailParts(t, sink.only(t))
	assert.NotContains(t, body, "approves", "no approval step to announce")
	m := regexp.MustCompile(`#verify=([^\s"<]+)`).FindStringSubmatch(body)
	require.NotNil(t, m)
	rec = f.verify(t, m[1])
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "active", statusOf(t, rec))
	code, _ := f.signIn(t, "ada@example.test")
	assert.Equal(t, http.StatusOK, code)
}

// ⚠⚠ Anybody can sign up with somebody else's address. The mail then reaches
// that person, and opening its link must not vouch for the stranger's account:
// the password of the sign-up goes with it.
func TestRegister_TheLinkAloneDoesNotVouchForAStrangersAccount(t *testing.T) {
	f := newSignupFix(t, on(auth.RegistrationSetting, true), on(auth.RegistrationApprovalSetting, false))
	sink := newSMTPSink(t)
	f.reg.Mailer = sink.mailer(t, f.store)
	ctx := context.Background()
	// Mallory signs up as Alice.
	require.Equal(t, "verify_email", statusOf(t, f.signUp(t, map[string]any{"email": "alice@example.test", "password": signupPassword, "locale": "en"})))
	_, body := mailParts(t, sink.only(t))
	m := regexp.MustCompile(`#verify=([^\s"<]+)`).FindStringSubmatch(body)
	require.NotNil(t, m)

	// Alice opens it.
	rec := f.verifyWith(t, m[1], "")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "password_required", statusOf(t, rec))
	rec = f.verifyWith(t, m[1], "Alices-0wn-word!")
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, "password_wrong", statusOf(t, rec))
	assert.Equal(t, "password", readRefusal(t, rec).Field)
	u, err := f.store.GetUserByEmail(ctx, "alice@example.test")
	require.NoError(t, err)
	assert.True(t, u.EmailUnconfirmed)
	assert.False(t, u.Enabled)

	// Guessing is limited, and a limit is not a spent link.
	for i := 0; i < 9; i++ {
		require.Equal(t, http.StatusForbidden, f.verifyWith(t, m[1], "Alices-0wn-word!").Code)
	}
	rec = f.verify(t, m[1])
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Equal(t, "rate_limited", statusOf(t, rec))
}

// The address of an account that exists is taken in any spelling.
func TestRegister_AnAddressIsTakenInAnySpelling(t *testing.T) {
	f := newSignupFix(t, on(auth.RegistrationSetting, true))
	_, err := f.store.CreateUser(context.Background(), "taken@example.test", "x", model.RoleUser, "en", "")
	require.NoError(t, err)
	for _, typed := range []string{" Taken@Example.test ", "ｔaken@example.test"} {
		rec := f.signUp(t, map[string]any{"email": typed, "password": signupPassword})
		assert.Equal(t, http.StatusConflict, rec.Code, "%q: %s", typed, rec.Body.String())
	}
}

func TestRegister_FieldProblemsAndTheLimit(t *testing.T) {
	f := newSignupFix(t, on(auth.RegistrationSetting, true))
	_, err := f.store.CreateUser(context.Background(), "taken@example.test", "x", model.RoleUser, "en", "")
	require.NoError(t, err)

	rec := f.signUp(t, map[string]any{"email": "not-an-address", "password": signupPassword})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "email", readRefusal(t, rec).Field)
	rec = f.signUp(t, map[string]any{"email": "ada@example.test", "password": "short"})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "password", readRefusal(t, rec).Field)

	// Counted from the first sign-up that could make an account or tell
	// whether an address is taken: five, then one every ten minutes.
	rec = f.signUp(t, map[string]any{"email": "taken@example.test", "password": signupPassword})
	require.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "email_taken", readRefusal(t, rec).Error)
	for i := 0; i < 4; i++ {
		rec = f.signUp(t, map[string]any{"email": "p" + string(rune('a'+i)) + "@example.test", "password": signupPassword})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	rec = f.signUp(t, map[string]any{"email": "late@example.test", "password": signupPassword})
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.NotEmpty(t, rec.Header().Get("Retry-After"))
	_, err = f.store.GetUserByEmail(context.Background(), "late@example.test")
	assert.Error(t, err, "refused by the limit: no account")
}

// An account an administrator makes on the Users page is not given the New
// accounts setting: the administrator chooses its role, groups and access
// right there. Its storage quota is the one part it does start with (GitHub
// #152): the default the form fills in, which the request did not change.
func TestUsersCreate_IsNotGivenTheNewAccountsSetting(t *testing.T) {
	t.Cleanup(perm.Invalidate)
	_, store := testutil.NewTestDB(t)
	fix := newaccounttest.Arrange(t, store)
	admin, err := store.CreateUser(context.Background(), "admin@example.test", "x", model.RoleAdmin, "en", "")
	require.NoError(t, err)
	h := handlers.NewUsers(store)
	req := httptest.NewRequest(http.MethodPost, "/api/admin/users", strings.NewReader(`{"email":"made@example.test","password":"`+signupPassword+`"}`))
	rec := httptest.NewRecorder()
	h.Create(rec, req.WithContext(auth.WithUser(req.Context(), admin)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	u, err := store.GetUserByEmail(context.Background(), "made@example.test")
	require.NoError(t, err)
	fix.AssertNotGiven(t, store, u.ID)
	_, limit, err := store.GetUserUsage(context.Background(), u.ID)
	require.NoError(t, err)
	assert.Equal(t, newaccounttest.Quota, limit, "the starting quota, as the form fills it in")
}
