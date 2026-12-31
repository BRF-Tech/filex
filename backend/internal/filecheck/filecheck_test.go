package filecheck_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/filecheck"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

type told struct {
	notify.Service
	events []notify.Event
}

func (n *told) Send(_ context.Context, e notify.Event) (int64, error) {
	n.events = append(n.events, e)
	return int64(len(n.events)), nil
}

// counting is the local driver, saying how often a file was read.
type counting struct {
	storage.Driver
	reads int
}

func (c *counting) Read(ctx context.Context, p string) (io.ReadCloser, error) {
	c.reads++
	return c.Driver.Read(ctx, p)
}

type fixture struct {
	t     *testing.T
	ctx   context.Context
	store db.Store
	root  string
	st    *model.Storage
	drv   *counting
	bell  *told
	svc   *filecheck.Service
	now   time.Time
	slept time.Duration
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, ctx: context.Background(), root: t.TempDir(), bell: &told{},
		now: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)}
	_, f.store = dbtest.NewTestDB(t)
	d := &local.Driver{}
	require.NoError(t, d.Init(f.ctx, map[string]any{"root": f.root}))
	f.drv = &counting{Driver: d}
	var err error
	f.st, err = f.store.CreateStorage(f.ctx, &model.Storage{Name: "disk", Driver: "local", MountPath: "/disk",
		ConfigJSON: []byte(`{}`), Enabled: true})
	require.NoError(t, err)
	f.svc = filecheck.New(f.store, func(int64) (storage.Driver, error) { return f.drv, nil }, f.bell)
	f.svc.Now = func() time.Time { return f.now }
	f.svc.Sleep = func(ctx context.Context, d time.Duration) error {
		f.slept += d
		f.now = f.now.Add(d)
		return ctx.Err()
	}
	return f
}

func (f *fixture) on() {
	require.NoError(f.t, f.store.UpsertSetting(f.ctx, "file_check.enabled", "true"))
}

func sum(b string) string {
	h := sha256.Sum256([]byte(b))
	return hex.EncodeToString(h[:])
}

// put writes a file and its row; with digest, the row carries its SHA-256.
func (f *fixture) put(name, body string, digest bool) *model.Node {
	f.t.Helper()
	require.NoError(f.t, os.WriteFile(filepath.Join(f.root, name), []byte(body), 0o644))
	p := "/" + name
	n, err := f.store.CreateNode(f.ctx, &model.Node{StorageID: f.st.ID, Name: name, Path: p,
		PathHash: pathkey.Hash(f.st.ID, p), StorageKey: p, Type: model.NodeTypeFile, Size: int64(len(body))})
	require.NoError(f.t, err)
	f.catalogue(n.ID, body, digest)
	return n
}

func (f *fixture) catalogue(id int64, body string, digest bool) {
	f.t.Helper()
	n, err := f.store.GetNode(f.ctx, id)
	require.NoError(f.t, err)
	o, err := f.drv.Stat(f.ctx, n.Path)
	require.NoError(f.t, err)
	ctx := f.ctx
	if digest {
		ctx = db.WithNodeDigest(ctx, sum(body))
	}
	require.NoError(f.t, f.store.UpdateNodeMeta(ctx, id, o.Size, "", o.Etag, o.Mtime))
}

// rot changes a file's bytes the way a disk does: the size and the time stay.
func (f *fixture) rot(name, body string) {
	f.t.Helper()
	p := filepath.Join(f.root, name)
	was, err := os.Stat(p)
	require.NoError(f.t, err)
	require.Equal(f.t, was.Size(), int64(len(body)), "rot keeps the size")
	require.NoError(f.t, os.WriteFile(p, []byte(body), 0o644))
	require.NoError(f.t, os.Chtimes(p, was.ModTime(), was.ModTime()))
}

func (f *fixture) damaged() []db.FileDamage {
	f.t.Helper()
	list, total, err := f.store.ListFileDamage(f.ctx, 100)
	require.NoError(f.t, err)
	require.Len(f.t, list, total)
	return list
}

func (f *fixture) nextPass() {
	f.now = f.now.Add(31 * 24 * time.Hour)
	require.NoError(f.t, f.svc.Tick(f.ctx))
}

