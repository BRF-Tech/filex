package db_test

import (
	"context"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// TestTheRewindMigrationsUpgradeAnInstallWithFiles is the upgrade from 0.75.3
// (00164), and from a build that had the change journal and no rewinds (00170):
// 00171 and 00175 on a catalogue with a file and a version in it, down again
// and up again. Nothing that was there is lost and a rewind can be kept.
func TestTheRewindMigrationsUpgradeAnInstallWithFiles(t *testing.T) {
	for _, e := range engines() {
		for name, from := range map[string]int64{"from 0.75.3": 164, "with the journal": 170} {
			t.Run(e.name+" "+name, func(t *testing.T) {
				admin := ""
				if e.dsnEnv != "" {
					admin = envOrSkip(t, e)
				}
				ctx := context.Background()
				drv, err := db.Get(e.driver)
				require.NoError(t, err)
				sqlDB, err := drv.Open(ctx, e.fresh(t, admin))
				require.NoError(t, err)
				t.Cleanup(func() { _ = sqlDB.Close() })
				bind := func(q string) string {
					if e.name == "postgres" {
						return db.DollarPlaceholders(q)
					}
					return q
				}
				goose.SetBaseFS(drv.MigrationsFS())
				defer goose.SetBaseFS(nil)
				require.NoError(t, goose.SetDialect(drv.Dialect()))
				require.NoError(t, goose.UpToContext(ctx, sqlDB, ".", from))

				st := seedLegacyStorage(t, sqlDB, e, "local")
				node := seedLegacyNode(t, sqlDB, e, st, "/a.txt", model.NodeTypeFile)
				_, err = sqlDB.Exec(bind("INSERT INTO node_versions (node_id, version_n, storage_key, size) VALUES (?,1,'.versions/1',5)"), node)
				require.NoError(t, err)
				journal := 0
				if from >= 170 {
					journal = 1
					_, err = sqlDB.Exec(bind("INSERT INTO file_changes (at_ms, storage_id, node_id, kind, path) VALUES (1000,?,?,'content','/a.txt')"), st, node)
					require.NoError(t, err)
				}

				kept := func(step string) {
					t.Helper()
					store := drv.NewStore(sqlDB)
					n, err := store.GetNode(ctx, node)
					require.NoError(t, err, step)
					require.Equal(t, "/a.txt", n.Path, step)
					vs, err := store.ListNodeVersions(ctx, node)
					require.NoError(t, err, step)
					require.Len(t, vs, 1, step)
					var lines, clients int
					require.NoError(t, sqlDB.QueryRow("SELECT COUNT(*) FROM file_changes").Scan(&lines), step)
					require.Equal(t, journal, lines, step)
					require.NoError(t, sqlDB.QueryRow("SELECT COUNT(client) FROM file_activity").Scan(&clients), step)
					x := &model.Rewind{StorageID: st, Path: "/", AtMs: 500, NewFiles: model.RewindToTrash, State: model.RewindPreparing}
					require.NoError(t, store.CreateRewind(ctx, x), step)
					got, err := store.GetRewind(ctx, x.ID)
					require.NoError(t, err, step)
					require.EqualValues(t, 500, got.AtMs, step)
					require.Equal(t, migrationCount(t, drv), appliedCount(t, sqlDB), step)
				}
				require.NoError(t, db.Migrate(ctx, drv, sqlDB))
				kept("up")

				goose.SetBaseFS(drv.MigrationsFS()) // db.Migrate clears it
				require.NoError(t, goose.DownToContext(ctx, sqlDB, ".", 170))
				require.NoError(t, db.Migrate(ctx, drv, sqlDB))
				kept("down and up again")
			})
		}
	}
}
