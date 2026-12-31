package handlers_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/sealstore"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

const twoFactorSecret = "JBSWY3DPEHPK3PXP"

func turnTwoFactorOn(t *testing.T, store db.Store, uid int64) {
	t.Helper()
	require.NoError(t, store.SetTotpPendingSecret(context.Background(), uid, twoFactorSecret, []string{"AAAAA-BBBBB"}))
	require.NoError(t, store.ActivateTotp(context.Background(), uid))
}

func hasTwoFactor(t *testing.T, store db.Store, uid int64) bool {
	t.Helper()
	u, err := store.GetUser(context.Background(), uid)
	require.NoError(t, err)
	if !u.TOTPEnabled {
		assert.Empty(t, u.TOTPSecret)
		assert.Empty(t, u.TOTPRecoveryCodes)
	}
	return u.TOTPEnabled
}

// GitHub #206: turning it off takes the password and a code, and the refusal
// says which of the two is wrong.
func TestTotpDisable_SaysWhichOfTheTwoIsWrong(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	me, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "off@2fa.test")
	turnTwoFactorOn(t, store, uid)
	code, err := totp.GenerateCode(twoFactorSecret, time.Now())
	require.NoError(t, err)
	off := func(body string) (int, map[string]any) {
		return browserCall(t, me, http.MethodPost, srv.URL+"/api/auth/totp/disable", body)
	}

	for name, c := range map[string]struct{ body, reason, word, field string }{
		"no password":    {`{"code":"` + code + `"}`, "password_required", "password incorrect", "password"},
		"wrong password": {`{"password":"nope","code":"` + code + `"}`, "password_wrong", "password incorrect", "password"},
		"wrong code":     {`{"password":"` + desktopPW + `","code":"12"}`, "code_wrong", "invalid code", "code"},
	} {
		st, out := off(c.body)
		assert.Equal(t, http.StatusUnauthorized, st, name)
		assert.Equal(t, c.reason, out["reason"], name)
		assert.Equal(t, c.word, out["error"], name)
		assert.Equal(t, c.field, out["field"], name)
		assert.NotEmpty(t, out["message"], name)
		assert.True(t, hasTwoFactor(t, store, uid), name)
	}

	st, out := off(`{"password":"` + desktopPW + `","code":"` + code + `"}`)
	require.Equal(t, http.StatusOK, st, "%v", out)
	assert.False(t, hasTwoFactor(t, store, uid))

	// Guesses at the password are counted.
	for range 20 {
		if st, out = off(`{"password":"nope","code":"000000"}`); st == http.StatusTooManyRequests {
			break
		}
	}
	assert.Equal(t, "rate_limited", out["reason"])
}

// Somebody who lost the authenticator turns it off with a recovery code. While
// it is on nothing can replace the codes: enrolling again is refused.
func TestTotpDisable_TakesARecoveryCode(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	me, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "lost@2fa.test")
	turnTwoFactorOn(t, store, uid)

	st, out := browserCall(t, me, http.MethodPost, srv.URL+"/api/auth/totp/enroll", "")
	assert.Equal(t, http.StatusConflict, st)
	assert.Equal(t, "already_on", out["reason"])
	assert.NotEmpty(t, out["message"])
	u, err := store.GetUser(context.Background(), uid)
	require.NoError(t, err)
	assert.Empty(t, u.TOTPPendingSecret)
	assert.Equal(t, []string{sealstore.RecoveryCodeDigest("AAAAA-BBBBB")}, u.TOTPRecoveryCodes)

	off := func(pw, code string) (int, map[string]any) {
		return browserCall(t, me, http.MethodPost, srv.URL+"/api/auth/totp/disable", `{"password":"`+pw+`","code":"`+code+`"}`)
	}
	st, out = off(desktopPW, "ZZZZZ-ZZZZZ")
	assert.Equal(t, http.StatusUnauthorized, st)
	assert.Equal(t, "code_wrong", out["reason"])
	st, _ = off("nope", "AAAAA-BBBBB")
	assert.Equal(t, http.StatusUnauthorized, st)
	st, out = off(desktopPW, "aaaaa-bbbbb")
	require.Equal(t, http.StatusOK, st, "a wrong password spends no code: %v", out)
	assert.False(t, hasTwoFactor(t, store, uid))

	st, _ = browserCall(t, me, http.MethodPost, srv.URL+"/api/auth/totp/enroll", "")
	assert.Equal(t, http.StatusOK, st, "and can set it up again")
}

