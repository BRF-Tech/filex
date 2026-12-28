package handlers_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/clientip"
	"github.com/brf-tech/filex/backend/internal/loginguard"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// Sign-ins that arrive together, measured through the real router. How fast
// anything runs does not matter: each comparison lasts until the test ends it.

// heldLogin is the sign-in driver, answering only once the test lets it.
type heldLogin struct {
	auth.LoginDriver
	asked  atomic.Int32
	finish chan struct{}
	tokens chan string
}

func (d *heldLogin) Login(ctx context.Context, email, password string) (*model.User, string, error) {
	d.asked.Add(1)
	<-d.finish
	u, tok, err := d.LoginDriver.Login(ctx, email, password)
	if tok != "" {
		d.tokens <- tok
	}
	return u, tok, err
}

func newParallelEnv(t *testing.T) (*throttleEnv, *heldLogin) {
	t.Helper()
	e := &throttleEnv{clock: time.Now().UTC()}
	d := &heldLogin{finish: make(chan struct{}), tokens: make(chan string, 100)}
	var srv *httptest.Server
	srv, _, e.store = testutil.NewTestServerWith(t, nil, func(deps *api.Deps) {
		e.guard = loginguard.New(deps.Store)
		e.guard.Now = func() time.Time { return e.clock }
		e.guard.MaxWait = 5 * time.Minute // no test waits this long
		deps.LoginGuard = e.guard
		d.LoginDriver, deps.LocalAuth = deps.LocalAuth, d
	})
	e.srv = srv
	t.Cleanup(clientip.SetSource(nil))
	return e, d
}

func (e *throttleEnv) inProgress(t *testing.T, judged, waiting int) {
	t.Helper()
	require.Eventually(t, func() bool {
		j, w := e.guard.InProgress()
		return j == judged && w == waiting
	}, time.Minute, time.Millisecond, "want %d compared and %d waiting", judged, waiting)
}

func TestWrongPasswordsSentTogetherAreHeldToTheLimit(t *testing.T) {
	e, d := newParallelEnv(t)
	seedUser(t, e.store, "ada@example.com", "RightPass!1")
	got := make(chan loginResult, 40)
	for i := range 40 {
		go func() {
			got <- e.login(t, fmt.Sprintf("203.0.113.%d", i), "en", "ada@example.com", fmt.Sprintf("wrong-%d", i), nil)
		}()
	}
	e.inProgress(t, 5, 35)
	close(d.finish)
	answers := map[int]int{}
	for range 40 {
		r := <-got
		answers[r.status]++
		if r.status == http.StatusTooManyRequests {
			require.Equal(t, true, r.body["locked"])
		}
	}
	require.EqualValues(t, 5, d.asked.Load(), "more passwords were compared than the limit allows")
	require.Equal(t, map[int]int{http.StatusUnauthorized: 4, http.StatusTooManyRequests: 36}, answers)
	e.inProgress(t, 0, 0)
}

func TestWrongSecondFactorsSentTogetherAreHeldToTheLimit(t *testing.T) {
	e, d := newParallelEnv(t)
	u := seedUser(t, e.store, "ada@example.com", "RightPass!1")
	const secret = "JBSWY3DPEHPK3PXP"
	require.NoError(t, e.store.SetTotpPendingSecret(context.Background(), u.ID, secret, []string{"AAAAA-BBBBB"}))
	require.NoError(t, e.store.ActivateTotp(context.Background(), u.ID))
	got := make(chan loginResult, 40)
	for i := range 40 {
		go func() {
			// No code of six digits, so none is right by chance.
			got <- e.login(t, fmt.Sprintf("203.0.113.%d", i), "en", "ada@example.com", "RightPass!1", map[string]string{"totp": fmt.Sprintf("x%d", i)})
		}()
	}
	e.inProgress(t, 5, 35)
	close(d.finish)
	wrong := 0
	for range 40 {
		r := <-got
		if r.status == http.StatusUnauthorized {
			require.Equal(t, "invalid two-factor code", r.body["error"])
			wrong++
			continue
		}
		require.Equal(t, http.StatusTooManyRequests, r.status)
	}
	require.Equal(t, 4, wrong)
	require.EqualValues(t, 5, d.asked.Load())
	code, err := totp.GenerateCode(secret, time.Now())
	require.NoError(t, err)
	r := e.login(t, "198.51.100.1", "en", "ada@example.com", "RightPass!1", map[string]string{"totp": code})
	require.Equal(t, http.StatusTooManyRequests, r.status, "the right code does not lift the lock")
	e.inProgress(t, 0, 0)
	close(d.tokens)
	for tok := range d.tokens {
		s, _ := e.store.GetSessionByToken(context.Background(), tok)
		require.Nil(t, s, "a refused sign-in left a session behind")
	}
}

// An office behind one address.
func TestRightPasswordsSentTogetherAllSignIn(t *testing.T) {
	e, d := newParallelEnv(t)
	for i := range 30 {
		seedUser(t, e.store, fmt.Sprintf("user%d@example.com", i), "RightPass!1")
	}
	got := make(chan loginResult, 30)
	for i := range 30 {
		go func() {
			got <- e.login(t, "203.0.113.1", "en", fmt.Sprintf("user%d@example.com", i), "RightPass!1", nil)
		}()
	}
	e.inProgress(t, 10, 20)
	close(d.finish)
	for range 30 {
		require.Equal(t, http.StatusOK, (<-got).status)
	}
	e.inProgress(t, 0, 0)
}

func TestALockThatFallsWhileThePasswordIsComparedRefusesIt(t *testing.T) {
	e, d := newParallelEnv(t)
	seedUser(t, e.store, "ada@example.com", "RightPass!1")
	got := make(chan loginResult, 1)
	go func() { got <- e.login(t, "203.0.113.1", "en", "ada@example.com", "RightPass!1", nil) }()
	e.inProgress(t, 1, 0)
	for i := range 5 {
		e.guard.Failed(context.Background(), loginguard.Attempt{Identifier: "ada@example.com", IP: fmt.Sprintf("198.51.100.%d", i)}, loginguard.ReasonCredentials)
	}
	close(d.finish)
	r := <-got
	require.Equal(t, http.StatusTooManyRequests, r.status)
	require.Equal(t, "account", r.body["scope"])
	require.Nil(t, r.body["token"])
	s, _ := e.store.GetSessionByToken(context.Background(), <-d.tokens)
	require.Nil(t, s, "the session made while the lock fell is gone")
	e.inProgress(t, 0, 0)
}

func TestASignInWhoseTurnDoesNotComeIsToldToTryAgain(t *testing.T) {
	e, d := newParallelEnv(t)
	close(d.finish)
	e.guard.MaxWait = time.Millisecond
	seedUser(t, e.store, "ada@example.com", "RightPass!1")
	var held []*loginguard.Try
	for range 5 {
		try, v := e.guard.Begin(context.Background(), loginguard.Attempt{Identifier: "ada@example.com", IP: "198.51.100.1"}, nil)
		require.False(t, v.Blocked)
		held = append(held, try)
	}
	r := e.login(t, "203.0.113.1", "en", "ada@example.com", "RightPass!1", nil)
	require.Equal(t, http.StatusServiceUnavailable, r.status)
	require.Equal(t, "3", r.header.Get("Retry-After"))
	require.Equal(t, "busy", r.body["error"])
	require.Equal(t, "Too many sign-ins at this moment. Try again in a few seconds.", r.body["message"])
	for _, try := range held {
		try.Release()
	}
	require.Equal(t, http.StatusOK, e.login(t, "203.0.113.1", "en", "ada@example.com", "RightPass!1", nil).status)
}
