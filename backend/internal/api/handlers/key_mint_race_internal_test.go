package handlers

// A key asked for while the sign-in that asks for it ends. Both doors that make
// one read the account first and wrote the key as a step of its own, so a
// password change or a "Disconnect" in between left the new key open.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// afterRead runs meanwhile once, right after the account was read.
type afterRead struct {
	db.Store
	meanwhile func()
}

func (s *afterRead) GetUser(ctx context.Context, id int64) (*model.User, error) {
	u, err := s.Store.GetUser(ctx, id)
	if run := s.meanwhile; run != nil {
		s.meanwhile = nil
		run()
	}
	return u, err
}

func TestKeyMint_APasswordChangeDuringASignInLeavesNoKey(t *testing.T) {
	ctx := context.Background()
	for _, source := range []string{model.TokenSourceDesktop, model.TokenSourceConnect} {
		for _, changed := range []bool{true, false} {
			_, store := dbtest.NewTestDB(t)
			u, err := store.CreateUser(ctx, "me@race.local", "old", model.RoleUser, "en", "UTC")
			require.NoError(t, err)
			racing := &afterRead{Store: store, meanwhile: func() {
				if changed {
					require.NoError(t, store.UpdateUserPassword(ctx, u.ID, "new"))
				}
			}}
			w := httptest.NewRecorder()
			_, ok := NewDesktopAuth(racing).issue(w, httptest.NewRequest(http.MethodPost, "/api/auth/desktop/exchange", nil),
				&desktopPending{userID: u.ID, email: u.Email, label: "phone", scopes: "read", source: source, stamp: auth.SignInStamp(u)}, "plain-key")
			keys, err := store.ListAPITokensByUser(ctx, u.ID)
			require.NoError(t, err)
			if changed {
				assert.False(t, ok, source)
				assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
				assert.Empty(t, keys, source)
				continue
			}
			assert.True(t, ok, "%s: %s", source, w.Body.String())
			assert.Len(t, keys, 1, source)
		}
	}
}

func TestKeyMint_ASignInThatEndedMakesNoKey(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		withKey bool
		end     func(t *testing.T, store db.Store, uid, key int64)
		status  int
	}{
		"browser, the password changed": {false, func(t *testing.T, store db.Store, uid, _ int64) {
			require.NoError(t, store.UpdateUserPassword(ctx, uid, "new"))
		}, http.StatusUnauthorized},
		"device, disconnected": {true, func(t *testing.T, store db.Store, _, key int64) {
			require.NoError(t, store.DeleteAPIToken(ctx, key))
		}, http.StatusUnauthorized},
		"browser, nothing happened": {false, nil, http.StatusCreated},
		"device, nothing happened":  {true, nil, http.StatusCreated},
		// The device the password was changed on stays signed in.
		"device, the password changed": {true, func(t *testing.T, store db.Store, uid, _ int64) {
			require.NoError(t, store.UpdateUserPassword(ctx, uid, "new"))
		}, http.StatusCreated},
	} {
		t.Run(name, func(t *testing.T) {
			_, store := dbtest.NewTestDB(t)
			u, err := store.CreateUser(ctx, "me@race.local", "old", model.RoleUser, "en", "UTC")
			require.NoError(t, err)
			device, err := store.CreateAPIToken(ctx, &model.APIToken{
				UserID: u.ID, Label: "phone", TokenHash: "h-phone", Scopes: "read,write", Kind: model.TokenKindUser, Source: model.TokenSourceDesktop,
			})
			require.NoError(t, err)
			// What the request was let in with, read before the end.
			rctx := auth.WithUser(ctx, u)
			if c.withKey {
				rctx = auth.WithToken(rctx, device)
			}
			if c.end != nil {
				c.end(t, store, u.ID, device.ID)
			}
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/api/tokens", strings.NewReader(`{"label":"folder","scopes":"read","for_device":true}`))
			NewSelfTokens(store, nil, nil).Create(w, r.WithContext(rctx))
			assert.Equal(t, c.status, w.Code, w.Body.String())
			keys, err := store.ListAPITokensByUser(ctx, u.ID)
			require.NoError(t, err)
			made := 0
			for _, k := range keys {
				if k.Label == "folder" {
					made++
				}
			}
			assert.Equal(t, c.status == http.StatusCreated, made == 1)
		})
	}
}
