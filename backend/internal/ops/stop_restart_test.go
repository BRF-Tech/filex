package ops_test

// A server that stops in the middle of a job is not a person cancelling it:
// the next start carries the job on, and nothing of what the first run had
// begun is written twice, lost or left in two places (resume.go). On every
// engine the environment names (FILEX_TEST_PG_DSN, FILEX_TEST_MYSQL_DSN).
//
// RED PROOF (2026-12-24): the job in hand ended `cancelled`, which is final.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	mysqldsn "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	_ "github.com/brf-tech/filex/backend/internal/db/drivers/mysql"
	_ "github.com/brf-tech/filex/backend/internal/db/drivers/postgres"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/testutil/opswait"
)

// steppedStore is a local folder that moves and copies a folder one file at a
// time, and ends when its context does. Armed, it stops after `after` files of
// one call, or at the file `at`, until the context ends; inside the next file
// when half is set.
type steppedStore struct {
	*local.Driver
	root string
	// whole: a file is there whole or not at all, so to stop inside one is
	// to stop between its copy and the removal of its source.
	whole bool

	mu      sync.Mutex
	after   int // -1: never stops
	at      string
	half    bool
	entered chan struct{}
	once    *sync.Once
	// refuse, when set, is asked before each file and its error is the
	// storage's.
	refuse func(src, dst string) error
}

// objectStore is one behaving like an object store: a folder is its objects,
// and an empty one the hidden marker in it.
type objectStore struct{ *steppedStore }

func (d *objectStore) WalkTree(context.Context, string, func(storage.Object) error) error {
	return errors.New("not used by these tests")
}

func (d *objectStore) Stat(ctx context.Context, p string) (storage.Object, error) {
	o, err := d.Driver.Stat(ctx, p)
	if err == nil && o.Kind == storage.KindDirectory && len(d.keys(p)) == 0 {
		return storage.Object{}, storage.ErrNotFound
	}
	return o, err
}

func (d *objectStore) List(ctx context.Context, p string) ([]storage.Object, error) {
	all, err := d.Driver.List(ctx, p)
	var out []storage.Object
	for _, o := range all {
		if o.Name == storage.EmptyMarker || (o.Kind == storage.KindDirectory && len(d.keys(path.Join(p, o.Name))) == 0) {
			continue
		}
		out = append(out, o)
	}
	return out, err
}

func (d *objectStore) Mkdir(ctx context.Context, p string) error {
	return d.Write(ctx, path.Join(p, storage.EmptyMarker), strings.NewReader(""), 0)
}

func (d *steppedStore) arm(after int, half bool) { d.armAt(after, "", half) }

func (d *steppedStore) armAt(after int, at string, half bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.after, d.at, d.half, d.entered, d.once = after, at, half, make(chan struct{}), new(sync.Once)
}

