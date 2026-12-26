package auth

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// The account a person signs in to, whichever provider says who they are.
func TestSignInPerson(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	who := func(tenant int64, subject, address string) PersonSignIn {
		return PersonSignIn{
			SignInIdentity: SignInIdentity{Provider: model.IdentityWindows, Tenant: tenant, Subject: subject, Address: address},
			Driver:         "windows", Identifier: "alice", Policy: FirstLoginPolicy{AutoCreate: true},
		}
	}
	alice, created, err := SignInPerson(ctx, store, who(0, "S-1", "alice@local"))
	require.NoError(t, err)
	assert.True(t, created)

	again, created, err := SignInPerson(ctx, store, who(0, "S-1", "alice.new@local"))
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, alice.ID, again.ID, "found by the identity, whatever address comes with it")
	rows, err := store.ListUserIdentities(ctx, alice.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "alice.new@local", rows[0].LoginAddress, "and it is written down")

	_, _, err = SignInPerson(ctx, store, who(0, "S-2", "alice@local"))
	assert.ErrorIs(t, err, ErrFirstLoginRefused)
	assert.Equal(t, SSOReasonIdentityMismatch, SSOReason(err))

	// A person the provider has no identity for is not somebody bound.
	_, _, err = SignInPerson(ctx, store, who(0, "", "alice@local"))
	assert.Equal(t, SSOReasonIdentityMismatch, SSOReason(err))
	carol, err := store.CreateUser(ctx, "carol@local", "", model.RoleUser, "en", "")
	require.NoError(t, err)
	got, _, err := SignInPerson(ctx, store, who(0, "", "carol@local"))
	require.NoError(t, err)
	assert.Equal(t, carol.ID, got.ID)
	rows, err = store.ListUserIdentities(ctx, carol.ID)
	require.NoError(t, err)
	assert.Empty(t, rows)

	// An unconfirmed address is nobody's to be found by, and leaves no bind.
	dbtest.OwnAddress(t, store, carol.ID, "dave@local")
	_, _, err = SignInPerson(ctx, store, who(0, "S-4", "dave@local"))
	assert.Equal(t, SSOReasonAddressUnconfirmed, SSOReason(err))
	rows, err = store.ListUserIdentities(ctx, carol.ID)
	require.NoError(t, err)
	assert.Empty(t, rows)
}

// Two people a provider derives one address for, at the same moment: one of
// them gets the account, whoever asked first about it.
func TestSignInPerson_OneOfTwoAtOnce(t *testing.T) {
	ctx := context.Background()
	_, raw := dbtest.NewTestDB(t)
	for round := 0; round < 10; round++ {
		address := fmt.Sprintf("alice%d@local", round)
		u, err := raw.CreateUser(ctx, address, "", model.RoleUser, "en", "")
		require.NoError(t, err)
		// Both have read that nobody is bound before either binds.
		var read sync.WaitGroup
		read.Add(2)
		store := &meetingStore{Store: raw, read: &read}
		got, errs := make([]*model.User, 2), make([]error, 2)
		var wg sync.WaitGroup
		for i := range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				got[i], _, errs[i] = SignInPerson(ctx, store, PersonSignIn{Driver: "windows", Identifier: "alice",
					SignInIdentity: SignInIdentity{Provider: "windows", Subject: fmt.Sprintf("S-%d-%d", round, i), Address: address}})
			}()
		}
		wg.Wait()
		rows, err := raw.ListUserIdentities(ctx, u.ID)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		for i := range 2 {
			if rows[0].Subject == fmt.Sprintf("S-%d-%d", round, i) {
				require.NoError(t, errs[i])
				assert.Equal(t, u.ID, got[i].ID)
			} else {
				assert.Equal(t, SSOReasonIdentityMismatch, SSOReason(errs[i]))
				assert.Nil(t, got[i])
			}
		}
	}
}

// meetingStore holds every first look at an account's binds until both people
// have looked.
type meetingStore struct {
	db.Store
	read *sync.WaitGroup
}

