package ldap

import (
	"context"
	"testing"

	goldap "github.com/go-ldap/ldap/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// selfAddressed is an account whose person wrote its address.
func selfAddressed(t *testing.T, store db.Store, email string) *model.User {
	t.Helper()
	ctx := context.Background()
	u, err := store.CreateUser(ctx, "bob@example.com", "$2a$10$hash", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	dbtest.OwnAddress(t, store, u.ID, email)
	u, err = store.GetUser(ctx, u.ID)
	require.NoError(t, err)
	return u
}

// ⚠⚠ A person of the directory is not signed in to an account whose person
// only wrote their address there. With or without a permanent id: a directory
// that sends none finds its people by address at every sign-in.
func TestAddress_ADirectoryPersonIsNotGivenAnAccountThatWroteTheirAddress(t *testing.T) {
	ctx := context.Background()
	for name, e := range map[string]*goldap.Entry{
		"with a permanent id": who("cn=alice,dc=example,dc=com", "alice@example.com", "u-alice", nil),
		"without one":         entry("cn=alice,dc=example,dc=com", "alice@example.com"),
	} {
		t.Run(name, func(t *testing.T) {
			d, store, _ := fixture(t, e, map[string]any{"show_refusal_reason": true})
			bob := selfAddressed(t, store, "alice@example.com")

			_, got, err := d.Login(ctx, "alice@example.com", "pw")
			assert.ErrorIs(t, err, auth.ErrUnauthorized)
			assert.Empty(t, got)
			assert.Equal(t, "address_unconfirmed", auth.SSOReason(err))
			after, err := store.GetUser(ctx, bob.ID)
			require.NoError(t, err)
			assert.Empty(t, after.DirectoryID, "nothing is written to it")
			rows := refusedRows(t, store)
			require.Len(t, rows, 1)
			assert.Equal(t, "address_unconfirmed", rows[0].Metadata["reason"])

			// A wrong password is never told anything.
			_, _, err = d.Login(ctx, "alice@example.com", "not-pw")
			assert.Same(t, auth.ErrUnauthorized, err)

			ok, err := store.ConfirmUserEmail(ctx, bob.ID, "alice@example.com")
			require.NoError(t, err)
			require.True(t, ok)
			u, err := d.VerifyPassword(ctx, "alice@example.com", "pw")
			require.NoError(t, err)
			assert.Equal(t, bob.ID, u.ID, "confirmed, it is theirs")
		})
	}
}

// Off, the default: the answer a wrong password gets, reason in the audit
// trail only.
func TestAddress_TheReasonIsToldOnlyWhenTheOperatorSaysSo(t *testing.T) {
	d, store, _ := fixture(t, entry("cn=alice,dc=example,dc=com", "alice@example.com"), nil)
	selfAddressed(t, store, "alice@example.com")
	_, err := d.VerifyPassword(context.Background(), "alice@example.com", "pw")
	assert.Same(t, auth.ErrUnauthorized, err)
	assert.Len(t, refusedRows(t, store), 1)
}

// Directory sync does not take such an account either; it says so in its
// report, not in an audit row a run.
func TestAddress_DirectorySyncLeavesItAlone(t *testing.T) {
	ctx := context.Background()
	fc := &fakeConn{entries: []*goldap.Entry{who("cn=alice,dc=example,dc=com", "alice@example.com", "u-alice", nil)}}
	d, store := newLinkedDriver(t, fc, noGroups)
	bob := selfAddressed(t, store, "alice@example.com")
	rep, err := d.SyncDirectory(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, rep.Skipped)
	assert.NotEmpty(t, rep.Problems)
	after, err := store.GetUser(ctx, bob.ID)
	require.NoError(t, err)
	assert.Empty(t, after.DirectoryID)
	assert.Empty(t, refusedRows(t, store))
}

// The directory's own person is found by their permanent id: what they wrote
// on their page is replaced by what the directory has, which vouches for it.
func TestAddress_TheDirectorysAddressIsConfirmed(t *testing.T) {
	ctx := context.Background()
	d, store, _ := fixture(t, who("cn=alice,dc=example,dc=com", "alice@example.com", "u-alice", nil), nil)
	alice, err := d.VerifyPassword(ctx, "alice@example.com", "pw")
	require.NoError(t, err)
	dbtest.OwnAddress(t, store, alice.ID, "someone@example.com")
	again, err := d.VerifyPassword(ctx, "alice@example.com", "pw")
	require.NoError(t, err)
	assert.Equal(t, alice.ID, again.ID)
	after, err := store.GetUser(ctx, alice.ID)
	require.NoError(t, err)
	assert.Equal(t, "alice@example.com", after.Email)
	assert.False(t, after.EmailUnconfirmed)
}
