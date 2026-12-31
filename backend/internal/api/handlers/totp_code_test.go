package handlers_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// totpCodes are secret's code of now and of the next 30 seconds, both good now.
func totpCodes(t *testing.T, secret string) (now, next string) {
	t.Helper()
	at := time.Now()
	now, err := totp.GenerateCode(secret, at)
	require.NoError(t, err)
	next, err = totp.GenerateCode(secret, at.Add(30*time.Second))
	require.NoError(t, err)
	return now, next
}

// A code read over a shoulder opens nothing once its person used it.
func TestLoginTOTP_ACodeWorksOnce(t *testing.T) {
	e := newThrottleEnv(t)
	for _, email := range []string{"ada@example.com", "bob@example.com"} {
		turnTwoFactorOn(t, e.store, seedUser(t, e.store, email, "RightPass!1").ID)
	}
	try := func(email, code string) loginResult {
		return e.login(t, "203.0.113.1", "en", email, "RightPass!1", map[string]string{"totp": code})
	}
	now, next := totpCodes(t, twoFactorSecret)

	require.Equal(t, http.StatusOK, try("ada@example.com", now).status)
	require.Equal(t, http.StatusOK, try("bob@example.com", now).status, "per account")
	r := try("ada@example.com", now)
	require.Equal(t, http.StatusUnauthorized, r.status)
	require.Equal(t, "invalid two-factor code", r.body["error"], "as a wrong one")
	require.NotNil(t, r.body["remaining"], "and it counts")
	require.Contains(t, r.body["message"], "The verification code is not right, or it was used already.",
		"the password was right: the answer does not blame it")
	require.Contains(t, r.body["message"], "attempts left")
	sessions, err := e.store.CountActiveSessions(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 2, sessions, "one each")

	require.Equal(t, http.StatusOK, try("ada@example.com", next).status)
	require.Equal(t, http.StatusUnauthorized, try("ada@example.com", now).status, "older than the last one")
}

// Two sign-ins at once with one code open one session.
func TestLoginTOTP_TwoAtOnce(t *testing.T) {
	e := newThrottleEnv(t)
	turnTwoFactorOn(t, e.store, seedUser(t, e.store, "ada@example.com", "RightPass!1").ID)
	code, _ := totpCodes(t, twoFactorSecret)
	const n = 4
	got := make(chan int, n)
	for range n {
		go func() {
			got <- e.login(t, "203.0.113.1", "en", "ada@example.com", "RightPass!1", map[string]string{"totp": code}).status
		}()
	}
	in := 0
	for range n {
		if <-got == http.StatusOK {
			in++
		}
	}
	require.Equal(t, 1, in)
}

// The code that signed in does not turn two-factor off, and the one that
// confirmed the enrolment does not sign in.
func TestTotp_ACodeIsSpentWhereverItIsGiven(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	me, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "once@2fa.test")
	post := func(path, body string) (int, map[string]any) {
		return browserCall(t, me, http.MethodPost, srv.URL+"/api/auth/"+path, body)
	}
	login := func(code string) int {
		st, _ := post("login", `{"email":"once@2fa.test","password":"`+desktopPW+`","totp":"`+code+`"}`)
		return st
	}

	st, out := post("totp/enroll", "")
	require.Equal(t, http.StatusOK, st, "%v", out)
	now, next := totpCodes(t, out["secret"].(string))
	st, out = post("totp/verify", `{"code":"`+now+`"}`)
	require.Equal(t, http.StatusOK, st, "%v", out)
	assert.Equal(t, http.StatusUnauthorized, login(now))
	require.Equal(t, http.StatusOK, login(next))

	st, out = post("totp/disable", `{"password":"`+desktopPW+`","code":"`+next+`"}`)
	assert.Equal(t, http.StatusUnauthorized, st)
	assert.Equal(t, "code_wrong", out["reason"])
	assert.True(t, hasTwoFactor(t, store, uid))
}

// Without a password here (SSO) the code is all that is asked, so wrong ones
// are counted as wrong passwords are.
func TestTotpDisable_WithoutAPasswordCodesAreCounted(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	me, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "sso-guess@2fa.test")
	require.NoError(t, store.UpdateUserPassword(context.Background(), uid, ""))
	turnTwoFactorOn(t, store, uid)
	off := func(code string) (int, map[string]any) {
		return browserCall(t, me, http.MethodPost, srv.URL+"/api/auth/totp/disable", `{"code":"`+code+`"}`)
	}
	tries := 0
	for ; tries < 20; tries++ {
		if st, _ := off("12"); st == http.StatusTooManyRequests {
			break
		}
	}
	assert.Equal(t, 10, tries)
	now, _ := totpCodes(t, twoFactorSecret)
	st, out := off(now)
	assert.Equal(t, http.StatusTooManyRequests, st, "the right one is not told either")
	assert.Equal(t, "rate_limited", out["reason"])
	assert.True(t, hasTwoFactor(t, store, uid))
}
