package handlers

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/brf-tech/filex/backend/internal/auth"
	authlocal "github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// The clock's part of a pairing: a code that ran out is refused, and what
// ended is forgotten after a while.
func TestDevicePairing_RunsOut(t *testing.T) {
	now := time.Now()
	for _, st := range []deviceState{deviceWaiting, deviceClaimed, deviceAllowed} {
		p := &devicePairing{state: st, expires: now}
		assert.Equal(t, st, p.stateLocked(now))
		assert.Equal(t, deviceExpired, p.stateLocked(now.Add(time.Second)))
		p.refuse(now.Add(time.Second))
		assert.Equal(t, st, p.state, "an expired one is not refused afterwards")
	}
	assert.Equal(t, deviceConnected, (&devicePairing{state: deviceConnected, expires: now}).stateLocked(now.Add(time.Hour)))

	h := NewDevicePair(nil)
	for i, id := range []string{"a", "b", "c", "d", "e"} {
		h.byID[id] = &devicePairing{id: id, userID: 1, expires: now.Add(time.Duration(i) * time.Minute)}
	}
	h.byID["other"] = &devicePairing{id: "other", userID: 2, expires: now.Add(-time.Minute)}
	h.makeRoomLocked(1)
	assert.Len(t, h.byID, 5)
	assert.NotContains(t, h.byID, "a", "the person's oldest makes room")
	assert.Contains(t, h.byID, "other", "and nobody else's")
	h.sweepLocked(now.Add(time.Hour))
	assert.Empty(t, h.byID)
}

// pairStore answers about one person's session; meanwhile runs while it does.
type pairStore struct {
	db.Store
	user       *model.User
	sessionErr error
	meanwhile  func()
}

func (s *pairStore) GetUser(context.Context, int64) (*model.User, error) { return s.user, nil }

func (s *pairStore) GetSessionByToken(context.Context, string) (*model.Session, error) {
	if s.meanwhile != nil {
		s.meanwhile()
	}
	if s.sessionErr != nil {
		return nil, s.sessionErr
	}
	return &model.Session{UserID: s.user.ID}, nil
}

// A session that cannot be read is an error, not "none": a code started without
// its session would outlive the sign-out.
func TestDevicePair_StartsBoundToItsSessionOrNotAtAll(t *testing.T) {
	for name, c := range map[string]struct {
		err    error
		status int
		bound  bool
	}{
		"read":         {nil, http.StatusOK, true},
		"over":         {sql.ErrNoRows, http.StatusOK, false},
		"not readable": {errors.New("the database is away"), http.StatusInternalServerError, false},
	} {
		t.Run(name, func(t *testing.T) {
			u := &model.User{ID: 7, Email: "a@test.local", Role: model.RoleUser}
			h := NewDevicePair(NewDesktopAuth(&pairStore{user: u, sessionErr: c.err}))
			r := httptest.NewRequest(http.MethodPost, "/api/auth/device/start", nil)
			r.AddCookie(&http.Cookie{Name: authlocal.SessionCookieName, Value: "s1"})
			w := httptest.NewRecorder()
			h.Start(w, r.WithContext(auth.WithUser(r.Context(), u)))
			assert.Equal(t, c.status, w.Code, w.Body.String())
			if c.status != http.StatusOK {
				assert.Empty(t, h.byID)
				return
			}
			for _, p := range h.byID {
				assert.Equal(t, c.bound, p.session != "")
			}
		})
	}
}

// Forgotten while the store was asked: the claim must not bring it back.
func TestDevicePair_ACodeForgottenDuringTheClaimStaysForgotten(t *testing.T) {
	store := &pairStore{user: &model.User{ID: 7}}
	h := NewDevicePair(NewDesktopAuth(store))
	p := &devicePairing{id: "a", userID: 7, session: "s1", stamp: auth.SignInStamp(&model.User{}), state: deviceWaiting, ticket: sha256.Sum256([]byte("t")), expires: time.Now().Add(time.Minute)}
	h.byID["a"], h.byTicket[p.ticket] = p, p
	store.meanwhile = func() {
		h.mu.Lock()
		h.dropLocked(p)
		h.mu.Unlock()
	}
	w := httptest.NewRecorder()
	h.Claim(w, httptest.NewRequest(http.MethodPost, "/api/auth/device/claim", strings.NewReader(`{"ticket":"t","challenge":"`+strings.Repeat("A", 43)+`"}`)))
	assert.Equal(t, http.StatusGone, w.Code, w.Body.String())
	assert.Empty(t, h.byClaim)
	assert.Empty(t, h.byID)
}

func TestLoopbackAddress(t *testing.T) {
	for _, a := range []string{"http://localhost:5212", "http://127.0.0.1", "http://[::1]:5212", "http://0.0.0.0:80", "http://files.localhost"} {
		assert.True(t, loopbackAddress(a), a)
	}
	for _, a := range []string{"https://files.example.com", "http://192.168.1.50:5212", ""} {
		assert.False(t, loopbackAddress(a), a)
	}
}