func TestFileCheck_OffByDefaultReadsNothing(t *testing.T) {
	f := newFixture(t)
	f.put("a.txt", "good", true)
	f.rot("a.txt", "baad")
	require.NoError(t, f.svc.Tick(f.ctx))
	assert.Zero(t, f.drv.reads)
	assert.Empty(t, f.damaged())
	assert.True(t, filecheck.LoadState(f.ctx, f.store).StartedAt.IsZero())
}

func TestFileCheck_FindsADamagedFileAndTellsOnce(t *testing.T) {
	f := newFixture(t)
	f.on()
	f.put("whole.txt", "whole", true)
	bad := f.put("bad.txt", "good", true)
	f.rot("bad.txt", "baad")

	require.NoError(t, f.svc.Tick(f.ctx))
	got := f.damaged()
	require.Len(t, got, 1)
	assert.Equal(t, bad.ID, got[0].NodeID)
	assert.Equal(t, "/bad.txt", got[0].Path)
	assert.Equal(t, sum("good"), got[0].Expected)
	assert.Equal(t, sum("baad"), got[0].Found)
	assert.Equal(t, 3, f.drv.reads, "the damaged file is read twice before it is called damaged")
	require.Len(t, f.bell.events, 1)
	assert.Equal(t, notify.EventFileDamaged, f.bell.events[0].Event)
	assert.EqualValues(t, 1, f.bell.events[0].Meta["count"])
	require.NotNil(t, f.bell.events[0].Node, "one file: the notice opens it")
	assert.Equal(t, "/bad.txt", f.bell.events[0].Node.Path)
	st := filecheck.LoadState(f.ctx, f.store)
	assert.False(t, st.Running())
	assert.EqualValues(t, 2, st.Files)

	n, err := f.store.GetNode(f.ctx, bad.ID)
	require.NoError(t, err)
	assert.Equal(t, sum("good"), n.SHA256, "the record is not rewritten to fit the damage")

	// Not due yet: nothing is read. Due: found again, not told again.
	require.NoError(t, f.svc.Tick(f.ctx))
	assert.Equal(t, 3, f.drv.reads)
	f.nextPass()
	assert.Len(t, f.damaged(), 1)
	assert.Len(t, f.bell.events, 1)

	// Reads right again: off the list.
	f.rot("bad.txt", "good")
	f.nextPass()
	assert.Empty(t, f.damaged())
}

func TestFileCheck_AReplacedFileLeavesTheListAtOnce(t *testing.T) {
	f := newFixture(t)
	f.on()
	n := f.put("bad.txt", "good", true)
	f.rot("bad.txt", "baad")
	require.NoError(t, f.svc.Tick(f.ctx))
	require.Len(t, f.damaged(), 1)

	require.NoError(t, os.WriteFile(filepath.Join(f.root, "bad.txt"), []byte("a new one"), 0o644))
	f.catalogue(n.ID, "a new one", true)
	assert.Empty(t, f.damaged())
}

// Somebody editing the file on the disk is a change, not damage.
func TestFileCheck_AFileChangedOnTheStorageIsNotDamaged(t *testing.T) {
	f := newFixture(t)
	f.on()
	f.put("edited.txt", "before", true)
	p := filepath.Join(f.root, "edited.txt")
	require.NoError(t, os.WriteFile(p, []byte("after!"), 0o644))
	later := time.Now().Add(time.Hour)
	require.NoError(t, os.Chtimes(p, later, later))

	require.NoError(t, f.svc.Tick(f.ctx))
	assert.Empty(t, f.damaged())
	assert.Zero(t, f.drv.reads)
	assert.EqualValues(t, 1, filecheck.LoadState(f.ctx, f.store).Skipped)
}

func TestFileCheck_AFileWithoutADigestGetsOneAndIsComparedNextTime(t *testing.T) {
	f := newFixture(t)
	f.on()
	n := f.put("old.txt", "good", false)
	require.NoError(t, f.svc.Tick(f.ctx))
	got, err := f.store.GetNode(f.ctx, n.ID)
	require.NoError(t, err)
	assert.Equal(t, sum("good"), got.SHA256)
	assert.EqualValues(t, 1, filecheck.LoadState(f.ctx, f.store).Recorded)

	f.rot("old.txt", "baad")
	f.nextPass()
	assert.Len(t, f.damaged(), 1)
}

