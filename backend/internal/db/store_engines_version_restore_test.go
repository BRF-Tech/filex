package db_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// versionedFile is one file on a local storage and the versions of it, on the
// database of one engine, with the overwrite guard the server installs.
type versionedFile struct {
	store db.Store
	svc   *versioning.Service
	root  string
	node  *model.Node
}

// newVersionedFile makes the file "live" with n versions, "text 1" the oldest.
func newVersionedFile(t *testing.T, store db.Store, n int) *versionedFile {
	t.Helper()
	ctx := context.Background()
	dbtest.NoProtection(t, store)
	f := &versionedFile{store: store, root: t.TempDir()}
	st, err := store.CreateStorage(ctx, &model.Storage{Name: "main", Driver: "local", MountPath: f.root, Enabled: true})
	require.NoError(t, err)
	drv := &local.Driver{}
	require.NoError(t, drv.Init(ctx, map[string]any{"root": f.root}))
	f.svc = versioning.New(store, func(int64) (storage.Driver, error) { return drv, nil })
	writehook.ConfigureOverwriteGuard(f.svc.GuardOverwrite)
	t.Cleanup(func() { writehook.ConfigureOverwriteGuard(nil) })

	require.NoError(t, os.WriteFile(filepath.Join(f.root, "a.txt"), []byte("live"), 0o644))
	f.node, err = store.CreateNode(ctx, &model.Node{
		StorageID: st.ID, Name: "a.txt", Path: "/a.txt", PathHash: pathkey.Hash(st.ID, "a.txt"),
		StorageKey: "a.txt", Type: model.NodeTypeFile, Size: 4,
	})
	require.NoError(t, err)
	dir := filepath.Join(f.root, ".versions", strconv.FormatInt(f.node.ID, 10))
	require.NoError(t, os.MkdirAll(dir, 0o755))
	for i := 1; i <= n; i++ {
		body := fmt.Sprintf("text %d", i)
		require.NoError(t, os.WriteFile(filepath.Join(dir, strconv.Itoa(i)), []byte(body), 0o644))
		_, err := store.CreateNodeVersion(ctx, &model.NodeVersion{
			NodeID: f.node.ID, VersionN: i, Size: int64(len(body)),
			StorageKey: fmt.Sprintf(".versions/%d/%d", f.node.ID, i),
		})
		require.NoError(t, err)
	}
	return f
}

func (f *versionedFile) live(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.root, "a.txt"))
	require.NoError(t, err)
	return string(b)
}

// history is the versions, newest first, and what each holds: a row whose
// content is gone fails the test.
func (f *versionedFile) history(t *testing.T) ([]*model.NodeVersion, []string) {
	t.Helper()
	rows, err := f.svc.List(context.Background(), f.node.ID)
	require.NoError(t, err)
	bodies := []string{}
	for _, v := range rows {
		b, err := os.ReadFile(filepath.Join(f.root, filepath.FromSlash(v.StorageKey)))
		require.NoError(t, err, "version %d has a row and no content", v.VersionN)
		bodies = append(bodies, string(b))
	}
	return rows, bodies
}

// A restore trims the history while it holds a version of it, and which rows
// go is the database's answer (DeleteOldNodeVersions, ListNodeVersions,
// DeleteNodeVersion): the version asked for comes back, and the limit holds.
func TestVersionRestoreOnEveryEngine(t *testing.T) {
	ctx := context.Background()
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			t.Run("the oldest of a full history", func(t *testing.T) {
				sqlDB, drv := openMigrated(t, e)
				f := newVersionedFile(t, drv.NewStore(sqlDB), versioning.DefaultRetention)
				rows, _ := f.history(t)
				require.NoError(t, f.svc.Restore(ctx, f.node.ID, rows[len(rows)-1].ID, true))
				require.Equal(t, "text 1", f.live(t))
				_, bodies := f.history(t)
				require.Len(t, bodies, versioning.DefaultRetention)
				require.Equal(t, "live", bodies[0])
				require.Equal(t, "text 2", bodies[len(bodies)-1])
			})

			t.Run("with one version kept", func(t *testing.T) {
				sqlDB, drv := openMigrated(t, e)
				f := newVersionedFile(t, drv.NewStore(sqlDB), 1)
				require.NoError(t, f.store.UpsertSetting(ctx, versioning.SettingKeyKeepN, "1"))
				for _, want := range []struct{ live, kept string }{{"text 1", "live"}, {"live", "text 1"}, {"text 1", "live"}} {
					rows, _ := f.history(t)
					require.Len(t, rows, 1)
					require.NoError(t, f.svc.Restore(ctx, f.node.ID, rows[0].ID, false))
					require.Equal(t, want.live, f.live(t))
					_, bodies := f.history(t)
					require.Equal(t, []string{want.kept}, bodies)
				}
			})

			t.Run("a version that is not there", func(t *testing.T) {
				sqlDB, drv := openMigrated(t, e)
				f := newVersionedFile(t, drv.NewStore(sqlDB), versioning.DefaultRetention)
				_, before := f.history(t)
				require.ErrorIs(t, f.svc.Restore(ctx, f.node.ID, 999999, true), versioning.ErrVersionNotFound)
				require.Equal(t, "live", f.live(t))
				_, after := f.history(t)
				require.Equal(t, before, after)
			})

			// The two oldest at once, over and over. The one that comes second
			// may find its version trimmed by the first, and says so; anything
			// else is a version lost half-way.
			t.Run("two at once", func(t *testing.T) {
				sqlDB, drv := openMigrated(t, e)
				f := newVersionedFile(t, drv.NewStore(sqlDB), versioning.DefaultRetention)
				for range 10 {
					rows, bodies := f.history(t)
					type answer struct {
						body string
						err  error
					}
					answers := make(chan answer, 2)
					for _, i := range []int{len(rows) - 1, len(rows) - 2} {
						go func() { answers <- answer{bodies[i], f.svc.Restore(ctx, f.node.ID, rows[i].ID, false)} }()
					}
					restored := []string{}
					for range 2 {
						a := <-answers
						if errors.Is(a.err, versioning.ErrVersionNotFound) {
							continue
						}
						require.NoError(t, a.err)
						restored = append(restored, a.body)
					}
					require.NotEmpty(t, restored)
					require.Contains(t, restored, f.live(t))
					rows, _ = f.history(t)
					require.Len(t, rows, versioning.DefaultRetention)
				}
			})
		})
	}
}

