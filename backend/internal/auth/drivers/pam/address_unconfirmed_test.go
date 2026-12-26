//go:build linux

package pam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// A machine account is not signed in to a filex account whose person only
// wrote its address, and a setup test makes no administrator of one.
func TestAddress_AMachineAccountIsNotGivenAnAccountThatWroteItsAddress(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, map[string]any{"show_refusal_reason": true, "auto_create": true})
	bob := addUser(t, r.store, "bob@example.test")
	dbtest.OwnAddress(t, r.store, bob.ID, "alice@local")

	u, err := r.d.VerifyPassword(ctx, "alice", realPW)
	assert.ErrorIs(t, err, auth.ErrUnauthorized)
	assert.Nil(t, u)
	assert.Equal(t, "address_unconfirmed", auth.SSOReason(err))
	assert.Equal(t, []string{"address_unconfirmed"}, refusals(t, r.store))
	_, err = r.d.VerifyPassword(ctx, "alice", "wrong")
	assert.Same(t, auth.ErrUnauthorized, err)

	assert.ErrorIs(t, r.d.GrantTestAccount(ctx, r.store, map[string]any{},
		&auth.TestAccount{Username: "alice", Email: "alice@local", Provider: Name, Subject: subjectOf("1001", "alice")}), auth.ErrAddressUnconfirmed)
	after, err := r.store.GetUser(ctx, bob.ID)
	require.NoError(t, err)
	assert.Equal(t, model.RoleUser, after.Role)

	ok, err := r.store.ConfirmUserEmail(ctx, bob.ID, "alice@local")
	require.NoError(t, err)
	require.True(t, ok)
	u, err = r.d.VerifyPassword(ctx, "alice", realPW)
	require.NoError(t, err)
	assert.Equal(t, bob.ID, u.ID)

	off := newRig(t, map[string]any{"auto_create": true})
	eve := addUser(t, off.store, "eve@example.test")
	dbtest.OwnAddress(t, off.store, eve.ID, "alice@local")
	_, err = off.d.VerifyPassword(ctx, "alice", realPW)
	assert.Same(t, auth.ErrUnauthorized, err, "off: the wrong-password answer")
}
