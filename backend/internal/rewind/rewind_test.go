package rewind_test

// Going back to an earlier moment, on every engine the environment names
// (FILEX_TEST_PG_DSN, FILEX_TEST_MYSQL_DSN) and on SQLite: the real store with
// its journal, the real versions, trash, queue and handlers, over a folder.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mysqldsn "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/db"
	_ "github.com/brf-tech/filex/backend/internal/db/drivers/mysql"
	_ "github.com/brf-tech/filex/backend/internal/db/drivers/postgres"
	"github.com/brf-tech/filex/backend/internal/filelock"
	"github.com/brf-tech/filex/backend/internal/history"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/recovery"
	"github.com/brf-tech/filex/backend/internal/rewind"
	"github.com/brf-tech/filex/backend/internal/rowgate"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	filexsync "github.com/brf-tech/filex/backend/internal/sync"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
	"github.com/brf-tech/filex/backend/internal/testutil/opswait"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

func onEngines(t *testing.T, fn func(t *testing.T, conn *sql.DB, raw db.Store, dialect string)) {
	t.Run("sqlite", func(t *testing.T) {
		conn, store := dbtest.NewTestDB(t)
		fn(t, conn, store, "sqlite")
	})
	open := func(t *testing.T, engine, admin, create, drop, dsn string) {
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
	name := func() string { return fmt.Sprintf("filex_rewind_%d", time.Now().UnixNano()) }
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

// disk is a folder that can be told to fail, or to be watched.
type disk struct {
	*local.Driver
	fails  func(op, p string) error // asked before every change
	before func(op, p string)
	hold   func(ctx context.Context) error
	free   *uint64
}

func (d *disk) ask(ctx context.Context, op, p string) error {
	if d.before != nil {
		d.before(op, p)
	}
	if d.hold != nil {
		if err := d.hold(ctx); err != nil {
			return err
		}
	}
	if d.fails != nil {
		return d.fails(op, p)
	}
	return nil
}

func (d *disk) Write(ctx context.Context, p string, r io.Reader, n int64) error {
	if err := d.ask(ctx, "write", p); err != nil {
		return err
	}
	return d.Driver.Write(ctx, p, r, n)
}

func (d *disk) Copy(ctx context.Context, src, dst string) error {
	if err := d.ask(ctx, "copy", dst); err != nil {
		return err
	}
	return d.Driver.Copy(ctx, src, dst)
}

func (d *disk) Move(ctx context.Context, src, dst string) error {
	if err := d.ask(ctx, "move", src); err != nil {
		return err
	}
	return d.Driver.Move(ctx, src, dst)
}

func (d *disk) Space(ctx context.Context, p string) (storage.Space, error) {
	if d.free != nil {
		return storage.Space{Total: 1 << 50, Free: *d.free}, nil
	}
	return storage.Space{}, storage.ErrUnsupported
}

// admin is who takes the storage back.
const admin = -1

// world is a server with one storage.
type world struct {
	t       *testing.T
	db      *sql.DB
	raw     db.Store
	dialect string
	store   db.Store
	drv     *disk
	root    string
	st      *model.Storage
	sync    *protocolsync.Syncer
	vers    *versioning.Service
	trash   *handlers.Trash
	locks   *filelock.Service
	svc     *rewind.Service
	queue   *ops.Service
	refuses atomic.Value
	stop    func()
	admin   int64
	people  map[int64]int64
}

func newWorld(t *testing.T, conn *sql.DB, raw db.Store, dialect string) *world {
	t.Helper()
	writehook.ConfigureOverwriteGuard(nil)
	ctx := context.Background()
	w := &world{t: t, db: conn, raw: raw, dialect: dialect, root: t.TempDir(), people: map[int64]int64{}}
	w.refuses.Store("")
	w.drv = &disk{Driver: &local.Driver{}}
	require.NoError(t, w.drv.Init(ctx, map[string]any{"root": w.root}))
	w.store = quotastore.New(history.New(raw))
	cfg, err := json.Marshal(map[string]any{"root": w.root})
	require.NoError(t, err)
	w.st, err = w.store.CreateStorage(ctx, &model.Storage{Name: "main", Driver: "local", MountPath: "/m", Enabled: true,
		SyncMode: model.SyncModeOnDemand, ConfigJSON: cfg})
	require.NoError(t, err)
	// The journal has everything from long before the test.
	require.NoError(t, w.store.UpsertSetting(ctx, recovery.SettingKeySince, strconv.FormatInt(time.Now().Add(-240*time.Hour).UnixMilli(), 10)))
	resolve := func(int64) (storage.Driver, error) { return w.drv, nil }
	w.vers = versioning.New(w.store, resolve)
	tsvc := trash.New(w.store, resolve, nil)
	w.trash = handlers.NewTrash(tsvc, w.store)
	w.sync = protocolsync.New(w.store, nil, nil, writehook.OriginDAV).WithResolver(resolve)
	w.locks = filelock.New(w.store)
	w.admin = dbtest.SeedUserWithRole(t, w.store, "admin@example.com", "correct horse battery", "admin")
	w.boot()
	t.Cleanup(func() { w.stop() })
	return w
}

// boot is a server start.
func (w *world) boot() {
	w.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	resolve := func(int64) (storage.Driver, error) { return w.drv, nil }
	w.queue = ops.NewForDialect(w.db, w.dialect, resolve)
	require.NoError(w.t, w.queue.Migrate(ctx))
	versionsH := handlers.NewVersions(w.store, w.vers)
	w.svc = &rewind.Service{
		Store: w.store, Resolve: resolve, Versions: w.vers, Queue: w.queue, ACL: acl.New(w.store), Locks: w.locks,
		Syncer: func() *protocolsync.Syncer { return w.sync }, PutBack: w.trash.PutBack, Replaced: versionsH.Restored,
		Refuses: func(context.Context, int64, int64) string { return w.refuses.Load().(string) }, AtOnce: 4,
	}
	w.queue.SetRewinder(w.svc)
	over := make(chan struct{})
	queue := w.queue
	go func() { defer close(over); queue.Run(ctx) }()
	w.stop = func() { cancel(); queue.Stop(); <-over }
}

// id is the account the tests call n; 0 is nobody.
func (w *world) id(n int64) int64 {
	w.t.Helper()
	switch n {
	case 0:
		return 0
	case admin:
		return w.admin
	}
	if w.people[n] == 0 {
		name := fmt.Sprintf("p%d", n)
		u, err := w.store.CreateUser(context.Background(), name+"@example.com", "x", "user", "en", "UTC")
		require.NoError(w.t, err)
		w.people[n] = u.ID
	}
	return w.people[n]
}

func (w *world) as(user int64) context.Context {
	return quotastore.WithActor(context.Background(), w.id(user))
}

func (w *world) node(p string) *model.Node {
	w.t.Helper()
	n, err := w.store.GetNodeByPath(context.Background(), w.st.ID, pathkey.Hash(w.st.ID, p))
	if err != nil || n == nil {
		return nil
	}
	return n
}

func (w *world) must(p string) *model.Node {
	w.t.Helper()
	n := w.node(p)
	require.NotNil(w.t, n, "%s is not in the catalogue", p)
	return n
}

// write saves a file the way a mounted drive does.
func (w *world) write(user int64, p, body string) {
	w.t.Helper()
	ctx := w.as(user)
	if n := w.node(p); n != nil {
		_, err := w.vers.Snapshot(ctx, n.ID)
		require.NoError(w.t, err)
	}
	require.NoError(w.t, w.drv.Driver.Write(ctx, p, strings.NewReader(body), int64(len(body))))
	require.True(w.t, w.sync.Write(ctx, w.st, p, int64(len(body)), "text/plain"))
}

func (w *world) move(user int64, src, dst string) {
	w.t.Helper()
	ctx := w.as(user)
	require.NoError(w.t, w.sync.Relocate(ctx, w.st, src, dst, func(ctx context.Context) error { return w.drv.Driver.Move(ctx, src, dst) }))
}

func (w *world) remove(user int64, p string) {
	w.t.Helper()
	out, err := w.sync.Discard(w.as(user), w.st, w.drv, p)
	require.NoError(w.t, err)
	require.True(w.t, out.Trashed, "%s did not go to the trash", p)
}

// moment is a time everything so far is before and everything later is after.
func moment() time.Time {
	time.Sleep(4 * time.Millisecond)
	at := time.Now()
	time.Sleep(4 * time.Millisecond)
	return at
}

// tree is every file people can see, with its content.
func (w *world) tree() map[string]string {
	w.t.Helper()
	out := map[string]string{}
	require.NoError(w.t, filepath.WalkDir(w.root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(w.root, p)
		if e.IsDir() {
			if rel == ".versions" || rel == syspath.Trash {
				return filepath.SkipDir
			}
			return nil
		}
		body, err := os.ReadFile(p)
		out["/"+filepath.ToSlash(rel)] = string(body)
		return err
	}))
	return out
}

// catalogued checks that the rows say what the storage holds.
func (w *world) catalogued() {
	w.t.Helper()
	for p, body := range w.tree() {
		n := w.node(p)
		if assert.NotNil(w.t, n, "%s has no row", p) {
			assert.EqualValues(w.t, len(body), n.Size, "%s: the row's size", p)
		}
	}
}

func (w *world) preview(x *model.Rewind) *model.Rewind {
	w.t.Helper()
	x.StorageID, x.CreatedBy = w.st.ID, w.admin
	if x.NewFiles == "" {
		x.NewFiles = model.RewindToTrash
	}
	require.NoError(w.t, w.svc.Preview(w.as(admin), x))
	return w.until(x.ID, model.RewindReady)
}

func (w *world) until(id int64, state string) *model.Rewind {
	w.t.Helper()
	x := w.over(id)
	require.Equal(w.t, state, x.State, "it ended with %q", x.Error)
	return x
}

func (w *world) over(id int64) *model.Rewind {
	w.t.Helper()
	deadline := time.Now().Add(opswait.Budget)
	for {
		x, err := w.store.GetRewind(context.Background(), id)
		require.NoError(w.t, err)
		require.NotNil(w.t, x)
		if x.State != model.RewindPreparing && x.State != model.RewindRunning {
			return x
		}
		require.True(w.t, time.Now().Before(deadline), "still %s", x.State)
		time.Sleep(5 * time.Millisecond)
	}
}

func (w *world) items(id int64) map[string]*model.RewindItem {
	w.t.Helper()
	out := map[string]*model.RewindItem{}
	for after := int64(0); ; {
		page, err := w.store.ListRewindItems(context.Background(), id, model.RewindItemQuery{After: after, Limit: 300})
		require.NoError(w.t, err)
		if len(page) == 0 {
			return out
		}
		for _, i := range page {
			out[i.Path] = i
			after = i.ID
		}
	}
}

// says is the items as "status reason", by path.
func says(items map[string]*model.RewindItem) map[string]string {
	out := map[string]string{}
	for p, i := range items {
		out[p] = strings.TrimSpace(i.Status + " " + i.Reason)
	}
	return out
}

func results(items map[string]*model.RewindItem) map[string]string {
	out := map[string]string{}
	for p, i := range items {
		if i.Result != "" {
			out[p] = strings.TrimSpace(i.Result + " " + i.ResultReason)
		}
	}
	return out
}

func (w *world) start(x *model.Rewind) {
	w.t.Helper()
	require.NoError(w.t, w.svc.Start(w.as(admin), x))
}

// back previews and runs.
func (w *world) back(x *model.Rewind) *model.Rewind {
	w.t.Helper()
	x = w.preview(x)
	w.start(x)
	return w.until(x.ID, model.RewindDone)
}

func (w *world) choose(id int64, q model.RewindItemQuery, on bool) int64 {
	w.t.Helper()
	n, err := w.store.ChangeRewindItems(context.Background(), id, q, &on, "")
	require.NoError(w.t, err)
	return n
}

func (w *world) scan() {
	w.t.Helper()
	ctx := context.Background()
	st, err := w.store.GetStorage(ctx, w.st.ID)
	require.NoError(w.t, err)
	worker := filexsync.New(w.store)
	require.NoError(w.t, worker.AddStorage(ctx, st))
	defer worker.Stop()
	require.NoError(w.t, worker.Trigger(ctx, st.ID))
	run, err := w.store.GetLastSyncRun(ctx, st.ID)
	require.NoError(w.t, err)
	require.Equal(w.t, "ok", run.Status, run.Error)
}

func each(t *testing.T, fn func(t *testing.T, w *world)) {
	onEngines(t, func(t *testing.T, conn *sql.DB, raw db.Store, dialect string) {
		fn(t, newWorld(t, conn, raw, dialect))
	})
}

func code(err error) string { c, _ := apierr.CodeOf(err); return c }

func ago(d time.Duration) int64 { return time.Now().Add(d).UnixMilli() }

// ─── What comes back ───

func TestRewind_PutsBackWhatWasThere(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		const u = 5
		for p, body := range map[string]string{
			"/a/same.txt": "same", "/a/changed.txt": "then", "/a/deleted.txt": "deleted", "/a/moved.txt": "moved",
			"/b/1.txt": "one", "/b/c/2.txt": "two", "/Müşteri/ısı.txt": "ılık", "/twice.txt": "first",
			"/both.txt": "both then", "/out/stays.txt": "x",
		} {
			w.write(u, p, body)
		}
		then := w.tree()
		at := moment()

		w.write(u, "/a/changed.txt", "now, longer")
		w.write(u, "/a/changed.txt", "now")
		w.remove(u, "/a/deleted.txt")
		w.move(u, "/a/moved.txt", "/a/elsewhere.txt")
		w.write(u, "/a/new.txt", "new")
		w.remove(u, "/b")
		w.write(u, "/Müşteri/ısı.txt", "soğuk")
		w.write(u, "/both.txt", "both now")
		w.remove(u, "/both.txt")
		w.remove(u, "/twice.txt")
		w.write(u, "/twice.txt", "second one")
		w.write(u, "/brief.txt", "came and")
		w.remove(u, "/brief.txt")
		now := w.tree()
		ended := moment()

		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		items := w.items(x.ID)
		got := says(items)
		assert.Equal(t, "restore", got["/a/changed.txt"])
		assert.Equal(t, "from_trash", got["/a/deleted.txt"])
		assert.Equal(t, "skipped move_not_undone", got["/a/elsewhere.txt"])
		assert.Equal(t, "/a/moved.txt", items["/a/elsewhere.txt"].MovedFrom)
		assert.Equal(t, "created", got["/a/new.txt"])
		assert.Equal(t, "from_trash", got["/b/1.txt"])
		assert.Equal(t, "from_trash", got["/b/c/2.txt"])
		assert.Equal(t, "restore", got["/Müşteri/ısı.txt"])
		assert.Equal(t, "from_trash", got["/both.txt"])
		assert.NotContains(t, got, "/a/same.txt")
		assert.NotContains(t, got, "/out/stays.txt")
		assert.NotContains(t, got, "/brief.txt")
		assert.Equal(t, now, w.tree(), "a preview changed something")

		folder := w.must("/a")
		w.start(x)
		w.until(x.ID, model.RewindDone)
		then["/a/elsewhere.txt"] = then["/a/moved.txt"]
		delete(then, "/a/moved.txt")
		assert.Equal(t, then, w.tree(), "results: %v", results(w.items(x.ID)))
		w.catalogued()
		assert.Equal(t, folder.ID, w.must("/a").ID)

		// What was replaced is a version nothing takes for a month.
		vs, err := w.store.ListNodeVersions(context.Background(), w.must("/a/changed.txt").ID)
		require.NoError(t, err)
		require.EqualValues(t, 3, vs[0].Size)
		require.NotNil(t, vs[0].HoldUntil)
		assert.Greater(t, *vs[0].HoldUntil, time.Now().Add(29*24*time.Hour).Unix())

		// And the way back is the same thing once more; what the run took out
		// of the trash is not put there again unasked.
		x = w.preview(&model.Rewind{AtMs: ended.UnixMilli()})
		assert.Equal(t, "uncertain was_in_trash", says(w.items(x.ID))["/a/deleted.txt"])
		require.NotZero(t, w.choose(x.ID, model.RewindItemQuery{Status: model.RewindItemUncertain}, true))
		w.start(x)
		w.until(x.ID, model.RewindDone)
		assert.Equal(t, now, w.tree(), "back again: %v", says(w.items(x.ID)))
	})
}