func (s *meetingStore) ListUserIdentities(ctx context.Context, id int64) ([]*model.UserIdentity, error) {
	rows, err := s.Store.ListUserIdentities(ctx, id)
	s.read.Done()
	s.read.Wait()
	return rows, err
}

// An identity header configured later: the account moves once, to the person
// who has the earlier identity first; the next one with it is not that person.
func TestAccountByIdentity_AnEarlierIdentityMovesOnce(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	u, err := store.CreateUser(ctx, "alice@example.test", "", model.RoleUser, "en", "")
	require.NoError(t, err)
	BindNew(ctx, store, u, SignInIdentity{Provider: "proxy-header", Subject: "user:alice"})
	now := func(id string) SignInIdentity {
		return SignInIdentity{Provider: "proxy-header", Subject: "id:" + id, Earlier: "user:alice"}
	}
	// Somebody else moved it between this request's read and its write.
	got, err := AccountByIdentity(ctx, &movedStore{Store: store}, now("1"))
	require.NoError(t, err)
	assert.Nil(t, got)
	got, err = AccountByIdentity(ctx, store, now("1"))
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, u.ID, got.ID)
	got, err = AccountByIdentity(ctx, store, now("2"))
	require.NoError(t, err)
	assert.Nil(t, got)
}

type movedStore struct{ db.Store }

func (*movedStore) RebindUserIdentity(context.Context, model.UserIdentity, string) (bool, error) {
	return false, nil
}

// A bound account that moves to another tenant is found there.
func TestSignInPerson_FollowsTheAccountToItsTenant(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	acme := seedTenant(t, store, "acme", "acme.example.test")
	u, err := store.CreateUser(ctx, "alice@acme.local", "", model.RoleUser, "en", "")
	require.NoError(t, err)
	id := SignInIdentity{Provider: model.IdentityPAM, Subject: "uid:1001:alice", Address: "alice@local"}
	BindNew(ctx, store, u, id)
	require.NoError(t, store.MoveUserIdentities(ctx, u.ID, acme))
	got, err := AccountByIdentity(ctx, store, id)
	require.NoError(t, err)
	assert.Nil(t, got, "not in the tenant it left")
	id.Tenant = acme
	got, err = AccountByIdentity(ctx, store, id)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, u.ID, got.ID)
}

func TestProviderLogin(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	u, err := store.CreateUser(ctx, "alice@example.test", "", model.RoleUser, "en", "")
	require.NoError(t, err)
	BindNew(ctx, store, u, SignInIdentity{Provider: "windows", Subject: "S-1", Address: "alice@local"})
	for in, want := range map[string]string{
		"alice@example.test": "alice@local", "ALICE@Example.test": "alice@local",
		"alice": "alice", `CORP\alice`: `CORP\alice`, "bob@example.test": "bob@example.test", "alice@local": "alice@local",
	} {
		assert.Equal(t, want, ProviderLogin(ctx, store, "windows", in), in)
	}
	assert.Equal(t, "alice@example.test", ProviderLogin(ctx, store, "pam", "alice@example.test"), "another provider's bind")
}

// A subject longer than the column is kept as its digest, and two long ones
// stay two.
func TestALongIdentityIsStillOnePersons(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	long := strings.Repeat("x", 300)
	u, err := store.CreateUser(ctx, "a@example.test", "", model.RoleUser, "en", "")
	require.NoError(t, err)
	BindNew(ctx, store, u, SignInIdentity{Provider: "proxy-header", Subject: long + "1"})
	got, err := AccountByIdentity(ctx, store, SignInIdentity{Provider: "proxy-header", Subject: long + "1"})
	require.NoError(t, err)
	require.NotNil(t, got)
	got, err = AccountByIdentity(ctx, store, SignInIdentity{Provider: "proxy-header", Subject: long + "2"})
	require.NoError(t, err)
	assert.Nil(t, got)
}
