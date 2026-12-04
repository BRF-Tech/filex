//go:build linux

package pam

// What an account this provider opens at a first sign-in starts with: the New
// accounts setting (task #400, auth.StartNewAccount, GitHub discussion #148).
//
// RED PROOF (before task #400): the first sign-in opened the bare account - no
// group, no access - and on a storage with per-item access control on the
// newcomer saw an empty page; AssertGiven failed on the group and the folder.

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/testutil/newaccounttest"
)

func TestFirstSignIn_StartsWithTheNewAccountsSetting(t *testing.T) {
	t.Cleanup(perm.Invalidate)
	r := newRig(t, map[string]any{"auto_create": true})
	f := newaccounttest.Arrange(t, r.store)

	u, err := r.d.VerifyPassword(context.Background(), "alice", realPW)
	require.NoError(t, err)
	f.AssertGiven(t, r.store, u.ID)
}