func TestRewind_OnlyBelowTheFolder(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		w.write(5, "/a/x.txt", "x then")
		w.write(5, "/ab/x.txt", "x then")
		w.write(5, "/b/goes.txt", "goes")
		w.write(5, "/a/leaves.txt", "leaves")
		at := moment()
		w.write(5, "/a/x.txt", "x now")
		w.write(5, "/ab/x.txt", "x now")
		w.write(5, "/A.txt", "new outside")
		w.move(5, "/b/goes.txt", "/a/goes.txt")
		w.move(5, "/a/leaves.txt", "/b/leaves.txt")
		x := w.back(&model.Rewind{AtMs: at.UnixMilli(), Path: "/a"})
		assert.Equal(t, map[string]string{"/a/x.txt": "restore", "/a/goes.txt": "skipped moved_in", "/b/leaves.txt": "skipped move_not_undone"},
			says(w.items(x.ID)))
		assert.Equal(t, map[string]string{"/a/x.txt": "x then", "/ab/x.txt": "x now", "/A.txt": "new outside",
			"/a/goes.txt": "goes", "/b/leaves.txt": "leaves"}, w.tree())
	})
}

// A folder comes back whole when all of it does: with the row it had.
func TestRewind_AFolderKeepsItsIdentity(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		w.write(5, "/p/q/1.txt", "1")
		w.write(5, "/p/q/2.txt", "2")
		id := w.must("/p/q").ID
		at := moment()
		w.remove(5, "/p/q")
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		w.start(x)
		w.until(x.ID, model.RewindDone)
		assert.Equal(t, id, w.must("/p/q").ID)

		at = moment()
		w.remove(5, "/p/q")
		x = w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		require.EqualValues(t, 1, w.choose(x.ID, model.RewindItemQuery{IDs: []int64{w.items(x.ID)["/p/q/2.txt"].ID}}, false))
		w.start(x)
		w.until(x.ID, model.RewindDone)
		assert.Equal(t, map[string]string{"/p/q/1.txt": "1"}, w.tree(), "a file nobody asked for came back")
	})
}

