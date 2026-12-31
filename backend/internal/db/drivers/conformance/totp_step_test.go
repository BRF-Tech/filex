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

// An authenticator code is spent by exactly one of the requests that give it,
// and one from an earlier step is refused after it.
func TestUseTotpStep_OnceOnEveryDatabase(t *testing.T) {
	each(t, totpStepOnce)
}

func totpStepOnce(t *testing.T, _ *sql.DB, store db.Store, _ string) {
	ctx := context.Background()
	account := func(name string) int64 {
		t.Helper()
		u, err := store.CreateUser(ctx, fmt.Sprintf("%s-%d@example.com", name, time.Now().UnixNano()), "x", "user", "en", "UTC")
		require.NoError(t, err)
		return u.ID
	}
	ada, bob := account("step-ada"), account("step-bob")
	use := func(id, step int64) bool {
		t.Helper()
		ok, err := store.UseTotpStep(ctx, id, step)
		require.NoError(t, err)
		return ok
	}

	require.True(t, use(ada, 100))
	require.False(t, use(ada, 100), "used before")
	require.False(t, use(ada, 99), "older than the one used")
	require.True(t, use(ada, 101))
	require.True(t, use(bob, 100), "somebody else's")

	var used atomic.Int64
	errs := make(chan error, 16)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			ok, err := store.UseTotpStep(ctx, ada, 200)
			if ok {
				used.Add(1)
			}
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.EqualValues(t, 1, used.Load())

	require.NoError(t, store.ClearTotp(ctx, ada))
	require.True(t, use(ada, 100), "a new authenticator starts again")
	require.False(t, use(bob, 100))
}

// Of two confirmations of one enrolment the later leaves the secret alone.
func TestActivateTotp_TwiceKeepsTheSecret(t *testing.T) {
	each(t, func(t *testing.T, _ *sql.DB, store db.Store, _ string) {
		ctx := context.Background()
		u, err := store.CreateUser(ctx, fmt.Sprintf("twice-%d@example.com", time.Now().UnixNano()), "x", "user", "en", "UTC")
		require.NoError(t, err)
		require.NoError(t, store.ActivateTotp(ctx, u.ID))
		got, err := store.GetUser(ctx, u.ID)
		require.NoError(t, err)
		require.False(t, got.TOTPEnabled, "nothing to confirm")

		require.NoError(t, store.SetTotpPendingSecret(ctx, u.ID, "SECRET", []string{"a"}))
		for range 2 {
			require.NoError(t, store.ActivateTotp(ctx, u.ID))
			got, err = store.GetUser(ctx, u.ID)
			require.NoError(t, err)
			require.True(t, got.TOTPEnabled)
			require.Equal(t, "SECRET", got.TOTPSecret)
		}
	})
}
