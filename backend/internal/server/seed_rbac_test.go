package server

// Task #381: the storage the environment seeds on a fresh install is made like
// every other new storage - per-item access control on unless
// FILEX_DEFAULT_STORAGE_RBAC_ENABLED says otherwise.

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// Break: leave RBACEnabled out of seedDefaultStorage's row - the seeded
// storage is open to every account again, whatever the environment says.
func TestSeedDefaultStorage_PerItemAccessControlIsOnUnlessSaidOtherwise(t *testing.T) {
	off, on := false, true
	for _, c := range []struct {
		name string
		said *bool
		want bool
	}{
		{"unsaid", nil, true},
		{"said-on", &on, true},
		{"said-off", &off, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, store := testutil.NewTestDB(t)
			ctx := context.Background()
			cfg := config.Default()
			cfg.Seed.Storage = config.SeedStorage{Driver: "local", Path: t.TempDir(), RBACEnabled: c.said}

			seedDefaultStorage(ctx, store, cfg)

			rows, err := store.ListStorages(ctx)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.Equal(t, c.want, rows[0].RBACEnabled)
		})
	}
}
