package proxyheader

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// The person the proxy names is not signed in to an account whose person only
// wrote their address. Every request asks, so the audit trail gets one row,
// not one a request.
func TestAddress_TheProxysPersonIsNotGivenAnAccountThatWroteTheirAddress(t *testing.T) {
	ctx := context.Background()
	d, store := initDriverWithStore(t, nil)
	bob, err := store.CreateUser(ctx, "bob@example.com", "$2a$10$hash", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	dbtest.OwnAddress(t, store, bob.ID, "alice@example.com")

	for i := 0; i < 3; i++ {
		u, err := d.Authenticate(withRoles("files.example.com", "alice@example.com", "admin"))
		assert.ErrorIs(t, err, auth.ErrUnauthorized)
		assert.Nil(t, u)
		assert.Equal(t, "address_unconfirmed", auth.SSOReason(err), "every request is told why")
	}
	assert.Equal(t, []string{"address_unconfirmed"}, auditReasons(t, store))
	groups, err := store.ListUserSSOGroups(ctx, bob.ID)
	require.NoError(t, err)
	assert.Empty(t, groups, "nothing is written to it")

	ok, err := store.ConfirmUserEmail(ctx, bob.ID, "alice@example.com")
	require.NoError(t, err)
	require.True(t, ok)
	u, err := d.Authenticate(withRoles("files.example.com", "alice@example.com", ""))
	require.NoError(t, err)
	assert.Equal(t, bob.ID, u.ID)
}

// A tenant's own address signs in that tenant's people and the platform's own,
// never another tenant's, and says nothing about them.
func TestAddress_ATenantsAddressDoesNotOpenAnotherTenantsAccount(t *testing.T) {
	ctx := context.Background()
	d, store := initDriverWithStore(t, map[string]any{"multi_tenant": true})
	acme := phSeedProvider(t, store, "acme", "acme.example.com")
	globex := phSeedProvider(t, store, "globex", "globex.example.com")
	in := func(email string, tenant int64) *model.User {
		u, err := store.CreateUser(ctx, email, "", model.RoleUser, "en", "UTC")
		require.NoError(t, err)
		require.NoError(t, store.SetUserProvider(ctx, u.ID, tenant, ""))
		return u
	}
	theirs, ours := in("theirs@example.com", acme), in("ours@example.com", globex)
	boss := in("boss@example.com", phSupertenant(t, store))

	_, err := d.Authenticate(phRequest("globex.example.com", theirs.Email))
	assert.Same(t, auth.ErrUnauthorized, err, "another tenant's account, and no word about it")
	for _, u := range []*model.User{ours, boss} {
		got, err := d.Authenticate(phRequest("globex.example.com", u.Email))
		require.NoError(t, err, u.Email)
		assert.Equal(t, u.ID, got.ID)
	}
	// An address no tenant has refuses nobody.
	got, err := d.Authenticate(phRequest("files.example.com", theirs.Email))
	require.NoError(t, err)
	assert.Equal(t, theirs.ID, got.ID)
}
