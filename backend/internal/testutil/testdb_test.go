package testutil_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// NewTestDB hands out copies of one migrated database: a copy is what the
// migrations make, and what one test writes is in no other test's copy.
func TestNewTestDB_IsAMigratedDatabaseOfItsOwn(t *testing.T) {
	ctx := context.Background()
	schema := func(c *sql.DB) (out []string) {
		rows, err := c.QueryContext(ctx, `SELECT type || ' ' || name || ' ' || COALESCE(sql, '') FROM sqlite_master ORDER BY 1`)
		require.NoError(t, err)
		defer rows.Close()
		for rows.Next() {
			var s string
			require.NoError(t, rows.Scan(&s))
			out = append(out, s)
		}
		require.NoError(t, rows.Err())
		return out
	}

	drv := db.MustGet("sqlite")
	fresh, err := drv.Open(ctx, "file:testdb_fresh?mode=memory&cache=shared")
	require.NoError(t, err)
	defer fresh.Close()
	require.NoError(t, db.Migrate(ctx, drv, fresh))

	a, storeA := testutil.NewTestDB(t)
	b, storeB := testutil.NewTestDB(t)
	require.Equal(t, schema(fresh), schema(a))
	require.NoError(t, db.Migrate(ctx, drv, a), "nothing is left to migrate")

	testutil.SeedAdmin(t, storeA)
	na, err := storeA.CountUsers(ctx)
	require.NoError(t, err)
	nb, err := storeB.CountUsers(ctx)
	require.NoError(t, err)
	require.NotEqual(t, na, nb, "the other copy is untouched")

	var on int
	require.NoError(t, b.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&on))
	require.Equal(t, 1, on, "foreign keys hold in a copy")
}
