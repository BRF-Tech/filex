package db_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
)

// TestAnUpgradeKeepsEachStoragesAccessControl - task #381 changed the default
// of a NEW storage (model.RBACEnabledFor: per-item access control on), and
// nothing else: no migration touches a saved row, so a storage an older
// release left open to every signed-in account is still open after the
// upgrade, and nobody loses access by upgrading. The schema's column default
// is not changed either (every engine's INSERT names rbac_enabled; the default
// lives in the application, one place for every engine).
//
// The rows go into the schema v0.61.0 left (testdata/upgrade, the newest kept
// release when this was written), then a start migrates it to this tree.
//
// Break: add a migration that sets rbac_enabled = 1 on every storage - `acik`
// comes back closed, and every account that opened it loses it.
func TestAnUpgradeKeepsEachStoragesAccessControl(t *testing.T) {
	ctx := context.Background()
	drv, err := db.Get("sqlite")
	require.NoError(t, err)
	script, err := os.ReadFile(filepath.Join("testdata", "upgrade", "sqlite-v0.61.0.sql"))
	require.NoError(t, err)

	sqlDB, err := drv.Open(ctx, filepath.Join(t.TempDir(), "upgraded.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	_, err = sqlDB.ExecContext(ctx, string(script))
	require.NoError(t, err, "load the schema v0.61.0 left")

	// What v0.61.0 wrote: one storage open to every signed-in account, one
	// with access control, and one an older writer saved without naming the
	// column (the schema's default then: off).
	_, err = sqlDB.ExecContext(ctx, `INSERT INTO storages (name, driver, mount_path, rbac_enabled) VALUES
		('acik', 'local', '/acik', 0),
		('kapali', 'local', '/kapali', 1)`)
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(ctx, `INSERT INTO storages (name, driver, mount_path) VALUES ('eski', 'local', '/eski')`)
	require.NoError(t, err)

	require.NoError(t, db.Migrate(ctx, drv, sqlDB), "a start after the upgrade")

	store := drv.NewStore(sqlDB)
	rows, err := store.ListStorages(ctx)
	require.NoError(t, err)
	got := map[string]bool{}
	for _, st := range rows {
		got[st.Name] = st.RBACEnabled
	}
	assert.Equal(t, map[string]bool{"acik": false, "kapali": true, "eski": false}, got,
		"an upgrade keeps every storage's access control as it was saved")
}