// An account that signs in through SSO has no password to give.
func TestTotpDisable_AnAccountWithoutAPasswordGivesTheCode(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	me, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "sso@2fa.test")
	_, out := browserCall(t, me, http.MethodGet, srv.URL+"/api/auth/me", "")
	assert.Equal(t, true, out["user"].(map[string]any)["has_password"])
	key := testutil.NewAPIToken(t, store, uid, "read,write")
	require.NoError(t, store.UpdateUserPassword(context.Background(), uid, ""))
	turnTwoFactorOn(t, store, uid)
	_, out = browserCall(t, me, http.MethodGet, srv.URL+"/api/auth/me", "")
	assert.Equal(t, false, out["user"].(map[string]any)["has_password"])

	code, err := totp.GenerateCode(twoFactorSecret, time.Now())
	require.NoError(t, err)
	st, body := callWithToken(t, http.MethodPost, srv.URL+"/api/auth/totp/disable", key, `{"code":"`+code+`"}`)
	assert.Equal(t, http.StatusForbidden, st, body)
	assert.True(t, hasTwoFactor(t, store, uid), "a key is not the person")
	st, _ = browserCall(t, me, http.MethodPost, srv.URL+"/api/auth/totp/disable", `{"code":"12"}`)
	assert.Equal(t, http.StatusUnauthorized, st)
	st, out = browserCall(t, me, http.MethodPost, srv.URL+"/api/auth/totp/disable", `{"code":"`+code+`"}`)
	require.Equal(t, http.StatusOK, st, "%v", out)
	assert.False(t, hasTwoFactor(t, store, uid))
}

// GitHub #207.
func TestResetTwoFactor(t *testing.T) {
	srv, _, store := testutil.NewTestServerWith(t, nil, func(d *api.Deps) { d.Notify = notify.New(d.Store, notify.Config{}) })
	ctx := context.Background()
	admin, adminID, _ := desktopSession(t, srv.URL, store, model.RoleAdmin, "admin@2fa.test")
	a := newDeviceAccount(t, srv.URL, store, "lost@2fa.test")
	turnTwoFactorOn(t, store, a.uid)
	path := func(id int64) string { return fmt.Sprintf("%s/api/admin/users/%d/reset-2fa", srv.URL, id) }
	mine := `{"current_password":"` + desktopPW + `"}`
	refused := func(name string, c *http.Client, id int64, body string, status int, reason string) {
		t.Helper()
		st, out := browserCall(t, c, http.MethodPost, path(id), body)
		assert.Equal(t, status, st, "%s: %v", name, out)
		if reason != "" {
			assert.Equal(t, reason, out["reason"], name)
			assert.NotEmpty(t, out["message"], name)
		}
	}

	refused("without the administrator's password", admin, a.uid, `{}`, http.StatusForbidden, "password_required")
	refused("with a wrong one", admin, a.uid, `{"current_password":"nope"}`, http.StatusForbidden, "password_wrong")
	refused("nobody there", admin, 999999, mine, http.StatusNotFound, "")
	member, _, _ := desktopSession(t, srv.URL, store, model.RoleUser, "member@2fa.test")
	refused("an ordinary account", member, a.uid, mine, http.StatusForbidden, "")
	key := testutil.NewAPIToken(t, store, adminID, "read,write,delete,mcp,admin")
	st, body := callWithToken(t, http.MethodPost, path(a.uid), key, mine)
	assert.Equal(t, http.StatusForbidden, st)
	assert.Contains(t, body, "session_required")
	turnTwoFactorOn(t, store, adminID)
	refused("their own", admin, adminID, mine, http.StatusConflict, "own_account")
	assert.True(t, hasTwoFactor(t, store, adminID))
	require.True(t, hasTwoFactor(t, store, a.uid), "a refused reset changed it")

	st, out := browserCall(t, admin, http.MethodPost, path(a.uid), mine)
	require.Equal(t, http.StatusOK, st, "%v", out)
	assert.False(t, hasTwoFactor(t, store, a.uid))
	assert.EqualValues(t, 2, out["devices_signed_out"])
	assert.EqualValues(t, 1, out["keys_left"])
	st, _ = browserCall(t, a.browser, http.MethodGet, srv.URL+"/api/auth/me", "")
	assert.Equal(t, http.StatusUnauthorized, st, "the browser stays signed in")
	assert.Equal(t, http.StatusUnauthorized, opens(t, srv.URL, a.phone))
	assert.Equal(t, http.StatusOK, opens(t, srv.URL, a.byHand))
	st, _ = browserCall(t, signInAgain(t, srv.URL, a.email), http.MethodGet, srv.URL+"/api/auth/me", "")
	assert.Equal(t, http.StatusOK, st, "the password alone signs in")
	refused("once more", admin, a.uid, mine, http.StatusConflict, "not_on")

	rows, _, err := store.ListAuditFiltered(ctx, nil, "user.two_factor_reset", nil, nil, 10, 0)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	assert.Equal(t, fmt.Sprint(a.uid), rows[0].Entry.TargetID)
	require.NotNil(t, rows[0].Entry.UserID)
	assert.Equal(t, adminID, *rows[0].Entry.UserID)
	assert.NotEmpty(t, rows[0].Entry.IP)

	told, _, err := notify.New(store, notify.Config{}).List(ctx, &a.uid, notify.MemberBell, false, 10, 0)
	require.NoError(t, err)
	n := 0
	for _, r := range told {
		if r.Event == string(notify.EventTwoFactorReset) {
			n++
			assert.Equal(t, "Your two-factor authentication was turned off", notify.Say("en", r).Title)
		}
	}
	assert.Equal(t, 1, n, "the person is told once")
}