func TestRewind_ManySavesOfOneFile(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		for _, saves := range []int{21, 100, 1000} {
			p := fmt.Sprintf("/f%d.txt", saves)
			w.write(5, p, "wanted ")
			at := moment()
			for i := range saves {
				w.write(5, p, fmt.Sprintf("s%06d", i)) // all of one size
			}
			x := w.back(&model.Rewind{AtMs: at.UnixMilli(), Path: p})
			assert.Equal(t, map[string]string{p: "restore"}, says(w.items(x.ID)))
			assert.Equal(t, "wanted ", w.tree()[p])
		}
	})
}

// Every moment between quick saves of one size is one the file goes back to.
func TestRewind_EveryMomentOfQuickSaves(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		var at []time.Time
		for i := range 12 {
			w.write(5, "/f.txt", fmt.Sprintf("%02d", i))
			at = append(at, moment())
		}
		for i := range 11 {
			x := w.preview(&model.Rewind{AtMs: at[i].UnixMilli()})
			it := w.items(x.ID)["/f.txt"]
			require.NotNil(t, it)
			require.Equal(t, "restore", it.Status, it.Reason)
			v, err := w.store.GetNodeVersion(context.Background(), *it.VersionID)
			require.NoError(t, err)
			body, err := os.ReadFile(filepath.Join(w.root, v.StorageKey))
			require.NoError(t, err)
			assert.Equal(t, fmt.Sprintf("%02d", i), string(body))
		}
	})
}

