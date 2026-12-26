package wasmplugin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// The per-file records an older version left (task #425) are settled in the
// background after the start (StateSettler). Where the catalogue has no live
// row, the storage is asked whether a file or a folder stands at the record's
// path - the owner's rule (2026-12-08): "look at the storage, keep it if the
// file is there". A storage that does not answer is not touched and is asked
// again at the next start; once every storage is settled, a start does
// nothing.

var errDown = errors.New("dial tcp 10.0.0.9:445: i/o timeout")

// askedDriver is a real local storage that counts the Stats asked of it, and
// can be told to stop answering.
type askedDriver struct {
	storage.Driver
	mu        sync.Mutex
	asked     int
	down      bool // every Stat fails as a network does
	failAfter int  // > 0: answer this many Stats, then fail
	block     bool // every Stat waits until it is given up on
}

func (d *askedDriver) Stat(ctx context.Context, p string) (storage.Object, error) {
	d.mu.Lock()
	d.asked++
	n, down, after, block := d.asked, d.down, d.failAfter, d.block
	d.mu.Unlock()
	switch {
	case block:
		<-ctx.Done()
		return storage.Object{}, ctx.Err()
	case down, after > 0 && n > after:
		return storage.Object{}, errDown
	}
	return d.Driver.Stat(ctx, p)
}

func (d *askedDriver) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.asked
}

func (d *askedDriver) set(f func(d *askedDriver)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f(d)
}

type settleRig struct {
	ctx   context.Context
	db    *sql.DB
	store db.Store
	roots map[int64]string
	drvs  map[int64]*askedDriver
	// unopenable storages: their driver does not open.
	mu         sync.Mutex
	unopenable map[int64]bool
}

func newSettleRig(t *testing.T) *settleRig {
	t.Helper()
	sqlDB, store := dbtest.NewTestDB(t)
	return &settleRig{ctx: context.Background(), db: sqlDB, store: store,
		roots: map[int64]string{}, drvs: map[int64]*askedDriver{}, unopenable: map[int64]bool{}}
}