// keys is every file under dir, the hidden markers too.
func (d *steppedStore) keys(dir string) []string {
	var keys []string
	base := filepath.Join(d.root, filepath.FromSlash(dir))
	_ = filepath.WalkDir(base, func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			rel, _ := filepath.Rel(base, p)
			keys = append(keys, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(keys)
	return keys
}

func (d *steppedStore) each(ctx context.Context, src, dst string, one func(ctx context.Context, src, dst string) error) error {
	st, err := d.Stat(ctx, src)
	if err != nil {
		return err
	}
	keys := []string{""}
	if st.Kind == storage.KindDirectory {
		keys = d.keys(src)
	}
	i := 0 // the markers are not counted
	for _, k := range keys {
		if err := ctx.Err(); err != nil {
			return err // as a request to an object store ends
		}
		d.mu.Lock()
		marker := path.Base(k) == storage.EmptyMarker
		stop, half, entered, once := d.after == i && !marker, d.half, d.entered, d.once
		refuse := d.refuse
		if d.at != "" {
			stop = path.Join(src, k) == d.at
		}
		d.mu.Unlock()
		if !marker {
			i++
		}
		if refuse != nil {
			if err := refuse(path.Join(src, k), path.Join(dst, k)); err != nil {
				return err
			}
		}
		if stop {
			if half {
				body, err := os.ReadFile(filepath.Join(d.root, filepath.FromSlash(path.Join(src, k))))
				if err != nil {
					return err
				}
				if !d.whole {
					body = body[:len(body)/2]
				}
				_ = d.Write(ctx, path.Join(dst, k), strings.NewReader(string(body)), -1)
			}
			once.Do(func() { close(entered) })
			<-ctx.Done()
			return ctx.Err()
		}
		if err := one(ctx, path.Join(src, k), path.Join(dst, k)); err != nil {
			return err
		}
	}
	return nil
}

func (d *steppedStore) Move(ctx context.Context, src, dst string) error {
	err := d.each(ctx, src, dst, d.Driver.Move)
	if err == nil {
		// No folder is left once its objects have gone.
		_ = os.RemoveAll(filepath.Join(d.root, filepath.FromSlash(src)))
	}
	return err
}

func (d *steppedStore) Copy(ctx context.Context, src, dst string) error {
	return d.each(ctx, src, dst, d.Driver.Copy)
}

type restartFixture struct {
	db      *sql.DB
	dialect string
	store   db.Store
	drv     *steppedStore
	as      storage.Driver // what the server sees: drv, or an objectStore over it
	st      *model.Storage
	svc     *ops.Service
	setup   func(*ops.Service)
	cancel  context.CancelFunc
}

// onEngines runs fn on SQLite and on each server the environment names.
func onEngines(t *testing.T, fn func(t *testing.T, sqlDB *sql.DB, store db.Store, dialect string)) {
	t.Run("sqlite", func(t *testing.T) {
		sqlDB, store := testutil.NewTestDB(t)
		fn(t, sqlDB, store, "sqlite")
	})
	name := func() string { return fmt.Sprintf("filex_opstest_%d", time.Now().UnixNano()) }
	open := func(t *testing.T, engine, admin, create, drop string, dsn string) {
		ctx := context.Background()
		drv := db.MustGet(engine)
		adminDB, err := drv.Open(ctx, admin)
		require.NoError(t, err)
		_, err = adminDB.ExecContext(ctx, create)
		require.NoError(t, err)
		conn, err := drv.Open(ctx, dsn)
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = conn.Close()
			_, _ = adminDB.ExecContext(ctx, drop)
			_ = adminDB.Close()
		})
		require.NoError(t, db.Migrate(ctx, drv, conn))
		fn(t, conn, drv.NewStore(conn), engine)
	}
	if admin := os.Getenv("FILEX_TEST_PG_DSN"); admin != "" {
		t.Run("postgres", func(t *testing.T) {
			n := name()
			u, err := url.Parse(admin)
			require.NoError(t, err)
			u.Path = "/" + n
			open(t, "postgres", admin, `CREATE DATABASE "`+n+`"`, `DROP DATABASE IF EXISTS "`+n+`" WITH (FORCE)`, u.String())
		})
	}
	if admin := os.Getenv("FILEX_TEST_MYSQL_DSN"); admin != "" {
		t.Run("mysql", func(t *testing.T) {
			n := name()
			cfg, err := mysqldsn.ParseDSN(admin)
			require.NoError(t, err)
			cfg.DBName = n
			open(t, "mysql", admin, "CREATE DATABASE `"+n+"`", "DROP DATABASE IF EXISTS `"+n+"`", cfg.FormatDSN())
		})
	}
}

func onRestart(t *testing.T, fn func(t *testing.T, f *restartFixture)) {
	onEngines(t, func(t *testing.T, sqlDB *sql.DB, store db.Store, dialect string) {
		ctx := context.Background()
		root := t.TempDir()
		drv := &steppedStore{Driver: &local.Driver{}, root: root, whole: true, after: -1}
		require.NoError(t, drv.Init(ctx, map[string]any{"root": root}))
		cfg, _ := json.Marshal(map[string]any{"root": root})
		st, err := store.CreateStorage(ctx, &model.Storage{Name: "main", Driver: "local", MountPath: "/data", Enabled: true, ConfigJSON: cfg})
		require.NoError(t, err)
		f := &restartFixture{db: sqlDB, dialect: dialect, store: store, drv: drv, as: &objectStore{drv}, st: st, setup: func(*ops.Service) {}}
		f.boot(t)
		t.Cleanup(func() { f.stop() })
		fn(t, f)
	})
}

// onDisk makes the storage one with real folders, where a copy that stops leaves
// half a file.
func (f *restartFixture) onDisk(t *testing.T) {
	t.Helper()
	f.drv.whole, f.as = false, f.drv
	f.boot(t)
}

// boot is a server start: a new queue on the same database.
func (f *restartFixture) boot(t *testing.T) {
	t.Helper()
	resolver := func(int64) (storage.Driver, error) { return f.as, nil }
	f.svc = ops.NewForDialect(f.db, f.dialect, resolver)
	f.svc.SetSync(handlers.NewManager(f.store, resolver))
	f.setup(f.svc)
	require.NoError(t, f.svc.Migrate(context.Background()))
}

func (f *restartFixture) run() {
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	go f.svc.Run(ctx)
}

