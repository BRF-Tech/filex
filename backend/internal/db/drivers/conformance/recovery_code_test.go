package conformance_test

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
)

// A two-factor recovery code is spent by exactly one of the requests that give
// it. The column is TEXT, JSON or JSONB by database, and each driver takes the
// code out with a statement of its own.
func TestUseTotpRecoveryCode_OnceOnEveryDatabase(t *testing.T) {
	each(t, recoveryCodeOnce)
}

func recoveryCodeOnce(t *testing.T, _ *sql.DB, store db.Store, _ string) {
	ctx := context.Background()
	u, err := store.CreateUser(ctx, fmt.Sprintf("recovery-%d@example.com", time.Now().UnixNano()), "x", "user", "en", "UTC")
	require.NoError(t, err)
	codes := []string{"sha256:a", "sha256:b", "sha256:c", "sha256:d", "sha256:e"}
	use := func(code string) bool {
		t.Helper()
		ok, err := store.UseTotpRecoveryCode(ctx, u.ID, code)
		require.NoError(t, err)
		return ok
	}
	left := func() []string {
		t.Helper()
		got, err := store.GetUser(ctx, u.ID)
		require.NoError(t, err)
		return got.TOTPRecoveryCodes
	}

	require.NoError(t, store.SetTotpPendingSecret(ctx, u.ID, "SECRET", codes))
	require.False(t, use("sha256:a"), "an enrolment nobody confirmed")
	require.NoError(t, store.ActivateTotp(ctx, u.ID))
	require.False(t, use("sha256:none"))
	require.False(t, use(""))
	require.Equal(t, codes, left())

	require.True(t, use("sha256:b"))
	require.False(t, use("sha256:b"), "used before")
	require.Equal(t, []string{"sha256:a", "sha256:c", "sha256:d", "sha256:e"}, left())

	// Every code at once, each by several requests.
	var used atomic.Int64
	errs := make(chan error, 16)
	var wg sync.WaitGroup
	for _, code := range left() {
		for range 4 {
			wg.Go(func() {
				ok, err := store.UseTotpRecoveryCode(ctx, u.ID, code)
				if ok {
					used.Add(1)
				}
				errs <- err
			})
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.EqualValues(t, 4, used.Load())
	require.Empty(t, left())

	// New codes waiting to be confirmed while two-factor is on.
	require.NoError(t, store.SetTotpPendingSecret(ctx, u.ID, "OTHER", codes))
	require.False(t, use("sha256:a"))
}
