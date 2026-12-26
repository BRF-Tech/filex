package windows

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// A person is known by their SID: the address of their account is theirs to
// change, and somebody who gets their old address does not get the account.
func TestPerson_AnAccountIsFoundByItsSID(t *testing.T) {
	ctx := context.Background()
	d, store := newDriver(t, people(), map[string]any{"auto_create": true})
	ayse, err := d.VerifyPassword(ctx, "ayse", "pw-ayse")
	require.NoError(t, err)
	assert.Equal(t, "ayse@local", ayse.Email)

	require.NoError(t, store.UpdateUserEmail(ctx, ayse.ID, "ayse@example.test"))
	other, err := store.CreateUser(ctx, "ayse@local", "", model.RoleUser, "en", "")
	require.NoError(t, err)
	for _, typed := range []string{"ayse", "ayse@example.test"} {
		again, err := d.VerifyPassword(ctx, typed, "pw-ayse")
		require.NoError(t, err, typed)
		assert.Equal(t, ayse.ID, again.ID, "%s: the account at the old address is somebody else's", typed)
		assert.NotEqual(t, other.ID, again.ID)
	}
	// Not even while nobody has confirmed the new address.
	dbtest.OwnAddress(t, store, ayse.ID, "ayse.new@example.test")
	again, err := d.VerifyPassword(ctx, "ayse", "pw-ayse")
	require.NoError(t, err)
	assert.Equal(t, ayse.ID, again.ID)
}

// The same name with another SID is another person (the account was deleted and
// made again): refused until an administrator removes the bind.
func TestPerson_AnotherSIDIsAnotherPerson(t *testing.T) {
	ctx := context.Background()
	os := people()
	d, store := newDriver(t, os, map[string]any{"auto_create": true, "show_refusal_reason": true})
	ayse, err := d.VerifyPassword(ctx, "ayse", "pw-ayse")
	require.NoError(t, err)

	os.accounts[key("ayse", ".")] = fakeAccount{password: "pw-new", sid: "S-1-5-21-1000-2000-3000-2222"}
	u, err := d.VerifyPassword(ctx, "ayse", "pw-new")
	assert.ErrorIs(t, err, auth.ErrUnauthorized)
	assert.Nil(t, u)
	assert.Equal(t, auth.SSOReasonIdentityMismatch, auth.SSOReason(err))
	rows := auditRows(t, store)
	require.Len(t, rows, 1)
	assert.Equal(t, auth.SSOReasonIdentityMismatch, rows[0].Metadata["reason"])

	had, err := store.ClearUserIdentities(ctx, ayse.ID)
	require.NoError(t, err)
	require.True(t, had)
	u, err = d.VerifyPassword(ctx, "ayse", "pw-new")
	require.NoError(t, err)
	assert.Equal(t, ayse.ID, u.ID)
}

// An account from before the binds is bound by its first sign-in.
func TestPerson_AnEarlierAccountIsBoundByItsAddressOnce(t *testing.T) {
	ctx := context.Background()
	d, store := newDriver(t, people(), nil)
	old, err := store.CreateUser(ctx, "ayse@local", "", model.RoleUser, "en", "")
	require.NoError(t, err)
	u, err := d.VerifyPassword(ctx, "ayse", "pw-ayse")
	require.NoError(t, err)
	require.Equal(t, old.ID, u.ID)
	rows, err := store.ListUserIdentities(ctx, old.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.UserIdentity{UserID: old.ID, Provider: "windows", Subject: sidPerson, LoginAddress: "ayse@local"}, *rows[0])
}
