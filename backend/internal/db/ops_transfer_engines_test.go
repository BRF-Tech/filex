package db_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
)

// The transfer lane's journal and the queue's pruning, on every engine: a
// file's step is written twice under one key (writing, then verified - an
// upsert in each engine's own words), an ok transfer forgets its steps, a
// partial one keeps them for its Retry, and a finished row older than the
// retention goes with its steps while a recent one stays. The cutoff is each
// engine's own "now minus N seconds" against what its CURRENT_TIMESTAMP wrote.
func TestTransferJournalAndPruneOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()

			mk := func(name string) (*model.Storage, storage.Driver, string) {
				root := t.TempDir()
				d := &local.Driver{}
				require.NoError(t, d.Init(ctx, map[string]any{"root": root}))
				cfg := strings.ReplaceAll(strings.ReplaceAll(root, `\`, `\\`), `"`, `\"`)
				st, err := store.CreateStorage(ctx, &model.Storage{
					Name: name, Driver: "local", MountPath: "/" + name, Enabled: true,
					ConfigJSON: json.RawMessage(`{"root":"` + cfg + `"}`),
				})
				require.NoError(t, err)
				return st, d, root
			}
			stA, drvA, rootA := mk("alpha")
			stB, drvB, _ := mk("beta")
			require.NoError(t, os.WriteFile(filepath.Join(rootA, "x"), []byte("x"), 0o644))
			require.NoError(t, os.MkdirAll(filepath.Join(rootA, "dir"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(rootA, "dir", "y"), []byte("y"), 0o644))

			queue := ops.NewForDialect(sqlDB, e.driver, func(id int64) (storage.Driver, error) {
				switch id {
				case stA.ID:
					return drvA, nil
				case stB.ID:
					return drvB, nil
				}
				return nil, fmt.Errorf("unknown storage %d", id)
			})
			require.NoError(t, queue.Migrate(ctx))
			run, stop := context.WithCancel(ctx)
			t.Cleanup(func() { stop(); queue.Stop() })
			go queue.Run(run)

			finish := func(op *ops.Op) *ops.Op {
				t.Helper()
				deadline := time.Now().Add(20 * time.Second)
				for {
					cur, err := queue.Get(ctx, op.ID)
					require.NoError(t, err)
					switch cur.Status {
					case ops.StatusOK, ops.StatusFailed, ops.StatusPartial, ops.StatusCancelled:
						return cur
					}
					require.True(t, time.Now().Before(deadline), "op %d never finished (%s)", op.ID, cur.Status)
					time.Sleep(20 * time.Millisecond)
				}
			}
			steps := func(id int64) int {
				t.Helper()
				q := `SELECT COUNT(*) FROM op_transfer_steps WHERE op_id=?`
				if e.driver == "postgres" {
					q = `SELECT COUNT(*) FROM op_transfer_steps WHERE op_id=$1`
				}
				var n int
				require.NoError(t, sqlDB.QueryRowContext(ctx, q, id).Scan(&n))
				return n
			}

			okOp, err := queue.SubmitTo(ctx, ops.OpCopy, stA.ID, stB.ID, []string{"x"}, "/")
			require.NoError(t, err)
			require.Equal(t, ops.StatusOK, finish(okOp).Status)
			// The row says ok first and the steps go right after it (execute in
			// ops/service.go): counted at once, the 0.74.0 gate still saw them.
			require.Eventually(t, func() bool { return steps(okOp.ID) == 0 }, 10*time.Second, 20*time.Millisecond, "an ok transfer forgets its steps")

			partial, err := queue.SubmitTo(ctx, ops.OpCopy, stA.ID, stB.ID, []string{"missing", "dir"}, "/")
			require.NoError(t, err)
			require.Equal(t, ops.StatusPartial, finish(partial).Status)
			require.NotZero(t, steps(partial.ID), "a partial transfer keeps its steps")

			n, err := queue.PruneFinished(ctx, ops.FinishedRetention)
			require.NoError(t, err)
			require.Zero(t, n, "nothing is old enough")

			age := map[string]string{
				"sqlite":   `UPDATE pending_ops SET finished_at=datetime(finished_at, '-31 days') WHERE finished_at IS NOT NULL`,
				"postgres": `UPDATE pending_ops SET finished_at=finished_at - INTERVAL '31 days' WHERE finished_at IS NOT NULL`,
				"mysql":    `UPDATE pending_ops SET finished_at=finished_at - INTERVAL 31 DAY WHERE finished_at IS NOT NULL`,
			}[e.driver]
			_, err = sqlDB.ExecContext(ctx, age)
			require.NoError(t, err)

			recent, err := queue.SubmitTo(ctx, ops.OpCopy, stA.ID, stB.ID, []string{"x"}, "/")
			require.NoError(t, err)
			require.Equal(t, ops.StatusOK, finish(recent).Status)

			n, err = queue.PruneFinished(ctx, ops.FinishedRetention)
			require.NoError(t, err)
			require.Equal(t, int64(2), n, "the two aged rows go")
			_, err = queue.Get(ctx, recent.ID)
			require.NoError(t, err, "a recent row stays")
			_, err = queue.Get(ctx, partial.ID)
			require.Error(t, err)
			require.Zero(t, steps(partial.ID), "its steps went with it")
		})
	}
}