func (f *restartFixture) stop() {
	if f.cancel != nil {
		f.cancel()
		f.svc.Stop()
		f.cancel = nil
	}
}

func (f *restartFixture) seed(t *testing.T, rel, body string) {
	t.Helper()
	(&opsFixture{store: f.store, drv: f.drv.Driver, st: f.st}).seedFile(t, rel, body)
}

func (f *restartFixture) seedFolder(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	of := &opsFixture{store: f.store, drv: f.drv.Driver, st: f.st}
	of.seedDir(t, dir)
	if f.drv.whole {
		require.NoError(t, f.as.(storage.Mkdirer).Mkdir(context.Background(), dir))
	}
	for n, body := range files {
		of.seedIn(t, dir, n, body)
	}
}

func (f *restartFixture) submit(t *testing.T, kind string, sources []string, dest string) int64 {
	t.Helper()
	op, err := f.svc.Submit(context.Background(), kind, f.st.ID, sources, dest)
	require.NoError(t, err)
	return op.ID
}

// stopInside starts the queue, waits until the storage is held inside the
// job, and stops the server there.
func (f *restartFixture) stopInside(t *testing.T) {
	t.Helper()
	f.run()
	f.held(t)
	f.stop()
}

func (f *restartFixture) held(t *testing.T) {
	t.Helper()
	select {
	case <-f.drv.entered:
	case <-time.After(opswait.Budget):
		t.Fatal("the job never reached the storage")
	}
}

// restart is the next start, run until op id ends.
func (f *restartFixture) restart(t *testing.T, id int64) *ops.Op {
	t.Helper()
	f.drv.arm(-1, false)
	f.boot(t)
	f.run()
	return statusWithin(t, f.svc, id, opswait.Budget)
}

// tree is every file of the storage, but for filex's own folders' content
// when hidden is false.
func (f *restartFixture) tree(t *testing.T, hidden bool) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(f.drv.root, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(f.drv.root, p)
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, ".") != hidden || path.Base(rel) == storage.EmptyMarker {
			return nil
		}
		b, err := os.ReadFile(p)
		out[rel] = string(b)
		return err
	}))
	return out
}

func (f *restartFixture) row(t *testing.T, rel string) *model.Node {
	t.Helper()
	n, _ := f.store.GetNodeByPath(context.Background(), f.st.ID, opsPathHash(f.st.ID, rel))
	return n
}

var abcd = map[string]string{"a.txt": "aaaa-1", "b.txt": "bbbb-2", "c.txt": "cccc-3", "d.txt": "dddd-4"}

func TestStop_ACopyIsCarriedOnInTheSamePlace(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		f.onDisk(t)
		f.seedFolder(t, "src", abcd)
		f.seedFolder(t, "to", nil)
		f.drv.arm(2, true) // two files whole, half of the third
		id := f.submit(t, ops.OpCopy, []string{"src"}, "to/")
		f.stopInside(t)
		mid, err := f.svc.Get(context.Background(), id)
		require.NoError(t, err)
		require.Equal(t, ops.StatusPending, mid.Status, "nobody cancelled it")
		assert.Nil(t, mid.FinishedAt)
		// Changed by somebody before the job goes on.
		require.NoError(t, os.WriteFile(filepath.Join(f.drv.root, "to", "src", "a.txt"), []byte("mine now, longer"), 0o644))

		end := f.restart(t, id)
		require.Equal(t, ops.StatusOK, end.Status, end.Error)
		assert.Equal(t, 1, end.Done)
		got := f.tree(t, false)
		assert.Equal(t, map[string]string{
			"src/a.txt": "aaaa-1", "src/b.txt": "bbbb-2", "src/c.txt": "cccc-3", "src/d.txt": "dddd-4",
			"to/src/a.txt": "mine now, longer", "to/src/b.txt": "bbbb-2", "to/src/c.txt": "cccc-3", "to/src/d.txt": "dddd-4",
		}, got)
		assert.NotNil(t, f.row(t, "to/src"), "the copy is not in the catalogue")
	})
}

func TestStop_ItemsDoneAreNotDoneAgain(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		f.seed(t, "one.txt", "one")
		f.seedFolder(t, "two", abcd)
		f.seed(t, "three.txt", "three")
		f.seedFolder(t, "to", nil)
		f.drv.arm(1, false)
		id := f.submit(t, ops.OpCopy, []string{"one.txt", "nowhere.txt", "two", "three.txt"}, "to/")
		f.stopInside(t)

		end := f.restart(t, id)
		assert.Equal(t, ops.StatusPartial, end.Status)
		assert.Equal(t, 3, end.Done)
		assert.Equal(t, 1, end.Failed)
		assert.NotEmpty(t, end.Error, "the reason of the item that failed before the stop is lost")
		got := f.tree(t, false)
		assert.Equal(t, "one", got["to/one.txt"])
		assert.Equal(t, "three", got["to/three.txt"])
		assert.Equal(t, "dddd-4", got["to/two/d.txt"])
		assert.Len(t, got, 6+6, "something was copied twice: %v", got)
	})
}