func TestRewind_NewFiles(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		w.write(5, "/d/old.txt", "old")
		at := moment()
		w.write(5, "/d/new.txt", "new")
		w.write(5, "/d/e/new.txt", "deep")
		w.write(5, "/d/keep.txt", "keep")
		w.write(5, "/kenar/new.txt", "taken")
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli(), Path: "/d", NewFiles: model.RewindToFolder, NewFolder: "/kenar"})
		items := w.items(x.ID)
		n, err := w.store.ChangeRewindItems(context.Background(), x.ID, model.RewindItemQuery{IDs: []int64{items["/d/keep.txt"].ID}}, nil, model.RewindKeep)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
		w.start(x)
		w.until(x.ID, model.RewindDone)
		assert.Equal(t, map[string]string{"/d/old.txt": "old", "/d/keep.txt": "keep", "/kenar/new.txt": "taken",
			"/kenar/new (2).txt": "new", "/kenar/e/new.txt": "deep"}, w.tree())
		w.catalogued()
	})
}

// ─── Accounts ───

// One account breaks 300 files, a hundred others work on: only what was broken
// comes back.
func TestRewind_OneAccountsWork(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		const bad = 1000
		for i := range 300 {
			w.write(int64(1+i%100), fmt.Sprintf("/d%d/f%d.txt", i%7, i), fmt.Sprintf("good %d", i))
		}
		for i := range 100 {
			w.write(int64(1+i), fmt.Sprintf("/own/%d.txt", i), "before")
		}
		at := moment()
		want := w.tree()
		for i := range 100 {
			w.write(int64(1+i), fmt.Sprintf("/own/%d.txt", i), fmt.Sprintf("after %d", i))
			want[fmt.Sprintf("/own/%d.txt", i)] = fmt.Sprintf("after %d", i)
			w.write(int64(1+i), fmt.Sprintf("/own/new%d.txt", i), "theirs")
			want[fmt.Sprintf("/own/new%d.txt", i)] = "theirs"
		}
		for i := range 300 {
			p := fmt.Sprintf("/d%d/f%d.txt", i%7, i)
			switch {
			case i%3 == 0:
				w.remove(bad, p)
			default:
				w.write(bad, p, "garbage")
			}
		}
		w.write(bad, "/d1/ransom.txt", "pay")
		// Two files somebody else worked on as well: before, and after.
		w.write(7, "/own/both.txt", "by 7") // made after the moment
		w.write(bad, "/own/both.txt", "broken")
		w.write(8, "/d1/f1.txt", "repaired by 8")

		x := w.preview(&model.Rewind{AtMs: at.UnixMilli(), AccountIDs: []int64{w.id(bad)}})
		items := w.items(x.ID)
		require.Len(t, items, 302)
		assert.Equal(t, "conflict other_account", says(items)["/d1/f1.txt"])
		assert.False(t, items["/d1/f1.txt"].Selected)
		assert.Equal(t, "conflict other_account", says(items)["/own/both.txt"])
		assert.False(t, items["/own/both.txt"].Selected)
		sum, err := w.svc.Sum(context.Background(), x.ID)
		require.NoError(t, err)
		assert.Equal(t, map[string]int64{"restore": 199, "from_trash": 100, "created": 1, "conflict": 2}, sum.Counts)
		w.start(x)
		w.until(x.ID, model.RewindDone)
		want["/d1/f1.txt"], want["/own/both.txt"] = "repaired by 8", "broken"
		assert.Equal(t, want, w.tree())

		// Chosen by hand, a conflict goes back to before the account's work.
		x = w.preview(&model.Rewind{AtMs: at.UnixMilli(), AccountIDs: []int64{w.id(bad)}, Path: "/own"})
		require.EqualValues(t, 1, w.choose(x.ID, model.RewindItemQuery{Status: model.RewindItemConflict}, true))
		w.start(x)
		w.until(x.ID, model.RewindDone)
		want["/own/both.txt"] = "by 7"
		assert.Equal(t, want, w.tree())
	})
}

func TestRewind_NobodyKnowsWho(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		w.write(5, "/a.txt", "then")
		w.write(5, "/b.txt", "then")
		at := moment()
		w.write(0, "/a.txt", "by a system job")
		w.write(6, "/b.txt", "by 6")
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli(), AccountIDs: []int64{w.id(5)}})
		items := w.items(x.ID)
		assert.Equal(t, map[string]string{"/a.txt": "uncertain unknown_account"}, says(items))
		assert.False(t, items["/a.txt"].Selected)
	})
}

// ─── Changes from outside filex ───

func TestRewind_ChangedOnTheDisk(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		disk := func(p, body string) {
			require.NoError(t, os.WriteFile(filepath.Join(w.root, p), []byte(body), 0o644))
		}
		for _, p := range []string{"/gone.txt", "/changed.txt", "/named.txt", "/kept.txt", "/saved.txt"} {
			w.write(5, p, "then "+p)
		}
		for i := range 20 { // or the scan takes it for a storage that is not there
			w.write(5, fmt.Sprintf("/fill/%d", i), "x")
		}
		w.scan()
		at := moment()
		w.write(5, "/saved.txt", "in filex")
		old := time.Now().Add(-48 * time.Hour)
		require.NoError(t, os.Remove(filepath.Join(w.root, "gone.txt")))
		disk("changed.txt", "changed on the disk")
		require.NoError(t, os.Rename(filepath.Join(w.root, "named.txt"), filepath.Join(w.root, "renamed.txt")))
		disk("copied-in.txt", "an old file")
		require.NoError(t, os.Chtimes(filepath.Join(w.root, "copied-in.txt"), old, old))
		disk("fresh.txt", "a new file")
		now := time.Now()
		time.Sleep(now.Truncate(time.Second).Add(1100 * time.Millisecond).Sub(now))
		w.scan()

		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		items := w.items(x.ID)
		got := says(items)
		assert.Equal(t, "impossible deleted_outside", got["/gone.txt"])
		assert.Equal(t, "impossible changed_outside", got["/changed.txt"])
		assert.Equal(t, "restore", got["/saved.txt"])
		assert.Equal(t, "uncertain found_by_scan", got["/copied-in.txt"])
		assert.Equal(t, "created", got["/fresh.txt"])
		assert.False(t, items["/copied-in.txt"].Selected)
		assert.NotContains(t, got, "/kept.txt")
		// Nobody is written down for any of it.
		x = w.preview(&model.Rewind{AtMs: at.UnixMilli(), AccountIDs: []int64{w.id(5)}})
		assert.Equal(t, "uncertain unknown_account", says(w.items(x.ID))["/fresh.txt"])
	})
}