// A tenant's administrator: the ordinary accounts of that tenant and nothing
// else. The platform's: a tenant's administrator too.
func TestResetTwoFactor_StaysInsideTheTenant(t *testing.T) {
	srv, client, store := multiTenantServer(t)
	mineID, email, pass := seedTenant(t, store, "globex", "admin@globex.test", false)
	theirsID, theirAdmin, _ := seedTenant(t, store, "initech", "admin@initech.test", false)
	_, root, rootPass := seedTenant(t, store, "", "root@platform.test", true)
	member := seedUserIn(t, store, mineID, "member@globex.test")
	stranger := seedUserIn(t, store, theirsID, "member@initech.test")
	second := seedUserIn(t, store, mineID, "second@globex.test")
	require.NoError(t, store.UpdateUserRole(context.Background(), second, model.RoleAdmin))
	of := func(email string) int64 {
		u, err := store.GetUserByEmail(context.Background(), email)
		require.NoError(t, err)
		return u.ID
	}
	for _, id := range []int64{member, stranger, second, of(theirAdmin), of(root)} {
		turnTwoFactorOn(t, store, id)
	}
	reset := func(id int64, pw string) (int, map[string]any) {
		return doJSON(t, client, http.MethodPost, fmt.Sprintf("%s/api/admin/users/%d/reset-2fa", srv.URL, id), map[string]string{"current_password": pw})
	}

	testutil.LoginAs(t, srv, client, email, pass)
	for name, id := range map[string]int64{"another tenant's account": stranger, "another tenant's administrator": of(theirAdmin), "the platform's": of(root)} {
		st, out := reset(id, pass)
		assert.Equal(t, http.StatusNotFound, st, "%s: %v", name, out)
		assert.True(t, hasTwoFactor(t, store, id), name)
	}
	st, out := reset(second, pass)
	assert.Equal(t, http.StatusForbidden, st)
	assert.Equal(t, "admin_target", out["reason"])
	assert.True(t, hasTwoFactor(t, store, second))
	st, out = reset(member, pass)
	require.Equal(t, http.StatusOK, st, "%v", out)
	assert.False(t, hasTwoFactor(t, store, member))

	require.NoError(t, store.ClearTotp(context.Background(), of(root)))
	testutil.LoginAs(t, srv, client, root, rootPass)
	st, out = reset(of(theirAdmin), rootPass)
	require.Equal(t, http.StatusOK, st, "%v", out)
	assert.False(t, hasTwoFactor(t, store, of(theirAdmin)))
}