// The half of a single file is the job's own; a file somebody else put at
// that name is not, and is not replaced.
func TestStop_ACopiedFileNeverReplacesAnothers(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		f.onDisk(t)
		f.seed(t, "big.txt", "0123456789")
		f.seedFolder(t, "to", nil)
		f.drv.arm(0, true)
		id := f.submit(t, ops.OpCopy, []string{"big.txt"}, "to/")
		f.stopInside(t)
		assert.Equal(t, "01234", f.tree(t, false)["to/big.txt"])
		require.NoError(t, os.WriteFile(filepath.Join(f.drv.root, "to", "big.txt"), []byte("other"), 0o644))
		end := f.restart(t, id)
		require.Equal(t, ops.StatusOK, end.Status, end.Error)
		got := f.tree(t, false)
		assert.Equal(t, "other", got["to/big.txt"])
		assert.Equal(t, "0123456789", got["to/big-copy.txt"])
	})
}

// replicated makes the storage a bucket linked to a replication target, as the
// server hands it out.
func (f *restartFixture) replicated(t *testing.T) {
	t.Helper()
	f.as = storage.NewReplicated(&objectStore{f.drv}, nil, storage.DefaultRules(), nil, nil).Shaped()
	f.boot(t)
}

// An object store never leaves half a file, so one that only begins as its
// source does is somebody else's. A replicated one is no different: taken for
// a disk, the other file was the job's own half, and was written over.
func TestStop_AReplicatedBucketKeepsAnothersFile(t *testing.T) {
	for _, kind := range []string{ops.OpCopy, ops.OpMove} {
		t.Run(kind, func(t *testing.T) {
			onRestart(t, func(t *testing.T, f *restartFixture) {
				f.replicated(t)
				f.seedFolder(t, "src", abcd)
				f.seedFolder(t, "to", nil)
				f.drv.arm(1, false) // the first file is there, the second not
				id := f.submit(t, kind, []string{"src"}, "to/")
				f.stopInside(t)
				require.NoError(t, os.WriteFile(filepath.Join(f.drv.root, "to", "src", "b.txt"), []byte("bbb"), 0o644))

				end := f.restart(t, id)
				require.Equal(t, ops.StatusOK, end.Status, end.Error)
				got := f.tree(t, false)
				assert.Equal(t, "bbb", got["to/src/b.txt"], "somebody else's file was written over")
				assert.Equal(t, "dddd-4", got["to/src/d.txt"])
				if kind == ops.OpMove {
					assert.Equal(t, "bbbb-2", got["to/src/b-copy.txt"])
				}
			})
		})
	}
}

// The marker of a moved folder goes with it on a replicated bucket too: left
// behind, the folder came back empty with the next scan.
func TestStop_AReplicatedBucketLeavesNoEmptyFolder(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		f.replicated(t)
		f.seedFolder(t, "src", abcd)
		f.seedFolder(t, "to", nil)
		// Between the marker's copy and the removal of its source.
		f.drv.armAt(-1, "src/"+storage.EmptyMarker, true)
		id := f.submit(t, ops.OpMove, []string{"src"}, "to/")
		f.stopInside(t)

		end := f.restart(t, id)
		require.Equal(t, ops.StatusOK, end.Status, end.Error)
		assert.Len(t, f.tree(t, false), 4)
		assert.Empty(t, f.drv.keys("src"), "the old folder is still there, empty")
	})
}

func TestStop_AHalfMovedFolderArrivesWhole(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		f.onDisk(t)
		f.seedFolder(t, "src", abcd)
		f.seedFolder(t, "to", nil)
		before := f.row(t, "src")
		require.NotNil(t, before)
		f.drv.arm(2, true)
		id := f.submit(t, ops.OpMove, []string{"src"}, "to/")
		f.stopInside(t)
		mid := f.tree(t, false)
		assert.Equal(t, "cccc-3", mid["src/c.txt"], "the source left before its copy was whole")
		// Two things under one name: a file already moved, and one put at
		// its old place since.
		require.NoError(t, os.WriteFile(filepath.Join(f.drv.root, "src", "a.txt"), []byte("a new one"), 0o644))

		end := f.restart(t, id)
		require.Equal(t, ops.StatusOK, end.Status, end.Error)
		assert.Equal(t, map[string]string{
			"to/src/a.txt": "aaaa-1", "to/src/a-copy.txt": "a new one",
			"to/src/b.txt": "bbbb-2", "to/src/c.txt": "cccc-3", "to/src/d.txt": "dddd-4",
		}, f.tree(t, false))
		after := f.row(t, "to/src")
		require.NotNil(t, after, "the row did not follow")
		assert.Equal(t, before.ID, after.ID, "the folder's row was replaced, with its shares and stars")
	})
}