func (r *settleRig) storage(t *testing.T, name string) *model.Storage {
	t.Helper()
	root := t.TempDir()
	st, err := r.store.CreateStorage(r.ctx, &model.Storage{Name: name, Driver: "local", MountPath: "/" + name, Enabled: true,
		ConfigJSON: []byte(`{"root":"` + strings.ReplaceAll(root, `\`, `\\`) + `"}`)})
	require.NoError(t, err)
	drv := &local.Driver{}
	require.NoError(t, drv.Init(r.ctx, map[string]any{"root": root}))
	r.roots[st.ID] = root
	r.drvs[st.ID] = &askedDriver{Driver: drv}
	return st
}

func (r *settleRig) resolve(id int64) (storage.Driver, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.unopenable[id] {
		return nil, errDown
	}
	d, ok := r.drvs[id]
	if !ok {
		return nil, errors.New("no such storage")
	}
	return d, nil
}

func (r *settleRig) opens(id int64, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.unopenable[id] = !ok
}

// onDisk puts a file (or, ending in "/", a folder) on a storage's disk, and
// nothing in the catalogue.
func (r *settleRig) onDisk(t *testing.T, st *model.Storage, rel string) {
	t.Helper()
	full := filepath.Join(r.roots[st.ID], filepath.FromSlash(strings.TrimSuffix(rel, "/")))
	if strings.HasSuffix(rel, "/") {
		require.NoError(t, os.MkdirAll(full, 0o755))
		return
	}
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(t, os.WriteFile(full, []byte("x"), 0o644))
}

// set writes an app's record on rel the way state_set does, dated well
// before any pass: an older version's record.
func (r *settleRig) set(t *testing.T, storageID int64, rel string) {
	t.Helper()
	require.NoError(t, r.store.SetAppPluginState(r.ctx, 7, storageID, pathkey.Hash(storageID, "/"+rel), rel, "status", "waiting"))
	_, err := r.db.Exec(`UPDATE app_plugin_state SET updated_at='2026-01-01 00:00:00'`)
	require.NoError(t, err)
}

func (r *settleRig) has(t *testing.T, storageID int64, rel string) bool {
	t.Helper()
	_, ok, err := r.store.GetAppPluginState(r.ctx, 7, storageID, pathkey.Hash(storageID, "/"+rel), "status")
	require.NoError(t, err)
	return ok
}

func (r *settleRig) setting(t *testing.T, key string) string {
	t.Helper()
	v, err := r.store.GetSetting(r.ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	require.NoError(t, err)
	return v
}

func storageKey(id int64) string { return fmt.Sprintf("%s%d", model.SettingAppStateSettledStorage, id) }

func lineFor(rep StateSettleReport, id int64) (StorageSettled, bool) {
	for _, l := range rep.Storages {
		if l.StorageID == id {
			return l, true
		}
	}
	return StorageSettled{}, false
}

func TestStateSettler_KeepsWhatTheStorageHasAndRemovesWhatItDoesNot(t *testing.T) {
	r := newSettleRig(t)
	a := r.storage(t, "main")
	r.onDisk(t, a, "docs/ondisk.txt")
	r.onDisk(t, a, "docs/folder/")
	r.set(t, a.ID, "docs/ondisk.txt") // on the disk, never catalogued: a real record
	r.set(t, a.ID, "docs/folder")     // a folder counts as much as a file
	r.set(t, a.ID, "docs/gone.txt")   // nothing there: an item that left
	_, err := r.store.CreateNode(r.ctx, &model.Node{StorageID: a.ID, Name: "here.txt", Path: "/docs/here.txt",
		PathHash: pathkey.Hash(a.ID, "/docs/here.txt"), StorageKey: "/docs/here.txt", Type: model.NodeTypeFile})
	require.NoError(t, err)
	r.set(t, a.ID, "docs/here.txt")                       // catalogued: never asked about
	r.set(t, a.ID, ".filex-trash/1700000000-aa11__t.txt") // in the trash: its restore or purge settles it
	r.set(t, a.ID, "")                                    // the storage root
	r.set(t, 999, "x/y.txt")                              // a storage that no longer exists

	s := &StateSettler{Store: r.store, Resolve: r.resolve}
	rep, err := s.Run(r.ctx)
	require.NoError(t, err)
	require.True(t, rep.Done)
	line, ok := lineFor(rep, a.ID)
	require.True(t, ok)
	require.Equal(t, StorageSettled{StorageID: a.ID, Name: "main", Kept: 2, Dropped: 1}, line)
	gone, ok := lineFor(rep, 999)
	require.True(t, ok)
	require.Equal(t, StorageSettled{StorageID: 999, Dropped: 1}, gone, "no file stands on a storage that is gone")

	require.True(t, r.has(t, a.ID, "docs/ondisk.txt"), "the file is on the disk: its record stays")
	require.True(t, r.has(t, a.ID, "docs/folder"))
	require.False(t, r.has(t, a.ID, "docs/gone.txt"), "nothing there: the record goes, and no new file will inherit it")
	require.True(t, r.has(t, a.ID, "docs/here.txt"))
	require.True(t, r.has(t, a.ID, ".filex-trash/1700000000-aa11__t.txt"))
	require.True(t, r.has(t, a.ID, ""))
	require.False(t, r.has(t, 999, "x/y.txt"))
	require.Equal(t, 3, r.drvs[a.ID].count(), "asked about the three uncatalogued paths, nothing else")
	require.NotEmpty(t, r.setting(t, model.SettingAppStateSettled))
	require.True(t, strings.HasPrefix(r.setting(t, storageKey(a.ID)), "done "))

	// The second start does nothing.
	rep, err = s.Run(r.ctx)
	require.NoError(t, err)
	require.True(t, rep.AlreadyDone)
	require.Empty(t, rep.Storages)
	require.Equal(t, 3, r.drvs[a.ID].count(), "not one more Stat")
	require.True(t, r.has(t, a.ID, "docs/ondisk.txt"))
}

// otherName answers for every path as err.
type otherName struct {
	storage.Driver
	err error
}

func (d otherName) Stat(context.Context, string) (storage.Object, error) {
	return storage.Object{}, d.err
}

// A name the storage does not hold the file under says nothing about the file:
// its record stays, and the storage is settled.
func TestStateSettler_AnotherNameIsNotGone(t *testing.T) {
	for _, answer := range []error{storage.ErrHeldOtherwise, storage.WindowsName("a.txt.")} {
		r := newSettleRig(t)
		a := r.storage(t, "main")
		r.set(t, a.ID, "docs/a.txt.")
		r.drvs[a.ID].Driver = otherName{r.drvs[a.ID].Driver, answer}
		rep, err := (&StateSettler{Store: r.store, Resolve: r.resolve}).Run(r.ctx)
		require.NoError(t, err)
		require.True(t, rep.Done)
		require.True(t, r.has(t, a.ID, "docs/a.txt."))
	}
}

func TestStateSettler_LeavesAStorageThatDoesNotAnswerForTheNextStart(t *testing.T) {
	r := newSettleRig(t)
	a, b := r.storage(t, "main"), r.storage(t, "nas")
	r.set(t, a.ID, "a/gone.txt")
	r.onDisk(t, b, "b/there.txt")
	r.set(t, b.ID, "b/there.txt")
	r.set(t, b.ID, "b/gone.txt")
	r.opens(b.ID, false)

	s := &StateSettler{Store: r.store, Resolve: r.resolve}
	rep, err := s.Run(r.ctx)
	require.NoError(t, err)
	require.False(t, rep.Done, "one storage did not answer")
	la, _ := lineFor(rep, a.ID)
	require.Equal(t, StorageSettled{StorageID: a.ID, Name: "main", Dropped: 1}, la, "the other storage is settled all the same")
	lb, _ := lineFor(rep, b.ID)
	require.Equal(t, StorageSettled{StorageID: b.ID, Name: "nas", Deferred: 2, DeferReason: "unreachable"}, lb)
	require.True(t, r.has(t, b.ID, "b/gone.txt"), "a storage that did not answer is not touched")
	require.True(t, r.has(t, b.ID, "b/there.txt"))
	require.Empty(t, r.setting(t, storageKey(b.ID)), "and not marked")
	require.Empty(t, r.setting(t, model.SettingAppStateSettled))
	require.True(t, strings.HasPrefix(r.setting(t, storageKey(a.ID)), "done "))

	// It opens, then answers one Stat and stops answering: the page it
	// answered is applied, the rest waits.
	r.opens(b.ID, true)
	r.drvs[b.ID].set(func(d *askedDriver) { d.failAfter = 1 })
	s.Batch = 1
	rep, err = s.Run(r.ctx)
	require.NoError(t, err)
	require.False(t, rep.Done)
	_, asked := lineFor(rep, a.ID)
	require.False(t, asked, "a settled storage is not looked at again")
	lb, _ = lineFor(rep, b.ID)
	require.Equal(t, "unreachable", lb.DeferReason)
	require.Equal(t, 1, lb.Kept+lb.Dropped, "the first page")
	require.Equal(t, 1, lb.Deferred, "the second")
	require.True(t, strings.HasPrefix(r.setting(t, storageKey(b.ID)), "after "), "where to go on from")

	// It answers again: the next start goes on from where it stopped, and
	// completes.
	r.drvs[b.ID].set(func(d *askedDriver) { d.failAfter, d.asked = 0, 0 })
	rep, err = s.Run(r.ctx)
	require.NoError(t, err)
	require.True(t, rep.Done)
	require.Equal(t, 1, r.drvs[b.ID].count(), "only the place it had not answered about")
	require.True(t, r.has(t, b.ID, "b/there.txt"))
	require.False(t, r.has(t, b.ID, "b/gone.txt"))
	require.True(t, strings.HasPrefix(r.setting(t, storageKey(b.ID)), "done "))
	require.NotEmpty(t, r.setting(t, model.SettingAppStateSettled))

	rep, err = s.Run(r.ctx)
	require.NoError(t, err)
	require.True(t, rep.AlreadyDone)
	require.Equal(t, 1, r.drvs[b.ID].count())
}

// The start is not held up: one storage's Stats share a time budget, one Stat
// has its own limit, and a driver that does not open in time is given up on.
// What did not answer in time is left as it was, for the next start.
func TestStateSettler_ASlowStorageRunsOutOfTimeAndIsLeftAsItWas(t *testing.T) {
	r := newSettleRig(t)
	slow, hung := r.storage(t, "slow"), r.storage(t, "hung")
	r.set(t, slow.ID, "s/gone.txt")
	r.set(t, hung.ID, "h/gone.txt")
	r.drvs[slow.ID].set(func(d *askedDriver) { d.block = true })
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	s := &StateSettler{Store: r.store, Budget: 100 * time.Millisecond, StatTimeout: time.Second,
		Resolve: func(id int64) (storage.Driver, error) {
			if id == hung.ID {
				<-release // connecting to a server that never answers
			}
			return r.resolve(id)
		}}

	began := time.Now()
	rep, err := s.Run(r.ctx)
	require.NoError(t, err)
	require.False(t, rep.Done)
	ls, _ := lineFor(rep, slow.ID)
	require.Equal(t, "time budget", ls.DeferReason)
	require.True(t, r.has(t, slow.ID, "s/gone.txt"))
	require.Empty(t, r.setting(t, storageKey(slow.ID)))
	lh, _ := lineFor(rep, hung.ID)
	require.Equal(t, "unreachable", lh.DeferReason, "its driver did not open in time")
	require.True(t, r.has(t, hung.ID, "h/gone.txt"))
	require.Less(t, time.Since(began), 6*time.Second, "bounded by the budget and the open timeout")
}

// Start runs in the background and stops with the server: Wait returns once
// ctx is done.
func TestStateSettler_StopsWithTheServer(t *testing.T) {
	r := newSettleRig(t)
	st := r.storage(t, "slow")
	r.set(t, st.ID, "s/gone.txt")
	r.drvs[st.ID].set(func(d *askedDriver) { d.block = true })
	s := &StateSettler{Store: r.store, Resolve: r.resolve, Budget: time.Hour, StatTimeout: time.Hour}
	ctx, cancel := context.WithCancel(r.ctx)
	s.Start(ctx)
	require.False(t, s.Wait(50*time.Millisecond), "still asking")
	cancel()
	require.True(t, s.Wait(5*time.Second), "stopped with the server")
	require.True(t, r.has(t, st.ID, "s/gone.txt"))
	require.Empty(t, r.setting(t, model.SettingAppStateSettled))
}
