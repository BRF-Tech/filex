package ldap

import (
	"context"
	"testing"

	goldap "github.com/go-ldap/ldap/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
)

// A directory that sends no permanent id: its person is the address it has
// for them, bound at the first sign-in, whatever the account's address
// becomes here.
func TestPerson_WithoutAPermanentIDTheDirectorysAddressIsTheBind(t *testing.T) {
	ctx := context.Background()
	d, store, fc := fixture(t, entry("cn=alice,dc=example,dc=com", "alice@example.com"), nil)
	alice, err := d.VerifyPassword(ctx, "alice@example.com", "pw")
	require.NoError(t, err)

	require.NoError(t, store.UpdateUserEmail(ctx, alice.ID, "alice@home.example"))
	other, err := store.CreateUser(ctx, "alice@example.com", "", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	for _, typed := range []string{"alice@example.com", "alice@home.example"} {
		again, err := d.VerifyPassword(ctx, typed, "pw")
		require.NoError(t, err, typed)
		assert.Equal(t, alice.ID, again.ID, typed)
		assert.NotEqual(t, other.ID, again.ID)
		// The directory is asked about the address IT knows.
		assert.Contains(t, fc.searches[len(fc.searches)-1].Filter, "alice@example.com")
	}

	// The id becomes readable: the same account, by its id from now on.
	fc.entries = []*goldap.Entry{who("cn=alice,dc=example,dc=com", "alice@example.com", "u-alice", nil)}
	u, err := d.VerifyPassword(ctx, "alice@home.example", "pw")
	require.NoError(t, err)
	require.Equal(t, alice.ID, u.ID)
	after, err := store.GetUser(ctx, alice.ID)
	require.NoError(t, err)
	assert.NotEmpty(t, after.DirectoryID)
	u, err = d.VerifyPassword(ctx, "alice@example.com", "pw")
	require.NoError(t, err)
	assert.Equal(t, alice.ID, u.ID)
}
