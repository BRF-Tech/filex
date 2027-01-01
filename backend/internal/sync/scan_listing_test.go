package sync

// A folder a scan is part-way through is listed from the storage, not from the
// rows the scan has reached (scan_listing.go). These pin which folders are in
// that set, and when they leave it.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// lookDriver is a real disk that lets the test look at the scan just before it
// lists a directory; an error from beforeList is that directory's listing.
type lookDriver struct {
	*local.Driver
	beforeList func(dir string) error
}

func (d *lookDriver) List(ctx context.Context, p string) ([]storage.Object, error) {
	if d.beforeList != nil {
		if err := d.beforeList("/" + strings.Trim(p, "/")); err != nil {
			return nil, err
		}
	}
	return d.Driver.List(ctx, p)
}

// lookStore lets the test look at the catalogue after each transaction and
// before each new row, and refuse the transactions.
type lookStore struct {
	db.Store
	afterTx      func()
	beforeCreate func(path string)
	refuseTx     bool
}

func (s *lookStore) CreateNode(ctx context.Context, n *model.Node) (*model.Node, error) {
	if s.beforeCreate != nil {
		s.beforeCreate(n.Path)
	}
	return s.Store.CreateNode(ctx, n)
}

func (s *lookStore) WithTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if s.refuseTx {
		return errors.New("the transaction was refused")
	}
	err := s.Store.WithTx(ctx, fn)
	if s.afterTx != nil {
		s.afterTx()
	}
	return err
}

// scanLab is an ordinary (not lazy) storage on a disk, scanned by hand.
type scanLab struct {
	s     *storageSyncer
	drv   *lookDriver
	store *lookStore
	root  string
}

func newScanLab(t *testing.T) *scanLab {
	t.Helper()
	ctx := context.Background()
	_, raw := dbtest.NewTestDB(t)
	store := &lookStore{Store: raw}
	root := t.TempDir()
	cfg := map[string]any{"root": root}
	cfgJSON, err := json.Marshal(cfg)
	require.NoError(t, err)
	st, err := raw.CreateStorage(ctx, &model.Storage{
		Name: "tarama", Driver: "local", MountPath: "/tarama", ConfigJSON: cfgJSON,
		SyncMode: model.SyncModeOnDemand, Enabled: true,
	})
	require.NoError(t, err)
	drv := &lookDriver{Driver: &local.Driver{}}
	require.NoError(t, drv.Init(ctx, cfg))
	s := &storageSyncer{store: store, storage: st, driver: drv, rule: ruleFor(st, cfg), ctx: ctx, fallback: time.Minute}
	return &scanLab{s: s, drv: drv, store: store, root: root}
}