// A process killed between the bytes and the rows: everything had moved, and
// the row still names the old place.
func TestStop_AMoveKilledBeforeItsRowsKeepsThem(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		ctx := context.Background()
		f.seed(t, "a.txt", "hello")
		f.seedFolder(t, "to", nil)
		before := f.row(t, "a.txt")
		id := f.submit(t, ops.OpMove, []string{"a.txt"}, "to/")
		require.NoError(t, f.drv.Driver.Move(ctx, "a.txt", "to/a.txt"))
		f.step(t, id, "item:0", "to/a.txt")
		_, err := f.db.ExecContext(ctx, `UPDATE pending_ops SET status='running', started_at=CURRENT_TIMESTAMP`)
		require.NoError(t, err)

		end := f.restart(t, id)
		require.Equal(t, ops.StatusOK, end.Status, end.Error)
		after := f.row(t, "to/a.txt")
		require.NotNil(t, after, "the row of a file that had moved was dropped")
		assert.Equal(t, before.ID, after.ID)
	})
}

// The name a job had chosen is not kept while the server is down. An upload that
// was given it since has only its row there, and the job that carries on goes
// beside it.
func TestStop_ANameGivenToAnUploadSinceIsNotTaken(t *testing.T) {
	for _, kind := range []string{ops.OpMove, ops.OpCopy} {
		t.Run(kind, func(t *testing.T) {
			onRestart(t, func(t *testing.T, f *restartFixture) {
				f.seed(t, "a.txt", "hello")
				f.seedFolder(t, "to", nil)
				id := f.submit(t, kind, []string{"a.txt"}, "to/")
				f.step(t, id, "item:0", "to/a.txt")
				_, err := f.db.ExecContext(context.Background(), `UPDATE pending_ops SET status='running', started_at=CURRENT_TIMESTAMP`)
				require.NoError(t, err)
				kept := stagedRow(t, f.store, f.st, "to/a.txt")

				end := f.restart(t, id)
				require.Equal(t, ops.StatusOK, end.Status, end.Error)
				kept()
				got := f.tree(t, false)
				assert.Equal(t, "hello", got["to/a-copy.txt"])
				assert.NotContains(t, got, "to/a.txt")
			})
		})
	}
}

func (f *restartFixture) step(t *testing.T, id int64, key, value string) {
	t.Helper()
	_, err := f.db.ExecContext(context.Background(),
		fmt.Sprintf(`INSERT INTO op_transfer_steps (op_id,step_key,payload) VALUES (%d,'%x','%s')`, id, sha256.Sum256([]byte(key)), value))
	require.NoError(t, err)
}

func TestStop_AHalfDeletedFolderIsOneTrashEntry(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		f.seedFolder(t, "src", abcd)
		node := f.row(t, "src")
		f.drv.arm(2, false)
		id := f.submit(t, ops.OpDelete, []string{"src"}, "")
		f.stopInside(t)
		end := f.restart(t, id)
		require.Equal(t, ops.StatusOK, end.Status, end.Error)
		assert.Equal(t, 1, end.Done)
		assert.Empty(t, f.tree(t, false))

		row, err := f.store.GetNode(context.Background(), node.ID)
		require.NoError(t, err)
		key := strings.Trim(row.Path, "/")
		require.True(t, strings.HasPrefix(key, ops.TrashPrefix), "the row is not in the trash: %s", row.Path)
		want := map[string]string{}
		for n, body := range abcd {
			want[key+"/"+n] = body
		}
		assert.Equal(t, want, f.tree(t, true), "what the trash entry restores is not the whole folder")
	})
}

