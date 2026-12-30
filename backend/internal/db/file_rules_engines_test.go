package db_test

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// versionBeforeRules is the last number before 00190; UpTo stops at whatever
// is there below it.
const versionBeforeRules = 189

// The rules' migration on a database with files and a journal in it, there and
// back, on every engine.
func TestFileRulesMigrationOnAFilledDatabase(t *testing.T) {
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
			require.NoError(t, goose.UpToContext(ctx, sqlDB, ".", versionBeforeRules))

			_, err = sqlDB.ExecContext(ctx, `INSERT INTO storages (name, driver, mount_path) VALUES ('main', 'local', '/m')`)
			require.NoError(t, err)
			var st int64
			require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT id FROM storages WHERE name = 'main'`).Scan(&st))
			for i := 1; i <= 3; i++ {
				_, err = sqlDB.ExecContext(ctx, fmt.Sprintf(`INSERT INTO file_changes (at_ms, storage_id, node_id, kind, node_type, path, dest_path, size, etag, source)
					VALUES (%d, %d, %d, 'create', 'file', '/ığ%d.txt', '', 1, 'e', 'filex')`, i, st, i, i))
				require.NoError(t, err)
			}
			require.NoError(t, goose.UpContext(ctx, sqlDB, "."))
			store := drv.NewStore(sqlDB)
			lines, err := store.ListFileChanges(ctx, st, 0, 0, 10)
			require.NoError(t, err)
			require.Len(t, lines, 3)
			require.Nil(t, lines[0].RuleID)
			require.Equal(t, "/ığ1.txt", lines[0].Path)
			rows, err := store.ListFileRules(ctx, model.FileRuleFilter{})
			require.NoError(t, err)
			require.Empty(t, rows)

			require.NoError(t, goose.DownToContext(ctx, sqlDB, ".", versionBeforeRules))
			var n int
			require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM file_changes`).Scan(&n))
			require.Equal(t, 3, n)
			require.NoError(t, goose.UpContext(ctx, sqlDB, "."))
		})
	}
}