func TestFileCheck_KeepsToTheRate(t *testing.T) {
	f := newFixture(t)
	f.on()
	require.NoError(t, f.store.UpsertSetting(f.ctx, "file_check.mb_per_second", "1"))
	f.put("big.bin", string(make([]byte, 3<<20)), true)
	require.NoError(t, f.svc.Tick(f.ctx))
	assert.GreaterOrEqual(t, f.slept, 2900*time.Millisecond, "3 MB at 1 MB per second")
	assert.LessOrEqual(t, f.slept, 3100*time.Millisecond)
}

func TestFileCheck_SwitchedOffPartWayGoesOnFromThere(t *testing.T) {
	f := newFixture(t)
	f.on()
	require.NoError(t, f.store.UpsertSetting(f.ctx, "file_check.mb_per_second", "1"))
	first := f.put("1.bin", string(make([]byte, 6<<20)), true)
	f.put("2.bin", string(make([]byte, 6<<20)), true)
	sleep := f.svc.Sleep
	f.svc.Sleep = func(ctx context.Context, d time.Duration) error {
		if f.drv.reads == 2 {
			require.NoError(t, f.store.UpsertSetting(ctx, "file_check.enabled", "false"))
		}
		return sleep(ctx, d)
	}
	require.NoError(t, f.svc.Tick(f.ctx))
	st := filecheck.LoadState(f.ctx, f.store)
	assert.True(t, st.Running())
	assert.Equal(t, first.ID, st.Cursor, "the file cut off is not counted as checked")

	f.svc.Sleep = sleep
	f.on()
	require.NoError(t, f.svc.Tick(f.ctx))
	st = filecheck.LoadState(f.ctx, f.store)
	assert.False(t, st.Running())
	assert.EqualValues(t, 2, st.Files)
	assert.Equal(t, 3, f.drv.reads, "the first file is not read again")
}

func TestFileCheck_AStorageThatDoesNotAnswerIsLeftAlone(t *testing.T) {
	f := newFixture(t)
	f.on()
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		f.put(name, "x", true)
	}
	asked := 0
	f.svc.Resolve = func(int64) (storage.Driver, error) {
		asked++
		return nil, assert.AnError
	}
	require.NoError(t, f.svc.Tick(f.ctx))
	assert.Equal(t, 6, asked, "five files, and the storage itself once")
	st := filecheck.LoadState(f.ctx, f.store)
	assert.EqualValues(t, 7, st.Unread)
	assert.Equal(t, []int64{f.st.ID}, st.Left)
	assert.Zero(t, st.Files)
	assert.Empty(t, f.damaged())
}

// locked is the local driver, refusing to open anything in one folder.
type locked struct {
	*counting
	dir string
}

func (l locked) Read(ctx context.Context, p string) (io.ReadCloser, error) {
	if strings.HasPrefix(strings.Trim(p, "/"), l.dir+"/") {
		l.reads++
		return nil, os.ErrPermission
	}
	return l.counting.Read(ctx, p)
}

func TestFileCheck_AFolderNobodyMayReadDoesNotStopTheStorage(t *testing.T) {
	f := newFixture(t)
	f.on()
	require.NoError(t, os.Mkdir(filepath.Join(f.root, "secret"), 0o755))
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		f.put("secret/"+name, "x", true)
	}
	bad := f.put("bad.txt", "good", true)
	f.rot("bad.txt", "baad")
	f.svc.Resolve = func(int64) (storage.Driver, error) { return locked{f.drv, "secret"}, nil }

	require.NoError(t, f.svc.Tick(f.ctx))
	st := filecheck.LoadState(f.ctx, f.store)
	assert.Empty(t, st.Left)
	assert.EqualValues(t, 8, st.Unread)
	assert.Equal(t, 5+2, f.drv.reads, "the folder is left after five")
	got := f.damaged()
	require.Len(t, got, 1, "the file behind the folder was not checked")
	assert.Equal(t, bad.ID, got[0].NodeID)
}

func TestFileCheck_KeepsToTheRequestRate(t *testing.T) {
	f := newFixture(t)
	f.on()
	for i := range 50 {
		f.put(fmt.Sprintf("%d.txt", i), "x", true)
	}
	require.NoError(t, f.svc.Tick(f.ctx))
	assert.EqualValues(t, 50, filecheck.LoadState(f.ctx, f.store).Files)
	assert.InDelta(t, 5, f.slept.Seconds(), 0.2, "two requests a file, twenty a second")
}