// ─── Certainty ───

func TestRewind_BeforeTheRecordNothingIsCertain(t *testing.T) {
	testBeforeTheRecord(t, func(*world) int64 { return time.Now().UnixMilli() })
}

// The record began in the millisecond the version of the unrecorded save was
// made, which a fast machine does by itself now and then.
//
// Break: `<` in place of `<=` in planner.target (judge.go) - the file comes
// back as the unrecorded save left it.
func TestRewind_TheRecordBeganInTheMillisecondOfAVersion(t *testing.T) {
	testBeforeTheRecord(t, func(w *world) int64 {
		n, err := w.store.GetNodeByPath(context.Background(), w.st.ID, pathkey.Hash(w.st.ID, "/a.txt"))
		require.NoError(w.t, err)
		vs, err := w.store.ListNodeVersions(context.Background(), n.ID)
		require.NoError(w.t, err)
		require.Len(w.t, vs, 1)
		return vs[0].CreatedAt.UnixMilli()
	})
}

func testBeforeTheRecord(t *testing.T, since func(*world) int64) {
	each(t, func(t *testing.T, w *world) {
		ctx := context.Background()
		w.write(5, "/a.txt", "then")
		at := moment()
		w.write(5, "/a.txt", "in between, unrecorded")
		_, err := w.db.Exec(`DELETE FROM file_changes`)
		require.NoError(t, err)
		require.NoError(t, w.store.UpsertSetting(ctx, recovery.SettingKeySince, strconv.FormatInt(since(w), 10)))
		moment()
		w.write(5, "/a.txt", "recorded")
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		items := w.items(x.ID)
		assert.Equal(t, map[string]string{"/a.txt": "uncertain before_record"}, says(items))
		require.EqualValues(t, 1, w.choose(x.ID, model.RewindItemQuery{}, true))
		w.start(x)
		w.until(x.ID, model.RewindDone)
		assert.Equal(t, "then", w.tree()["/a.txt"])
	})
}

func TestRewind_AGapInTheRecord(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		w.write(5, "/a.txt", "then")
		at := moment()
		require.NoError(t, w.raw.AppendFileChange(context.Background(), &model.FileChange{AtMs: time.Now().UnixMilli(), StorageID: w.st.ID, Kind: model.ChangeGap, Source: model.ChangeByFilex}))
		w.write(5, "/a.txt", "now")
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		assert.Equal(t, map[string]string{"/a.txt": "uncertain record_gap"}, says(w.items(x.ID)))
		// After it, everything is certain again.
		w.write(5, "/b.txt", "b then")
		at = moment()
		w.write(5, "/b.txt", "b now")
		x = w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		assert.Equal(t, map[string]string{"/b.txt": "restore"}, says(w.items(x.ID)))
	})
}

func TestRewind_WhatWasNotKept(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := context.Background()
		for _, p := range []string{"/no-version.txt", "/no-bytes.txt", "/no-trash.txt", "/purged.txt"} {
			w.write(5, p, "then")
		}
		at := moment()
		for _, p := range []string{"/no-version.txt", "/no-bytes.txt"} {
			w.write(5, p, "now, longer")
		}
		vs, err := w.store.ListNodeVersions(ctx, w.must("/no-version.txt").ID)
		require.NoError(t, err)
		require.NoError(t, w.store.DeleteNodeVersion(ctx, vs[0].ID))
		vs, err = w.store.ListNodeVersions(ctx, w.must("/no-bytes.txt").ID)
		require.NoError(t, err)
		require.NoError(t, os.Remove(filepath.Join(w.root, vs[0].StorageKey)))
		id := w.must("/no-trash.txt").ID
		w.remove(5, "/no-trash.txt")
		n, err := w.store.GetNode(ctx, id)
		require.NoError(t, err)
		require.NoError(t, os.Remove(filepath.Join(w.root, n.Path)))
		id = w.must("/purged.txt").ID
		w.remove(5, "/purged.txt")
		require.NoError(t, w.store.HardDeleteNode(w.as(5), id))
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		items := w.items(x.ID)
		assert.Equal(t, map[string]string{"/no-version.txt": "impossible not_kept", "/no-bytes.txt": "impossible bytes_missing",
			"/no-trash.txt": "impossible bytes_missing", "/purged.txt": "impossible purged"}, says(items))
		assert.Zero(t, w.choose(x.ID, model.RewindItemQuery{}, true), "something that cannot come back was selected")
		assert.Equal(t, "rewind_nothing_selected", code(w.svc.Start(w.as(admin), x)))
	})
}

// ─── Between the preview and the run, and during it ───

func TestRewind_LeavesAloneWhatChangedSince(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		for _, p := range []string{"/saved.txt", "/renamed.txt", "/deleted.txt", "/ondisk.txt", "/fine.txt", "/trashed.txt"} {
			w.write(5, p, "then")
		}
		at := moment()
		for _, p := range []string{"/saved.txt", "/renamed.txt", "/deleted.txt", "/ondisk.txt", "/fine.txt"} {
			w.write(5, p, "broken")
		}
		w.remove(5, "/trashed.txt")
		w.write(5, "/new.txt", "new")
		w.write(5, "/new2.txt", "new")
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		w.write(6, "/saved.txt", "worked") // the size it had
		w.move(6, "/renamed.txt", "/other.txt")
		w.remove(6, "/deleted.txt")
		require.NoError(t, os.WriteFile(filepath.Join(w.root, "ondisk.txt"), []byte("on disk"), 0o644))
		w.write(6, "/new.txt", "work in the new file")
		w.write(6, "/trashed.txt", "another with its name")
		w.start(x)
		w.until(x.ID, model.RewindDone)
		assert.Equal(t, map[string]string{"/saved.txt": "worked", "/other.txt": "broken", "/ondisk.txt": "on disk",
			"/fine.txt": "then", "/new.txt": "work in the new file", "/trashed.txt": "another with its name"}, w.tree())
		got := results(w.items(x.ID))
		for _, p := range []string{"/saved.txt", "/renamed.txt", "/deleted.txt", "/ondisk.txt", "/new.txt"} {
			assert.Equal(t, "skipped changed_since", got[p], p)
		}
		assert.Equal(t, "skipped name_taken", got["/trashed.txt"])
		assert.Equal(t, "done", got["/fine.txt"])
	})
}