// blockVersionDelete makes the database refuse to delete one version's row.
func blockVersionDelete(t *testing.T, e engine, sqlDB *sql.DB, id int64) {
	t.Helper()
	stmts := map[string][]string{
		"sqlite": {fmt.Sprintf(`CREATE TRIGGER keep_one BEFORE DELETE ON node_versions WHEN OLD.id = %d
			BEGIN SELECT RAISE(ABORT, 'not this one'); END`, id)},
		"postgres": {
			`CREATE FUNCTION keep_one() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'not this one'; END $$ LANGUAGE plpgsql`,
			fmt.Sprintf(`CREATE TRIGGER keep_one BEFORE DELETE ON node_versions FOR EACH ROW
				WHEN (OLD.id = %d) EXECUTE FUNCTION keep_one()`, id),
		},
		"mysql": {fmt.Sprintf(`CREATE TRIGGER keep_one BEFORE DELETE ON node_versions FOR EACH ROW
			BEGIN IF OLD.id = %d THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'not this one'; END IF; END`, id)},
	}
	for _, q := range stmts[e.name] {
		_, err := sqlDB.ExecContext(context.Background(), q)
		require.NoError(t, err)
	}
}

// A trim the database stops half-way takes the content of the rows that went
// and of no other: a version that is still listed can still be restored.
func TestVersionTrimStoppedHalfWayOnEveryEngine(t *testing.T) {
	ctx := context.Background()
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			f := newVersionedFile(t, drv.NewStore(sqlDB), 5)
			rows, _ := f.history(t)
			blockVersionDelete(t, e, sqlDB, rows[3].ID) // "text 2"
			n, err := f.svc.Cleanup(ctx, f.node.ID, 2)
			require.Error(t, err)
			require.Equal(t, 1, n)
			_, bodies := f.history(t)
			require.Equal(t, []string{"text 5", "text 4", "text 2", "text 1"}, bodies)
			require.NoFileExists(t, filepath.Join(f.root, filepath.FromSlash(rows[2].StorageKey)))
		})
	}
}

// Versions of one file taken at the same moment, by two servers on one
// database and one storage, with restores among them: every one of them is
// kept under a number of its own, with its content.
func TestVersionsTakenAtOnceOnEveryEngine(t *testing.T) {
	ctx := context.Background()
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			f := newVersionedFile(t, drv.NewStore(sqlDB), 1)
			require.NoError(t, f.store.UpsertSetting(ctx, versioning.SettingKeyKeepN, "1000"))
			other := versioning.New(f.store, f.svc.Resolver)
			rows, _ := f.history(t)
			errs := make(chan error, 40)
			for i := range 40 {
				svc := []*versioning.Service{f.svc, other}[i%2]
				go func() {
					if i%8 == 7 {
						errs <- f.svc.Restore(ctx, f.node.ID, rows[0].ID, true)
						return
					}
					_, err := svc.Snapshot(ctx, f.node.ID)
					errs <- err
				}()
			}
			for range 40 {
				require.NoError(t, <-errs)
			}
			_, bodies := f.history(t)
			require.Len(t, bodies, 41)
		})
	}
}