func TestStop_ADeleteLeavesWhatCameAfterIt(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		f.setup = func(s *ops.Service) { s.SetDeleteWorkers(1) }
		f.boot(t)
		f.seed(t, "one.txt", "one")
		f.seedFolder(t, "two", abcd)
		f.seed(t, "three.txt", "three")
		f.drv.arm(1, false)
		id := f.submit(t, ops.OpDelete, []string{"one.txt", "two", "two/a.txt", "three.txt"}, "")
		f.stopInside(t)
		mid, err := f.svc.Get(context.Background(), id)
		require.NoError(t, err)
		assert.Equal(t, []string{"two", "two/a.txt", "three.txt"}, mid.Sources)
		assert.Equal(t, 1, mid.Done)
		// Somebody's new file at the name of one that is in the trash.
		require.NoError(t, os.WriteFile(filepath.Join(f.drv.root, "one.txt"), []byte("new"), 0o644))
		end := f.restart(t, id)
		require.Equal(t, ops.StatusOK, end.Status, end.Error)
		assert.Equal(t, 4, end.Done)
		assert.Equal(t, 4, end.Total)
		assert.Equal(t, map[string]string{"one.txt": "new"}, f.tree(t, false))
	})
}

// The person's own Cancel is final, whatever the server does next.
func TestStop_ACancelStaysCancelled(t *testing.T) {
	for _, kind := range []string{ops.OpCopy, ops.OpMove, ops.OpDelete} {
		t.Run(kind, func(t *testing.T) {
			onRestart(t, func(t *testing.T, f *restartFixture) {
				f.seedFolder(t, "src", abcd)
				f.seedFolder(t, "to", nil)
				dest := "to/"
				if kind == ops.OpDelete {
					dest = ""
				}
				f.drv.arm(2, false)
				id := f.submit(t, kind, []string{"src"}, dest)
				f.run()
				f.held(t)
				ok, err := f.svc.Cancel(context.Background(), id)
				require.NoError(t, err)
				require.True(t, ok)
				f.stop()
				mid, err := f.svc.Get(context.Background(), id)
				require.NoError(t, err)
				assert.Equal(t, ops.StatusCancelled, mid.Status)
				f.drv.arm(-1, false)
				f.boot(t)
				f.run()
				time.Sleep(200 * time.Millisecond)
				end, err := f.svc.Get(context.Background(), id)
				require.NoError(t, err)
				assert.Equal(t, ops.StatusCancelled, end.Status, "a cancelled job was run again")
			})
		})
	}
}

// waitingWork is an upload committer and an app runner whose first run waits
// for its context to end.
type waitingWork struct {
	mu      sync.Mutex
	runs    int
	entered chan struct{}
	onStop  func()   // runs once the first run has seen its context end
	ended   []string // the status of each job it was told the queue ended
}

func (w *waitingWork) JobEnded(_ context.Context, op *ops.Op) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ended = append(w.ended, op.Status)
}

func (w *waitingWork) work(ctx context.Context) error {
	w.mu.Lock()
	w.runs++
	first := w.runs == 1
	w.mu.Unlock()
	if first {
		close(w.entered)
		<-ctx.Done()
		if w.onStop != nil {
			w.onStop()
		}
		return ctx.Err()
	}
	return nil
}
func (w *waitingWork) CommitUpload(ctx context.Context, _ string, _ func(int64, int64)) error {
	return w.work(ctx)
}
func (w *waitingWork) RunPluginAction(ctx context.Context, _ *ops.Op, _ func(int64, int64)) error {
	return w.work(ctx)
}

func TestStop_UploadsAndAppJobsRunAgain(t *testing.T) {
	for _, kind := range []string{ops.OpUploadCommit, ops.OpPluginAction} {
		t.Run(kind, func(t *testing.T) {
			onRestart(t, func(t *testing.T, f *restartFixture) {
				w := &waitingWork{entered: make(chan struct{})}
				f.setup = func(s *ops.Service) { s.SetUploadCommitter(w); s.SetPluginRunner(w) }
				f.boot(t)
				id := f.submit(t, kind, []string{"x"}, "job")
				f.run()
				<-w.entered
				f.stop()
				mid, err := f.svc.Get(context.Background(), id)
				require.NoError(t, err)
				assert.Equal(t, ops.StatusPending, mid.Status)
				end := f.restart(t, id)
				assert.Equal(t, ops.StatusOK, end.Status, end.Error)
				assert.Equal(t, 2, w.runs)
			})
		})
	}
}

// An archive job lives in memory (it may carry a password): it cannot be
// carried on, and says so instead of "cancelled".
func TestStop_AnArchiveJobSaysTheServerRestarted(t *testing.T) {
	f := newOpsFixture(t)
	entered := make(chan struct{})
	op, err := f.svc.SubmitJob(context.Background(), ops.OpArchiveCreate, f.st.ID, []string{"a"}, "a.zip", 1,
		func(ctx context.Context, _ func(int)) error { close(entered); <-ctx.Done(); return ctx.Err() })
	require.NoError(t, err)
	run, cancel := context.WithCancel(context.Background())
	defer cancel()
	go f.svc.Run(run)
	<-entered
	cancel()
	f.svc.Stop()
	end, err := f.svc.Get(context.Background(), op.ID)
	require.NoError(t, err)
	assert.Equal(t, ops.StatusFailed, end.Status)
	assert.Equal(t, "restarted", end.ErrorCode)
}