// Somebody writes on the disk while what the file holds is being kept.
func TestRewind_ChangedWhileItRuns(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		w.write(5, "/a.txt", "then")
		at := moment()
		w.write(5, "/a.txt", "broken")
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		w.drv.before = func(op, p string) {
			if strings.HasPrefix(strings.TrimPrefix(p, "/"), ".versions/") {
				_ = os.WriteFile(filepath.Join(w.root, "a.txt"), []byte("saved meanwhile"), 0o644)
			}
		}
		w.start(x)
		w.until(x.ID, model.RewindDone)
		assert.Equal(t, "saved meanwhile", w.tree()["/a.txt"])
		assert.Equal(t, "skipped changed_since", results(w.items(x.ID))["/a.txt"])
	})
}

// ─── Stops ───

// The server stops at each change of the storage in turn; the next start
// carries on, and what comes out is what one run gives.
func TestRewind_StoppedAtEveryStep(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		for round := 0; ; round++ {
			dir := fmt.Sprintf("/r%d", round)
			for _, f := range []string{"1", "2", "3"} {
				w.write(5, dir+"/c"+f, "then "+f)
				w.write(5, dir+"/sub/t"+f, "trash "+f)
			}
			want := w.below(dir)
			at := moment()
			for _, f := range []string{"1", "2", "3"} {
				w.write(5, dir+"/c"+f, "broken "+f)
				w.write(5, dir+"/n"+f, "new")
			}
			w.remove(5, dir+"/sub")
			w.write(5, dir+"/sub/t1", "in its place")
			x := w.preview(&model.Rewind{AtMs: at.UnixMilli(), Path: dir})

			var n atomic.Int64
			hit := make(chan struct{})
			w.drv.hold = func(ctx context.Context) error {
				if n.Add(1) != int64(round)+1 {
					return nil
				}
				close(hit)
				select {
				case <-ctx.Done():
				case <-time.After(300 * time.Millisecond): // it is one that is finished
				}
				return ctx.Err()
			}
			stopping := false
			w.start(x)
			over := make(chan struct{})
			go func() { w.quiet(x.ID); close(over) }()
			select {
			case <-hit:
				stopping = true
			case <-over:
			}
			w.stop()
			w.drv.hold = nil
			w.boot()
			if !stopping {
				w.until(x.ID, model.RewindDone)
				require.Greater(t, round, 8, "the run had fewer steps than there are")
				return
			}
			x = w.over(x.ID)
			if x.State == model.RewindStopped || x.State == model.RewindFailed {
				require.NoError(t, w.svc.Resume(w.as(admin), x))
			}
			w.until(x.ID, model.RewindDone)
			got := results(w.items(x.ID))
			require.Equal(t, want, w.below(dir), "stopped at step %d: %v", round, got)
			for _, f := range []string{"1", "2", "3"} {
				vs, err := w.store.ListNodeVersions(context.Background(), w.must(dir+"/c"+f).ID)
				require.NoError(t, err)
				require.Len(t, vs, 2, "step %d: the replaced content is one version", round)
				require.Equal(t, "broken "+f, w.body(vs[0].StorageKey))
			}
		}
	})
}

func (w *world) quiet(id int64) {
	for range 6000 {
		x, err := w.store.GetRewind(context.Background(), id)
		if err != nil || x == nil || x.State != model.RewindRunning {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (w *world) below(dir string) map[string]string {
	out := map[string]string{}
	for p, b := range w.tree() {
		if strings.HasPrefix(p, dir+"/") {
			out[p] = b
		}
	}
	return out
}

func (w *world) body(key string) string {
	b, err := os.ReadFile(filepath.Join(w.root, filepath.FromSlash(key)))
	require.NoError(w.t, err)
	return string(b)
}

// What a server that was killed leaves of one file: every state the item, the
// object and the rows can be in.
func TestRewind_AfterAKill(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := context.Background()
		const then, broken = "what it held then, longer", "broken content"
		cases := []struct {
			name string
			do   func(p string, n *model.Node)
			want string
			kept int // versions of the broken content
			says string
		}{
			{"nothing was done", func(string, *model.Node) {}, then, 1, "done"},
			{"it was kept", func(_ string, n *model.Node) {
				_, err := w.vers.Snapshot(ctx, n.ID)
				require.NoError(t, err)
			}, then, 1, "done"},
			{"half was written", func(p string, n *model.Node) {
				_, err := w.vers.Snapshot(ctx, n.ID)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(w.root, p), []byte(then[:7]), 0o644))
			}, then, 1, "done"},
			{"all was written, not the row", func(p string, n *model.Node) {
				_, err := w.vers.Snapshot(ctx, n.ID)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(w.root, p), []byte(then), 0o644))
			}, then, 1, "done"},
			{"all was done, not written down", func(_ string, n *model.Node) {
				vs, err := w.store.ListNodeVersions(ctx, n.ID)
				require.NoError(t, err)
				require.NoError(t, w.vers.Restore(ctx, n.ID, vs[0].ID, true))
			}, then, 1, "done"},
			{"somebody saved it since", func(p string, _ *model.Node) { w.write(6, p, "their work") }, "their work", 1, "skipped changed_since"},
			{"half was written, and somebody saved it since", func(p string, n *model.Node) {
				_, err := w.vers.Snapshot(ctx, n.ID)
				require.NoError(t, err)
				w.write(6, p, "their work")
			}, "their work", 2, "skipped changed_since"},
		}
		for k := range cases {
			w.write(5, fmt.Sprintf("/f%d", k), then)
		}
		at := moment()
		for k := range cases {
			w.write(5, fmt.Sprintf("/f%d", k), broken)
		}
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		w.stop()
		_, err := w.db.Exec(`UPDATE rewind_items SET result='started'`)
		require.NoError(t, err)
		began := time.Now().UnixMilli()
		x.State, x.StartedMs, x.OpID = model.RewindFailed, &began, 0
		moved, err := w.store.MoveRewind(ctx, x, model.RewindReady)
		require.NoError(t, err)
		require.True(t, moved)
		for k, c := range cases {
			p := fmt.Sprintf("/f%d", k)
			c.do(p, w.must(p))
		}
		w.boot()
		require.NoError(t, w.svc.Resume(w.as(admin), x))
		w.until(x.ID, model.RewindDone)
		got := results(w.items(x.ID))
		for k, c := range cases {
			p := fmt.Sprintf("/f%d", k)
			assert.Equal(t, c.says, got[p], c.name)
			assert.Equal(t, c.want, w.tree()[p], c.name)
			vs, err := w.store.ListNodeVersions(ctx, w.must(p).ID)
			require.NoError(t, err)
			kept := 0
			for _, v := range vs {
				if w.body(v.StorageKey) == broken {
					kept++
				}
			}
			assert.Equal(t, c.kept, kept, "%s: versions of what was replaced", c.name)
		}
		w.catalogued()
	})
}

