package db_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

// What the first bytes of an encrypted folder's file said, kept in the
// catalogue (migration 00166), on every engine.
func TestE2EHeadOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			st := createEngineStorage(t, store)
			// More rows than one query asks for.
			var ids []int64
			for i := range 1100 {
				p := fmt.Sprintf("/f%04d", i)
				n, err := store.CreateNode(ctx, &model.Node{
					StorageID: st.ID, Name: p[1:], Path: p,
					PathHash: pathkey.Hash(st.ID, p), StorageKey: p, Type: model.NodeTypeFile,
				})
				require.NoError(t, err, e.name)
				ids = append(ids, n.ID)
			}
			got, err := store.NodeE2EHeads(ctx, ids)
			require.NoError(t, err, e.name)
			require.Empty(t, got, "%s: nobody looked yet", e.name)

			first, last := ids[0], ids[len(ids)-1]
			require.NoError(t, store.SetNodeE2EHead(ctx, first, db.E2EHead{Fingerprint: "12:1700000000000", Plain: true}))
			require.NoError(t, store.SetNodeE2EHead(ctx, last, db.E2EHead{Fingerprint: `"p:etag"`}))
			got, err = store.NodeE2EHeads(ctx, ids)
			require.NoError(t, err, e.name)
			require.Equal(t, map[int64]db.E2EHead{
				first: {Fingerprint: "12:1700000000000", Plain: true},
				last:  {Fingerprint: `"p:etag"`},
			}, got, e.name)

			// Encrypted since: the newer answer replaces the older.
			require.NoError(t, store.SetNodeE2EHead(ctx, first, db.E2EHead{Fingerprint: "125:1700000000001"}))
			got, err = store.NodeE2EHeads(ctx, []int64{first})
			require.NoError(t, err, e.name)
			require.Equal(t, map[int64]db.E2EHead{first: {Fingerprint: "125:1700000000001"}}, got, e.name)

			got, err = store.NodeE2EHeads(ctx, nil)
			require.NoError(t, err, e.name)
			require.Empty(t, got, e.name)
		})
	}
}

// versionBeforeE2EHead is the last migration before 00166.
const versionBeforeE2EHead = 165

// The upgrade to 00166 on a catalogue with a file in it, down, and up again.
func TestE2EHeadMigrationGoesUpDownAndUpOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			admin := ""
			if e.dsnEnv != "" {
				if admin = envOrSkip(t, e); admin == "" {
					return
				}
			}
			drv, err := db.Get(e.driver)
			require.NoError(t, err)
			ctx := context.Background()
			sqlDB, err := drv.Open(ctx, e.fresh(t, admin))
			require.NoError(t, err)
			t.Cleanup(func() { _ = sqlDB.Close() })

			goose.SetBaseFS(drv.MigrationsFS())
			defer goose.SetBaseFS(nil)
			require.NoError(t, goose.SetDialect(drv.Dialect()))
			require.NoError(t, goose.UpToContext(ctx, sqlDB, ".", versionBeforeE2EHead))
			store := drv.NewStore(sqlDB)
			storageID := seedLegacyStorage(t, sqlDB, e, "local")
			n, err := store.CreateNode(ctx, &model.Node{
				StorageID: storageID, Name: "a", Path: "/a",
				PathHash: pathkey.Hash(storageID, "/a"), StorageKey: "/a", Type: model.NodeTypeFile,
			})
			require.NoError(t, err, "%s: a file from before 00166", e.name)

			for _, step := range []string{"up", "up again"} {
				require.NoError(t, db.Migrate(ctx, drv, sqlDB), "%s: %s", e.name, step)
				got, err := store.NodeE2EHeads(ctx, []int64{n.ID})
				require.NoError(t, err, e.name)
				require.Empty(t, got, "%s: %s: nobody looked", e.name, step)
				require.NoError(t, store.SetNodeE2EHead(ctx, n.ID, db.E2EHead{Fingerprint: "x", Plain: true}))

				// ⚠ db.Migrate clears goose's base FS on its way out.
				goose.SetBaseFS(drv.MigrationsFS())
				require.NoError(t, goose.DownToContext(ctx, sqlDB, ".", versionBeforeE2EHead), "%s: down", e.name)
				_, err = sqlDB.ExecContext(ctx, `SELECT e2e_head FROM nodes`)
				require.Error(t, err, "%s: down drops the column", e.name)
				_, err = store.GetNode(ctx, n.ID)
				require.NoError(t, err, "%s: the row reads without the column", e.name)
			}
		})
	}
}
