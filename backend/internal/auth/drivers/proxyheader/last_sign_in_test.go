package proxyheader

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// Every request through the header proxy is a sign-in, so the driver stamps
// "Last sign-in" itself. An account switched off, or waiting for an
// administrator, is refused by the middleware right after: those requests are
// not sign-ins and leave the stamp alone. The next request after the account
// is switched on is one.
func TestAuthenticate_ABlockedAccountIsNotStampedAsSignedIn(t *testing.T) {
	ctx := context.Background()
	for _, reason := range []string{"", model.DisabledPendingApproval} {
		t.Run("reason="+reason, func(t *testing.T) {
			_, store := dbtest.NewTestDB(t)
			d := New(store)
			require.NoError(t, d.Init(ctx, map[string]any{"trusted_proxies": []string{"127.0.0.1/32"}}))
			u, err := store.CreateUser(ctx, "held@example.com", "", model.RoleUser, "en", "UTC")
			require.NoError(t, err)
			require.NoError(t, store.SetUserEnabled(ctx, u.ID, false))
			if reason != "" {
				require.NoError(t, store.SetUserDisabledReason(ctx, u.ID, reason))
			}
			request := func() *model.User {
				r := httptest.NewRequest("GET", "/api/auth/me", nil)
				r.RemoteAddr = "127.0.0.1:8888"
				r.Header.Set("X-Auth-User", "held@example.com")
				got, err := d.Authenticate(r)
				require.NoError(t, err)
				return got
			}

			assert.False(t, request().Enabled, "the driver still resolves it; the middleware refuses it")
			after, err := store.GetUser(ctx, u.ID)
			require.NoError(t, err)
			assert.Nil(t, after.LastLoginAt, "a refused request is not a sign-in")

			require.NoError(t, store.SetUserEnabled(ctx, u.ID, true))
			assert.True(t, request().Enabled)
			after, err = store.GetUser(ctx, u.ID)
			require.NoError(t, err)
			assert.NotNil(t, after.LastLoginAt, "the first request it may make is")
		})
	}
}