// The scan of the next start keeps off what a run was in the middle of until the
// run has ended: its object has moved and its row has not.
func TestRewind_ScansKeepOffTheHalfDone(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := context.Background()
		w.write(5, "/back/whole/sub/1", "one")
		w.write(5, "/plain", "then")
		at := moment()
		w.remove(5, "/back/whole")
		w.write(5, "/new", "new")
		w.write(5, "/plain", "later")
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		w.stop()
		items := w.items(x.ID)
		key := trash.NewKey("new")
		require.NoError(t, w.store.SetRewindItemGoesTo(ctx, items["/new"].ID, key))
		for _, p := range []string{"/new", "/back/whole/sub/1"} {
			require.NoError(t, w.store.SetRewindItemResult(ctx, items[p].ID, model.RewindItemStarted, ""))
		}
		x.State, x.OpID = model.RewindRunning, 987654
		moved, err := w.store.MoveRewind(ctx, x, model.RewindReady)
		require.NoError(t, err)
		require.True(t, moved)
		w.boot()
		w.svc.Fence(ctx)
		for _, p := range []string{"/new", "/" + key, "/back/whole", "/back/whole/sub/1", items["/back/whole/sub/1"].SeenPath} {
			assert.True(t, rowgate.Fences(w.st.ID).Covers(p), p)
		}
		assert.False(t, rowgate.Fences(w.st.ID).Covers("/plain"), "it was not begun")
		assert.False(t, rowgate.Fences(w.st.ID).Covers("/back"))
		w.svc.RewindEnded(ctx, x.OpID, ops.StatusCancelled, nil)
		assert.True(t, rowgate.Fences(w.st.ID).Empty())
	})
}

// A server that was killed between the storage and the catalogue, in a move:
// the file is at one place and its row at the other.
func TestRewind_AfterAKillInAMove(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := context.Background()
		w.write(5, "/back/whole/1", "one")
		w.write(5, "/back/whole/2", "two")
		w.write(5, "/back/a", "alone")
		w.write(5, "/back/b", "copied")
		w.write(5, "/back/c", "whose")
		at := moment()
		w.remove(5, "/back/whole")
		for _, f := range []string{"a", "b", "c"} {
			w.remove(5, "/back/"+f)
		}
		for _, f := range []string{"trash", "trash2", "aside", "aside2"} {
			w.write(5, "/new/"+f, f)
		}
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli(), NewFolder: "/newer"})
		items := w.items(x.ID)
		_, err := w.store.ChangeRewindItems(ctx, x.ID, model.RewindItemQuery{IDs: []int64{items["/new/aside"].ID, items["/new/aside2"].ID}}, nil, model.RewindToFolder)
		require.NoError(t, err)
		w.stop()
		began := time.Now().UnixMilli()
		_, err = w.db.Exec(`UPDATE rewind_items SET result='started'`)
		require.NoError(t, err)
		x.State, x.StartedMs, x.OpID = model.RewindFailed, &began, 0
		moved, err := w.store.MoveRewind(ctx, x, model.RewindReady)
		require.NoError(t, err)
		require.True(t, moved)

		disk := func(p string) string { return filepath.Join(w.root, filepath.FromSlash(p)) }
		copied := func(from, to string) {
			require.NoError(t, os.MkdirAll(filepath.Dir(disk(to)), 0o755))
			b, err := os.ReadFile(disk(from))
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(disk(to), b, 0o644))
		}
		goes := func(p, to string, whole bool) {
			require.NoError(t, w.store.SetRewindItemGoesTo(ctx, items[p].ID, to))
			if copied(p, to); whole {
				require.NoError(t, os.Remove(disk(p)))
			}
		}
		goes("/new/trash", trash.NewKey("trash"), true)
		half := trash.NewKey("trash2")
		goes("/new/trash2", half, false)
		goes("/new/aside", "/newer/new/aside", true)
		goes("/new/aside2", "/newer/new/aside2", false)
		in := func(p string) string {
			n, err := w.store.GetNode(ctx, items[p].NodeID)
			require.NoError(t, err)
			return n.Path
		}
		copied(in("/back/a"), "/back/a")
		require.NoError(t, os.Remove(disk(in("/back/a"))))
		copied(in("/back/b"), "/back/b")
		require.NoError(t, os.WriteFile(disk("/back/c"), []byte("other"), 0o644)) // as long, and not it
		require.NoError(t, os.Rename(filepath.Dir(disk(in("/back/whole/1"))), disk("/back/whole")))

		w.boot()
		require.NoError(t, w.svc.Resume(w.as(admin), x))
		w.until(x.ID, model.RewindDone)
		assert.Equal(t, map[string]string{"/back/whole/1": "one", "/back/whole/2": "two", "/back/a": "alone", "/back/b": "copied", "/back/c": "other",
			"/newer/new/aside": "aside", "/newer/new/aside2": "aside2"}, w.tree())
		assert.Equal(t, map[string]string{"/back/whole/1": "done", "/back/whole/2": "done", "/back/a": "done", "/back/b": "done", "/back/c": "skipped name_taken",
			"/new/trash": "done", "/new/trash2": "done", "/new/aside": "done", "/new/aside2": "done"}, results(w.items(x.ID)))
		for p, i := range items {
			n, err := w.store.GetNode(ctx, i.NodeID)
			require.NoError(t, err, p)
			_, err = os.Stat(disk(n.Path))
			assert.NoError(t, err, "%s: its row says %s", p, n.Path)
		}
		assert.Equal(t, "/"+half, "/"+strings.TrimPrefix(in("/new/trash2"), "/"), "the key that was written down")
	})
}

func TestRewind_StopAndResume(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		for i := range 40 {
			w.write(5, fmt.Sprintf("/f%d", i), "then")
		}
		want := w.tree()
		at := moment()
		for i := range 40 {
			w.write(5, fmt.Sprintf("/f%d", i), "broken")
		}
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		var n atomic.Int64
		reached, goOn := make(chan struct{}), make(chan struct{})
		w.drv.before = func(string, string) {
			if n.Add(1) == 20 {
				close(reached)
				<-goOn
			}
		}
		w.start(x)
		<-reached
		x, err := w.store.GetRewind(context.Background(), x.ID)
		require.NoError(t, err)
		assert.Equal(t, "rewind_busy", code(w.svc.Start(w.as(admin), w.preview(&model.Rewind{AtMs: at.UnixMilli()}))))
		require.NoError(t, w.svc.Stop(w.as(admin), x))
		close(goOn)
		x = w.until(x.ID, model.RewindStopped)
		assert.NotEqual(t, want, w.tree(), "it did not stop")
		assert.Equal(t, "rewind_started", code(w.svc.Drop(context.Background(), x)))
		require.NoError(t, w.svc.Resume(w.as(admin), x))
		w.until(x.ID, model.RewindDone)
		assert.Equal(t, want, w.tree())
	})
}