func (l *scanLab) write(t *testing.T, rel string) {
	t.Helper()
	abs := filepath.Join(l.root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
	require.NoError(t, os.WriteFile(abs, []byte("x"), 0o644))
}

func (l *scanLab) scan(t *testing.T) {
	t.Helper()
	require.NoError(t, l.s.RunOnce(context.Background()))
}

func (l *scanLab) row(p string) *model.Node {
	n, _ := l.store.GetNodeByPath(context.Background(), l.s.storage.ID, pathkey.Hash(l.s.storage.ID, p))
	return n
}

func behindDirs(s *storageSyncer) []string {
	s.behind.mu.Lock()
	defer s.behind.mu.Unlock()
	dirs := []string{}
	for d := range s.behind.dirs {
		dirs = append(dirs, d)
	}
	return dirs
}

// A folder copied in from outside has a row as soon as its parent is listed,
// and nothing in it until the walk gets there. In between it is behind.
//
// Break: take noteBehind out of catalogueEntry - the folder has a row and is
// not behind, so the explorer opens it empty.
func TestScanListing_ANewFolderIsBehindUntilItIsListed(t *testing.T) {
	l := newScanLab(t)
	l.write(t, "eski/a.txt")
	l.scan(t)
	l.write(t, "yeni/b.txt")
	l.write(t, "yeni/alt/c.txt")

	looked := 0
	l.drv.beforeList = func(dir string) error {
		switch dir {
		case "/yeni":
			looked++
			assert.NotNil(t, l.row("/yeni"), "fixture: its row is there before its listing")
			assert.True(t, l.s.behind.has("/yeni"))
			assert.False(t, l.s.behind.has("/eski"), "a folder the catalogue already holds is not")
		case "/yeni/alt":
			looked++
			assert.False(t, l.s.behind.has("/yeni"), "all of its rows are in")
			assert.True(t, l.s.behind.has("/yeni/alt"))
		}
		return nil
	}
	l.scan(t)
	assert.Equal(t, 2, looked, "fixture: the scan listed both folders")
	assert.Empty(t, behindDirs(l.s))
}

// A folder bigger than one transaction is in the catalogue a part at a time:
// it is behind for as long as only some of its rows are there.
//
// Break: take noteBehind out of applyListing - three of the seven files are
// there and the catalogue vouches for them as the whole folder.
func TestScanListing_ABigFolderIsBehindWhileItIsPartWayIn(t *testing.T) {
	for name, c := range map[string]struct {
		entries int
		limit   time.Duration
		parts   []int
	}{
		"by its size":  {3, time.Hour, []int{3, 6}},
		"by the clock": {500, 0, []int{1, 2, 3, 4, 5, 6}},
	} {
		t.Run(name, func(t *testing.T) {
			setCatalogueTx(t, c.entries, c.limit, 0)
			bigFolderPartWayIn(t, c.parts)
		})
	}
}

func bigFolderPartWayIn(t *testing.T, parts []int) {
	l := newScanLab(t)
	require.NoError(t, os.MkdirAll(filepath.Join(l.root, "buyuk"), 0o755))
	l.scan(t)
	dir := l.row("/buyuk")
	require.NotNil(t, dir)
	for i := range 7 {
		l.write(t, fmt.Sprintf("buyuk/dosya-%d.txt", i))
	}

	var partWay []int
	l.store.afterTx = func() {
		kids, err := l.store.ListNodesByParent(context.Background(), l.s.storage.ID, &dir.ID)
		require.NoError(t, err)
		if n := len(kids); n > 0 && n < 7 {
			partWay = append(partWay, n)
			assert.True(t, l.s.behind.has("/buyuk"), "%d of 7 files are in", n)
		}
	}
	l.scan(t)
	assert.Equal(t, parts, partWay, "fixture: seen part-way in")
	assert.Empty(t, behindDirs(l.s))

	// Listed again with nothing new in it, it is never behind.
	l.store.afterTx = func() { assert.Empty(t, behindDirs(l.s)) }
	l.scan(t)
}

// A new folder whose listing failed has a row and no contents until a later
// pass lists it: it stays behind until then.
//
// Break: empty the set at the end of a walk (settle(p, nil)).
func TestScanListing_AFolderThatCouldNotBeListedStaysBehind(t *testing.T) {
	l := newScanLab(t)
	l.write(t, "eski/a.txt")
	l.scan(t)
	l.write(t, "yeni/b.txt")

	l.drv.beforeList = func(dir string) error {
		if dir == "/yeni" {
			return errors.New("the storage did not answer")
		}
		return nil
	}
	l.scan(t)
	assert.Equal(t, []string{"/yeni"}, behindDirs(l.s))

	l.drv.beforeList = nil
	l.scan(t)
	assert.NotNil(t, l.row("/yeni/b.txt"))
	assert.Empty(t, behindDirs(l.s))
}

// A link back up the tree gets a row and is never entered, so no listing takes
// it off: the end of the walk does, a full scan's and one folder's rescan's.
//
// Break: take settle out of walk.
func TestScanListing_ALinkTheWalkDoesNotEnterIsNotLeftBehind(t *testing.T) {
	l := newScanLab(t)
	l.write(t, "eski/a.txt")
	l.scan(t)
	l.write(t, "yeni/b.txt")
	if err := os.Symlink(l.root, filepath.Join(l.root, "yeni", "dongu")); err != nil {
		t.Skipf("this host cannot create symlinks: %v", err)
	}
	marked := false
	l.store.afterTx = func() {
		for _, d := range behindDirs(l.s) {
			marked = marked || strings.HasSuffix(d, "/dongu")
		}
	}
	l.scan(t)
	assert.True(t, marked, "fixture: the link was put in the set")
	assert.Empty(t, behindDirs(l.s))

	marked = false
	require.NoError(t, os.Symlink(l.root, filepath.Join(l.root, "yeni", "dongu2")))
	l.store.afterTx = func() { marked = marked || l.s.behind.has("/yeni/dongu2") }
	_, err := l.s.rescanFolder(context.Background(), "/yeni")
	require.NoError(t, err)
	assert.True(t, marked, "fixture: the rescan put the link in the set")
	assert.Empty(t, behindDirs(l.s))
}

// When a folder's transaction fails its rows are written one at a time, each
// seen as soon as it is there: the folder is behind from the first of them.
//
// Break: take noteBehind(p) out of the start of applyListing's apply.
func TestScanListing_AFolderWrittenRowByRowIsBehindFromTheFirst(t *testing.T) {
	l := newScanLab(t)
	l.write(t, "eski/a.txt")
	l.scan(t)
	l.write(t, "eski/b.txt")
	l.write(t, "eski/c.txt")

	l.store.refuseTx = true
	created := 0
	l.store.beforeCreate = func(p string) {
		if strings.HasPrefix(strings.Trim(p, "/"), "eski/") {
			created++
			assert.True(t, l.s.behind.has("/eski"), "%s is about to be written", p)
		}
	}
	l.scan(t)
	assert.Equal(t, 2, created, "fixture: both rows were written outside a transaction")
	assert.Empty(t, behindDirs(l.s))
}

// Before the first full scan is over nothing is vouched for, and a lazy storage
// answers folder by folder itself: neither fills the set.
//
// Break: drop the condition in noteBehind.
func TestScanListing_AFirstScanAndALazyStorageKeepNoSet(t *testing.T) {
	first := newScanLab(t)
	first.write(t, "a/b/c.txt")
	first.drv.beforeList = func(string) error {
		assert.Empty(t, behindDirs(first.s))
		return nil
	}
	first.scan(t)

	var store *lookStore
	lazy := newLazyLabOn(t, nil, func(s db.Store, _ *sql.DB) db.Store {
		store = &lookStore{Store: s}
		return store
	})
	lazy.write(t, "eski/a.txt", "x")
	require.NoError(t, lazy.lc.s.RunOnce(lazy.ctx))
	lazy.write(t, "yeni/b.txt", "x")
	txs := 0
	store.afterTx = func() {
		txs++
		assert.Empty(t, behindDirs(lazy.lc.s))
	}
	require.NoError(t, lazy.lc.s.RunOnce(lazy.ctx))
	assert.Positive(t, txs)
	assert.NotNil(t, lazy.row("/yeni/b.txt"))
}