// What two servers ask of the rules' rows at once, on every engine.
func TestFileRulesOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			st, err := store.CreateStorage(ctx, &model.Storage{Name: "main", Driver: "local", MountPath: "/m", Enabled: true})
			require.NoError(t, err)
			tenant := int64(4)
			r, err := store.CreateFileRule(ctx, &model.FileRule{TenantID: &tenant, OwnerID: 7, OwnerUID: "u", OwnerName: "Ayşe", Name: "Faturalar ığüşöç", Enabled: true,
				Trigger: model.RuleSchedule, StorageID: st.ID, FolderPath: "/Gelen", ConditionsJSON: `{"name":"%_"}`, ActionsJSON: `[]`, ScheduleJSON: `{}`,
				TimeZone: "UTC", NextDueMs: 100, SinceMs: 5, Approval: model.RuleApprovalPending})
			require.NoError(t, err)
			got, err := store.GetFileRule(ctx, r.ID)
			require.NoError(t, err)
			require.Equal(t, "Faturalar ığüşöç", got.Name)
			require.Equal(t, `{"name":"%_"}`, got.ConditionsJSON)
			require.EqualValues(t, 4, *got.TenantID)
			require.Equal(t, 1, got.Revision)
			for f, want := range map[model.FileRuleFilter]int{{OwnerID: 7}: 1, {OwnerID: 8}: 0, {StorageID: st.ID}: 1} {
				list, err := store.ListFileRules(ctx, f)
				require.NoError(t, err)
				require.Len(t, list, want, "%+v", f)
			}

			// Changed at the revision it was read at, once.
			got.Name = "x"
			ok, err := store.UpdateFileRule(ctx, got, 1)
			require.NoError(t, err)
			require.True(t, ok)
			ok, err = store.UpdateFileRule(ctx, got, 1)
			require.NoError(t, err)
			require.False(t, ok)

			race := func(what string, do func(who string) bool) {
				t.Helper()
				var wins atomic.Int32
				var wg sync.WaitGroup
				for i := range 6 {
					wg.Add(1)
					go func() {
						defer wg.Done()
						if do(fmt.Sprint("server", i)) {
							wins.Add(1)
						}
					}()
				}
				wg.Wait()
				require.EqualValues(t, 1, wins.Load(), what)
			}
			race("a due time", func(who string) bool {
				ok, err := store.ClaimFileRuleDue(ctx, r.ID, 100, who, 1000, 2000)
				require.NoError(t, err)
				return ok
			})
			race("a run for one arrival", func(string) bool {
				ok, err := store.AddFileRuleRun(ctx, &model.FileRuleRun{RuleID: r.ID, TriggerKey: "c:1:9", NodeID: 9, State: model.RuleRunWaiting, NotBeforeMs: 10, CreatedMs: 10})
				require.NoError(t, err)
				return ok
			})
			race("the run's turn", func(who string) bool {
				list, err := store.ClaimFileRuleRuns(ctx, who, 50, 500, 10)
				require.NoError(t, err)
				return len(list) == 1
			})
			race("stopping", func(string) bool {
				ok, err := store.PauseFileRule(ctx, r.ID, "too_many", 60)
				require.NoError(t, err)
				return ok
			})
			// A server that died: its lease runs out.
			list, err := store.ClaimFileRuleRuns(ctx, "other", 501, 900, 10)
			require.NoError(t, err)
			require.Len(t, list, 1)
			run := list[0]
			run.State, run.Notice, run.EndedMs, run.DestPath = model.RuleRunDone, 1, 60, "main://ı"
			ok, err = store.SaveFileRuleRun(ctx, run, "somebody else", 0)
			require.NoError(t, err)
			require.False(t, ok, "only who holds it writes it")
			ok, err = store.SaveFileRuleRun(ctx, run, "other", 0)
			require.NoError(t, err)
			require.True(t, ok)
			notices, err := store.ListFileRuleNotices(ctx, 10)
			require.NoError(t, err)
			require.Len(t, notices, 1)
			race("the notice", func(string) bool {
				n, err := store.TakeFileRuleNotices(ctx, []int64{run.ID})
				require.NoError(t, err)
				return n == 1
			})
			for want := 1; want <= 3; want++ {
				streak, err := store.CountFileRuleRun(ctx, r.ID, model.FileRuleRun{State: model.RuleRunFailed, Code: "quota", EndedMs: 70})
				require.NoError(t, err)
				require.Equal(t, want, streak)
			}
			streak, err := store.CountFileRuleRun(ctx, r.ID, model.FileRuleRun{State: model.RuleRunDone, EndedMs: 70})
			require.NoError(t, err)
			require.Zero(t, streak)
			n, err := store.PruneFileRuleRuns(ctx, 1_000_000)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)

			// A rule takes its runs with it, a storage its rules.
			_, err = store.AddFileRuleRun(ctx, &model.FileRuleRun{RuleID: r.ID, TriggerKey: "c:2:9", State: model.RuleRunWaiting, CreatedMs: 2_000_000})
			require.NoError(t, err)
			require.NoError(t, store.DeleteFileRule(ctx, r.ID))
			var left int
			require.NoError(t, sqlDB.QueryRow(`SELECT COUNT(*) FROM file_rule_runs`).Scan(&left))
			require.Zero(t, left)
		})
	}
}

// A journal line whose number is lower than one already read becomes visible
// when its transaction ends: what the rules' reading behind itself is for.
func TestFileChangesALowerNumberShowsUpLater(t *testing.T) {
	for _, e := range engines() {
		if e.name != "postgres" {
			continue
		}
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			st, err := store.CreateStorage(ctx, &model.Storage{Name: "main", Driver: "local", MountPath: "/m", Enabled: true})
			require.NoError(t, err)
			tx, err := sqlDB.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			line := func(p string) *model.FileChange {
				return &model.FileChange{AtMs: 1000, StorageID: st.ID, NodeID: 1, Kind: model.ChangeCreate, NodeType: model.NodeTypeFile, Path: p, Source: model.ChangeByFilex}
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO file_changes (at_ms, storage_id, node_id, kind, node_type, path, dest_path, size, etag, source) VALUES (1000, $1, 1, 'create', 'file', '/late', '', 0, '', 'filex')`, st.ID)
			require.NoError(t, err)
			require.NoError(t, store.AppendFileChange(ctx, line("/soon")))
			seen, err := store.ListFileChanges(ctx, st.ID, 0, 0, 10)
			require.NoError(t, err)
			require.Len(t, seen, 1)
			require.NoError(t, tx.Commit())
			after, err := store.ListFileChanges(ctx, st.ID, 0, seen[0].ID, 10)
			require.NoError(t, err)
			require.Empty(t, after, "a cursor on the number would have skipped it")
			again, err := store.ListFileChanges(ctx, st.ID, 1000-600_000, 0, 10)
			require.NoError(t, err)
			require.Len(t, again, 2, "read again from ten minutes before, it is there")
		})
	}
}
