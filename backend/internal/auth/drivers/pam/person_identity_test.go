//go:build linux

package pam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
)

// A person is known by their user number and login name: the address of their
// account is theirs to change.
func TestPerson_AnAccountIsFoundByItsUserNumber(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, map[string]any{"auto_create": true})
	alice, err := r.d.VerifyPassword(ctx, "alice", realPW)
	require.NoError(t, err)
	require.NoError(t, r.store.UpdateUserEmail(ctx, alice.ID, "alice@example.test"))
	other := addUser(t, r.store, "alice@local")
	for _, typed := range []string{"alice", "alice@example.test"} {
		again, err := r.d.VerifyPassword(ctx, typed, realPW)
		require.NoError(t, err, typed)
		assert.Equal(t, alice.ID, again.ID, typed)
		assert.NotEqual(t, other.ID, again.ID)
	}
}

// Neither a login name given to somebody else nor a user number given out
// again opens the earlier person's account.
func TestPerson_ANameOrANumberUsedAgainIsAnotherPerson(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, map[string]any{"auto_create": true, "show_refusal_reason": true})
	alice, err := r.d.VerifyPassword(ctx, "alice", realPW)
	require.NoError(t, err)

	// Her account was deleted and somebody else is alice now.
	r.w.pass["alice"] = "alice:x:1044:1044:Another Alice:/home/alice:/bin/bash"
	u, err := r.d.VerifyPassword(ctx, "alice", realPW)
	assert.ErrorIs(t, err, auth.ErrUnauthorized)
	assert.Nil(t, u)
	assert.Equal(t, auth.SSOReasonIdentityMismatch, auth.SSOReason(err))
	assert.Equal(t, []string{auth.SSOReasonIdentityMismatch}, refusals(t, r.store))

	// Her number went to carol.
	r.w.pass["carol"] = "carol:x:1001:1001:Carol:/home/carol:/bin/zsh"
	carol, err := r.d.VerifyPassword(ctx, "carol", tokPW)
	require.NoError(t, err)
	assert.NotEqual(t, alice.ID, carol.ID, "carol signed in to alice's account")
	assert.Equal(t, "carol@local", carol.Email)

	had, err := r.store.ClearUserIdentities(ctx, alice.ID)
	require.NoError(t, err)
	require.True(t, had)
	u, err = r.d.VerifyPassword(ctx, "alice", realPW)
	require.NoError(t, err)
	assert.Equal(t, alice.ID, u.ID, "an administrator's decision")
}

func TestPerson_AnEarlierAccountIsBoundByItsAddressOnce(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, nil)
	old := addUser(t, r.store, "alice@local")
	u, err := r.d.VerifyPassword(ctx, "alice", realPW)
	require.NoError(t, err)
	require.Equal(t, old.ID, u.ID)
	rows, err := r.store.ListUserIdentities(ctx, old.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.UserIdentity{UserID: old.ID, Provider: "pam", Subject: "uid:1001:alice", LoginAddress: "alice@local"}, *rows[0])
}