func TestRewind_TheStorageGoesAway(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		for i := range 60 {
			w.write(5, fmt.Sprintf("/f%d", i), "then")
		}
		want := w.tree()
		at := moment()
		for i := range 60 {
			w.write(5, fmt.Sprintf("/f%d", i), "broken")
		}
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		var n atomic.Int64
		w.drv.fails = func(string, string) error {
			if n.Add(1) > 30 {
				return errors.New("the network is down")
			}
			return nil
		}
		w.start(x)
		x = w.until(x.ID, model.RewindFailed)
		assert.Equal(t, "rewind_storage_down", x.Error)
		for p, b := range w.tree() {
			assert.Contains(t, []string{"then", "broken"}, b, p)
		}
		w.drv.fails = nil
		require.NoError(t, w.svc.Resume(w.as(admin), x))
		w.until(x.ID, model.RewindDone)
		assert.Equal(t, want, w.tree(), "%v", results(w.items(x.ID)))
	})
}

// Nothing is written over what could not be kept.
func TestRewind_KeepsOrLeaves(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		w.write(5, "/a.txt", "then")
		at := moment()
		w.write(5, "/a.txt", "broken")
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		w.drv.fails = func(_, p string) error {
			if strings.HasPrefix(strings.TrimPrefix(p, "/"), ".versions/") {
				return errors.New("no")
			}
			return nil
		}
		w.start(x)
		w.until(x.ID, model.RewindDone)
		assert.Equal(t, "broken", w.tree()["/a.txt"])
		assert.Equal(t, "failed could_not_keep", results(w.items(x.ID))["/a.txt"])
	})
}

func TestRewind_Room(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		w.write(5, "/a.txt", "then")
		at := moment()
		w.write(5, "/a.txt", strings.Repeat("x", 1000))
		small, enough := uint64(100), uint64(1<<30)
		w.drv.free = &small
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		require.NotNil(t, x.BytesFree)
		assert.EqualValues(t, 100, *x.BytesFree)
		assert.Equal(t, "rewind_no_room", code(w.svc.Start(w.as(admin), x)))
		w.drv.free = &enough
		x, err := w.store.GetRewind(context.Background(), x.ID)
		require.NoError(t, err)
		require.Equal(t, model.RewindReady, x.State)
		w.start(x)
		w.until(x.ID, model.RewindDone)
		assert.Equal(t, "then", w.tree()["/a.txt"])
	})
}

func TestRewind_WhoStartedItMayNoMore(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		w.write(5, "/a.txt", "then")
		at := moment()
		w.write(5, "/a.txt", "broken")
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		w.refuses.Store("rewind_forbidden")
		w.start(x)
		x = w.until(x.ID, model.RewindFailed)
		assert.Equal(t, "rewind_forbidden", x.Error)
		assert.Equal(t, "broken", w.tree()["/a.txt"])
	})
}

func TestRewind_StartNeedsAFreshPreview(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		w.write(5, "/a.txt", "then")
		at := moment()
		w.write(5, "/a.txt", "broken")
		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		old := ago(-25 * time.Hour)
		_, err := w.db.Exec(fmt.Sprintf(`UPDATE rewinds SET ready_ms=%d`, old))
		require.NoError(t, err)
		x, err = w.store.GetRewind(context.Background(), x.ID)
		require.NoError(t, err)
		assert.Equal(t, "rewind_too_old", code(w.svc.Start(w.as(admin), x)))
		require.NoError(t, w.svc.Drop(context.Background(), x))
		x, err = w.store.GetRewind(context.Background(), x.ID)
		require.NoError(t, err)
		assert.Nil(t, x)
	})
}

// ─── Who has a hand on it ───

func TestRewind_LeavesWhatIsInUse(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		ctx := context.Background()
		for _, p := range []string{"/open.docx", "/shared.txt", "/locked.txt", "/later.docx", "/sealed/f.txt", "/free.txt"} {
			w.write(5, p, "then")
		}
		at := moment()
		for _, p := range []string{"/open.docx", "/shared.txt", "/locked.txt", "/later.docx", "/sealed/f.txt", "/free.txt"} {
			w.write(5, p, "broken")
		}
		w.write(5, "/sealed/.filex-e2e.json", "{}")
		open := func(p string) {
			_, err := w.db.Exec(fmt.Sprintf(`INSERT INTO office_sessions (doc_key, node_id, file_etag, expires_unix) VALUES ('k%s', %d, '', %d)`,
				path.Base(p), w.must(p).ID, time.Now().Add(time.Hour).Unix()))
			require.NoError(t, err)
		}
		open("/open.docx")
		_, err := w.db.Exec(fmt.Sprintf(`INSERT INTO coedit_sessions (sid, doc_key, storage_id, path, members) VALUES ('s', 'd', %d, '/shared.txt', 1)`, w.st.ID))
		require.NoError(t, err)
		_, _, err = w.locks.Take(ctx, time.Now(), filelock.Want{Place: filelock.At(w.st.ID, "/locked.txt"),
			Holder: filelock.Holder{UserID: w.id(6), Name: "Ada"}, For: time.Minute})
		require.NoError(t, err)

		x := w.preview(&model.Rewind{AtMs: at.UnixMilli()})
		assert.Equal(t, map[string]string{"/open.docx": "skipped open_in_editor", "/shared.txt": "skipped open_in_editor",
			"/locked.txt": "skipped locked_file", "/later.docx": "restore", "/free.txt": "restore",
			"/sealed/f.txt": "skipped encrypted_since", "/sealed/.filex-e2e.json": "skipped encrypted_since"}, says(w.items(x.ID)))
		open("/later.docx")
		w.start(x)
		w.until(x.ID, model.RewindDone)
		assert.Equal(t, map[string]string{"/later.docx": "skipped open_in_editor", "/free.txt": "done"}, results(w.items(x.ID)))
		assert.Equal(t, "broken", w.tree()["/later.docx"])
	})
}

// A folder encrypted end to end comes out of the trash with its key first.
func TestRewind_AnEncryptedFolderComesBackWithItsKey(t *testing.T) {
	each(t, func(t *testing.T, w *world) {
		w.write(5, "/s/.filex-e2e.json", "{\"v\":1}")
		w.write(5, "/s/a.bin", "FXE2 sealed")
		want := w.tree()
		at := moment()
		w.remove(5, "/s")
		x := w.back(&model.Rewind{AtMs: at.UnixMilli()})
		assert.Equal(t, want, w.tree(), "%v %v", says(w.items(x.ID)), results(w.items(x.ID)))
	})
}
