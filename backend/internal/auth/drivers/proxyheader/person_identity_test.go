package proxyheader

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
)

// named is a request for a person the proxy knows by user, email and, when the
// proxy sends one, a permanent id.
func named(user, email, id string) *http.Request {
	r := phRequest("files.example.com", user)
	r.Header.Set("X-Auth-Email", email)
	if id != "" {
		r.Header.Set("X-Auth-Id", id)
	}
	return r
}

// Without an identity header a person is their user name: an address changed
// on either side keeps the account.
func TestPerson_AnAccountIsFoundByItsUserName(t *testing.T) {
	ctx := context.Background()
	d, store := initDriverWithStore(t, nil)
	alice, err := d.Authenticate(named("alice", "alice@example.com", ""))
	require.NoError(t, err)

	require.NoError(t, store.UpdateUserEmail(ctx, alice.ID, "alice@home.example"))
	for _, email := range []string{"alice@example.com", "alice.married@example.com"} {
		again, err := d.Authenticate(named("alice", email, ""))
		require.NoError(t, err)
		assert.Equal(t, alice.ID, again.ID)
	}

	// Somebody else with her address does not get the account.
	require.NoError(t, store.UpdateUserEmail(ctx, alice.ID, "alice@example.com"))
	for i := 0; i < 2; i++ {
		u, err := d.Authenticate(named("mallory", "alice@example.com", ""))
		assert.ErrorIs(t, err, auth.ErrUnauthorized)
		assert.Nil(t, u)
		assert.Equal(t, auth.SSOReasonIdentityMismatch, auth.SSOReason(err))
	}
	assert.Equal(t, []string{auth.SSOReasonIdentityMismatch}, auditReasons(t, store), "one row, not one a request")
}

// With one, that is who they are; an account bound by the user name before the
// header was configured moves to it.
func TestPerson_TheIdentityHeaderTakesOver(t *testing.T) {
	ctx := context.Background()
	before, store := initDriverWithStore(t, nil)
	alice, err := before.Authenticate(named("alice", "alice@example.com", ""))
	require.NoError(t, err)

	d := New(store)
	require.NoError(t, d.Init(ctx, map[string]any{"trusted_proxies": []string{"127.0.0.0/8"}, "header_id": "X-Auth-Id"}))
	u, err := d.Authenticate(named("alice", "alice@example.com", "7f3a"))
	require.NoError(t, err)
	require.Equal(t, alice.ID, u.ID)
	rows, err := store.ListUserIdentities(ctx, alice.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.UserIdentity{UserID: alice.ID, Provider: "proxy-header", Subject: "id:7f3a", LoginAddress: "alice@example.com"}, *rows[0])

	// Renamed at the identity provider, with another address: still her.
	u, err = d.Authenticate(named("alice.smith", "alice.smith@example.com", "7f3a"))
	require.NoError(t, err)
	assert.Equal(t, alice.ID, u.ID)
	// Her old name and address, given to somebody else: not her.
	u, err = d.Authenticate(named("alice", "alice@example.com", "9c01"))
	assert.ErrorIs(t, err, auth.ErrUnauthorized)
	assert.Nil(t, u)
}