// countingRunner counts the runs of each job.
type countingRunner struct {
	mu   sync.Mutex
	runs map[string]int
}

func (r *countingRunner) RunPluginAction(_ context.Context, op *ops.Op, _ func(int64, int64)) error {
	r.mu.Lock()
	r.runs[op.Dest]++
	r.mu.Unlock()
	time.Sleep(time.Millisecond)
	return nil
}

// Two workers on one queue take each job once.
func TestClaim_TwoWorkersNeverRunOneJobTwice(t *testing.T) {
	onEngines(t, func(t *testing.T, sqlDB *sql.DB, store db.Store, dialect string) {
		ctx := context.Background()
		st, err := store.CreateStorage(ctx, &model.Storage{Name: "main", Driver: "local", MountPath: "/data", Enabled: true, ConfigJSON: json.RawMessage(`{"root":"/x"}`)})
		require.NoError(t, err)
		r := &countingRunner{runs: map[string]int{}}
		mk := func() *ops.Service {
			s := ops.NewForDialect(sqlDB, dialect, func(int64) (storage.Driver, error) { return &local.Driver{}, nil })
			s.SetPluginRunner(r)
			return s
		}
		a, b := mk(), mk()
		const jobs = 60
		for i := range jobs {
			_, err := a.Submit(ctx, ops.OpPluginAction, st.ID, []string{"x"}, fmt.Sprintf("job-%d", i))
			require.NoError(t, err)
		}
		run, cancel := context.WithCancel(ctx)
		go a.Run(run)
		go b.Run(run)
		defer func() { cancel(); a.Stop(); b.Stop() }()
		require.Eventually(t, func() bool {
			a.Poke()
			b.Poke()
			var left int
			return sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM pending_ops WHERE status <> 'ok'`).Scan(&left) == nil && left == 0
		}, opswait.Budget, 50*time.Millisecond)
		r.mu.Lock()
		defer r.mu.Unlock()
		assert.Len(t, r.runs, jobs)
		for job, n := range r.runs {
			assert.Equal(t, 1, n, "%s ran %d times", job, n)
		}
	})
}

// refuse makes the database refuse every write that gives a queue row the
// status, as a full or locked one does; the returned func lets it answer.
func refuse(t *testing.T, sqlDB *sql.DB, status string) (answer func()) {
	t.Helper()
	ctx := context.Background()
	_, err := sqlDB.ExecContext(ctx, `CREATE TRIGGER refuse_status BEFORE UPDATE ON pending_ops WHEN NEW.status='`+status+`' AND OLD.status<>NEW.status BEGIN SELECT RAISE(FAIL, 'refused by the test'); END`)
	require.NoError(t, err)
	return func() {
		_, err := sqlDB.ExecContext(ctx, `DROP TRIGGER refuse_status`)
		require.NoError(t, err)
	}
}

func rawStatus(t *testing.T, sqlDB *sql.DB, id int64) string {
	t.Helper()
	var s string
	require.NoError(t, sqlDB.QueryRowContext(context.Background(), `SELECT status FROM pending_ops WHERE id=?`, id).Scan(&s))
	return s
}

// A claimed job whose put-back the database refuses too is not left "running"
// until the next start: the write is tried until it lands, and then the job
// runs, in the same process.
func TestClaim_APutBackThatFailsIsTriedAgain(t *testing.T) {
	f := newOpsFixture(t)
	sqlDB := dbOf(t, f)
	r := &countingRunner{runs: map[string]int{}}
	f.svc.SetPluginRunner(r)
	ctx := context.Background()
	op, err := f.svc.Submit(ctx, ops.OpPluginAction, f.st.ID, []string{"a"}, "job")
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(ctx, `UPDATE pending_ops SET created_at='unreadable' WHERE id=?`, op.ID)
	require.NoError(t, err)
	answer := refuse(t, sqlDB, ops.StatusPending)
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	go f.svc.Run(run)
	defer f.svc.Stop()
	require.Eventually(t, func() bool { return rawStatus(t, sqlDB, op.ID) == ops.StatusRunning }, opsWait, 5*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	_, err = sqlDB.ExecContext(ctx, `UPDATE pending_ops SET created_at=CURRENT_TIMESTAMP WHERE id=?`, op.ID)
	require.NoError(t, err)
	answer()
	end := statusWithin(t, f.svc, op.ID, 20*time.Second)
	assert.Equal(t, ops.StatusOK, end.Status)
	assert.Equal(t, 1, r.runs["job"])
}

// The same for how a job ended.
func TestClaim_AnEndThatFailsToBeWrittenIsWrittenLater(t *testing.T) {
	f := newOpsFixture(t)
	sqlDB := dbOf(t, f)
	r := &countingRunner{runs: map[string]int{}}
	f.svc.SetPluginRunner(r)
	ctx := context.Background()
	op, err := f.svc.Submit(ctx, ops.OpPluginAction, f.st.ID, []string{"a"}, "job")
	require.NoError(t, err)
	answer := refuse(t, sqlDB, ops.StatusOK)
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	go f.svc.Run(run)
	defer f.svc.Stop()
	require.Eventually(t, func() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.runs["job"] == 1 }, opsWait, 5*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, ops.StatusRunning, rawStatus(t, sqlDB, op.ID))
	answer()
	end := statusWithin(t, f.svc, op.ID, 20*time.Second)
	assert.Equal(t, ops.StatusOK, end.Status)
	assert.Equal(t, 1, r.runs["job"], "the job was run again")
}

// A row that cannot be read does not keep the ones behind it waiting.
func TestClaim_AnUnreadableRowDoesNotHoldTheQueue(t *testing.T) {
	f := newOpsFixture(t)
	sqlDB := dbOf(t, f)
	r := &countingRunner{runs: map[string]int{}}
	f.svc.SetPluginRunner(r)
	ctx := context.Background()
	bad, err := f.svc.Submit(ctx, ops.OpPluginAction, f.st.ID, []string{"a"}, "bad")
	require.NoError(t, err)
	good, err := f.svc.Submit(ctx, ops.OpPluginAction, f.st.ID, []string{"a"}, "good")
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(ctx, `UPDATE pending_ops SET created_at='unreadable' WHERE id=?`, bad.ID)
	require.NoError(t, err)
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	go f.svc.Run(run)
	defer f.svc.Stop()
	assert.Equal(t, ops.StatusOK, statusWithin(t, f.svc, good.ID, 4*time.Second).Status)
	// Claimed again for a moment at every round, and put back.
	assert.Eventually(t, func() bool { return rawStatus(t, sqlDB, bad.ID) == ops.StatusPending }, opsWait, time.Millisecond)
}

// The account's permissions are asked of an item before it begins
// (SetPermissionGuard). One the stopped server had begun is finished: refusing
// the rest of it would leave its folder in two places.
func TestStop_WhatHadBegunIsNotAskedAgain(t *testing.T) {
	for _, kind := range []string{ops.OpCopy, ops.OpMove, ops.OpDelete} {
		t.Run(kind, func(t *testing.T) {
			onRestart(t, func(t *testing.T, f *restartFixture) {
				f.seedFolder(t, "src", abcd)
				f.seedFolder(t, "to", nil)
				f.svc.SetDeleteWorkers(1)
				ctx := context.Background()
				email, _ := testutil.SeedAdmin(t, f.store)
				u, err := f.store.GetUserByEmail(ctx, email)
				require.NoError(t, err)
				dest := "to/"
				if kind == ops.OpDelete {
					dest = ""
				}
				op, err := f.svc.Submit(auth.WithUser(ctx, u), kind, f.st.ID, []string{"src", "late.txt"}, dest)
				require.NoError(t, err)
				f.drv.arm(2, false)
				f.stopInside(t)
				f.seed(t, "late.txt", "late")

				var mu sync.Mutex
				var asked []string
				f.setup = func(s *ops.Service) {
					s.SetPermissionGuard(func(context.Context, *ops.Op) func(src, dst string) error {
						return func(src, dst string) error {
							mu.Lock()
							defer mu.Unlock()
							asked = append(asked, src+">"+dst)
							return errors.New("not yours")
						}
					})
				}
				end := f.restart(t, op.ID)
				assert.Equal(t, ops.StatusPartial, end.Status, end.Error)
				want := "late.txt>"
				if kind != ops.OpDelete {
					want += "to/late.txt"
				}
				assert.Equal(t, []string{want}, asked)
				got := f.tree(t, false)
				assert.Equal(t, "late", got["late.txt"])
				if kind == ops.OpCopy {
					assert.Equal(t, "aaaa-1", got["src/a.txt"])
				} else {
					assert.NotContains(t, got, "src/a.txt")
				}
				if kind != ops.OpDelete {
					assert.Equal(t, "dddd-4", got["to/src/d.txt"])
				}
			})
		})
	}
}
