package dbtest

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
)

// OwnAddress puts an address nobody confirmed on an account: what a version
// before addresses were confirmed left behind, and what a sign-up without a
// mail server still has. Nothing in the product writes one this way.
func OwnAddress(t *testing.T, store db.Store, userID int64, email string) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, store.UpdateUserEmail(ctx, userID, email))
	require.NoError(t, store.SetUserEmailUnconfirmed(ctx, userID))
}
