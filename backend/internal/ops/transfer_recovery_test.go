package ops_test

// The transfer lane carrying on after a stop, a Cancel or a failure (#234):
// what a run left at the destination is its own to finish, nothing is written
// twice, a move removes each of its sources on its own, and the first file
// that fails ends the job's writes.

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
)

// halfWriter stops a write half-way: the first half of the bytes is on the
// disk under the file's real name (the local driver writes in place), the
// rest never comes. The write ends when its context does.
type halfWriter struct {
	*local.Driver
	armed   atomic.Bool
	entered chan string
}

type halfReader struct {
	ctx     context.Context
	r       io.Reader
	left    int64
	entered func()
}

func (h *halfReader) Read(p []byte) (int, error) {
	if h.left > 0 {
		if int64(len(p)) > h.left {
			p = p[:h.left]
		}
		n, err := h.r.Read(p)
		h.left -= int64(n)
		return n, err
	}
	h.entered()
	<-h.ctx.Done()
	return 0, h.ctx.Err()
}

func (w *halfWriter) Write(ctx context.Context, p string, r io.Reader, n int64) error {
	if !w.armed.Load() {
		return w.Driver.Write(ctx, p, r, n)
	}
	once := sync.OnceFunc(func() { w.entered <- p })
	return w.Driver.Write(ctx, p, &halfReader{ctx: ctx, r: r, left: n / 2, entered: once}, n)
}

func (w *halfWriter) waitHalf(t *testing.T) string {
	t.Helper()
	select {
	case p := <-w.entered:
		return p
	case <-time.After(10 * time.Second):
		t.Fatal("no write reached its middle")
		return ""
	}
}

const bigSize = 64 << 10

func bigBody() string { return strings.Repeat("0123456789abcdef", bigSize/16) }

func halfFixture(t *testing.T) (*crossFixture, *halfWriter) {
	w := &halfWriter{entered: make(chan string, 4)}
	w.armed.Store(true)
	f := newCrossFixture(t, func(d storage.Driver) storage.Driver { w.Driver = d.(*local.Driver); return w })
	writeA(t, f, "big.bin", bigBody())
	return f, w
}

func namesIn(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	require.NoError(t, err)
	var out []string
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// A stop in the middle of a write leaves half a file under the real name, as
// a crash does. The run that carries on writes it again - it is the job's own
// - rather than refusing it as "destination changed" on every Retry.
func TestTransferResumeRewritesItsOwnHalfFile(t *testing.T) {
	f, w := halfFixture(t)
	ctx := context.Background()
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	op, err := f.svc.SubmitTo(ctx, ops.OpCopy, f.stA.ID, f.stB.ID, []string{"big.bin"}, "/")
	require.NoError(t, err)
	go f.svc.Run(run)
	w.waitHalf(t)
	cancel()
	f.svc.Stop()

	half, err := os.Stat(filepath.Join(f.rootB, "big.bin"))
	require.NoError(t, err, "the stop leaves the half file where it was")
	require.Less(t, half.Size(), int64(bigSize))
	require.Greater(t, half.Size(), int64(0))

	w.armed.Store(false)
	require.NoError(t, f.svc.Migrate(ctx))
	go f.svc.Run(ctx)
	defer f.svc.Stop()
	end := waitForOp(t, f.svc, op.ID)
	require.Equal(t, ops.StatusOK, end.Status, end.Error)
	require.Equal(t, bigBody(), readB(t, f, "big.bin"))
	require.Equal(t, []string{"big.bin"}, namesIn(t, f.rootB), "no -copy beside it")
}

// A Cancel in the middle of a write takes the half file away, and the Retry
// writes the whole one under the same name.
func TestTransferCancelMidWriteLeavesNoHalfFileAndRetries(t *testing.T) {
	f, w := halfFixture(t)
	ctx := context.Background()
	op, err := f.svc.SubmitTo(ctx, ops.OpMove, f.stA.ID, f.stB.ID, []string{"big.bin"}, "/")
	require.NoError(t, err)
	go f.svc.Run(ctx)
	defer f.svc.Stop()
	w.waitHalf(t)
	ok, err := f.svc.Cancel(ctx, op.ID)
	require.NoError(t, err)
	require.True(t, ok)
	end := waitForOp(t, f.svc, op.ID)
	require.Equal(t, ops.StatusCancelled, end.Status)
	require.NoFileExists(t, filepath.Join(f.rootB, "big.bin"), "a cancelled write leaves no half file")
	require.FileExists(t, filepath.Join(f.rootA, "big.bin"), "a cancelled move keeps its source")

	w.armed.Store(false)
	ok, err = f.svc.Requeue(ctx, op.ID, ops.StatusCancelled)
	require.NoError(t, err)
	require.True(t, ok)
	end = waitForOp(t, f.svc, op.ID)
	require.Equal(t, ops.StatusOK, end.Status, end.Error)
	require.Equal(t, bigBody(), readB(t, f, "big.bin"))
	require.NoFileExists(t, filepath.Join(f.rootA, "big.bin"))
	require.Equal(t, []string{"big.bin"}, namesIn(t, f.rootB))
}

// failingDeletes is A's driver refusing to delete some paths, or stopping
// part-way through a folder (one entry gone, then an error), as an object
// store's prefix delete can.
type failingDeletes struct {
	*local.Driver
	mu      sync.Mutex
	refuse  map[string]bool
	partway map[string]string
}

func (d *failingDeletes) Delete(ctx context.Context, p string) error {
	d.mu.Lock()
	refuse, child := d.refuse[p], d.partway[p]
	delete(d.partway, p)
	d.mu.Unlock()
	if refuse {
		return errors.New("permission denied")
	}
	if child != "" {
		if err := d.Driver.Delete(ctx, p+"/"+child); err != nil {
			return err
		}
		return errors.New("connection reset")
	}
	return d.Driver.Delete(ctx, p)
}

func (d *failingDeletes) allow() {
	d.mu.Lock()
	d.refuse = nil
	d.mu.Unlock()
}

// The source whose removal fails stays and is counted failed; the ones after
// it are still removed. Its Retry removes it without writing anything again.
func TestTransferMoveRemovesEachSourceOnItsOwn(t *testing.T) {
	del := &failingDeletes{refuse: map[string]bool{"s2": true}}
	f := newCrossFixtureWrapped(t, func(d storage.Driver) storage.Driver { del.Driver = d.(*local.Driver); return del }, nil)
	for _, name := range []string{"s1", "s2", "s3"} {
		writeA(t, f, name, name)
	}
	ctx := context.Background()
	op, err := f.svc.SubmitTo(ctx, ops.OpMove, f.stA.ID, f.stB.ID, []string{"s1", "s2", "s3"}, "/")
	require.NoError(t, err)
	go f.svc.Run(ctx)
	defer f.svc.Stop()
	end := waitForOp(t, f.svc, op.ID)
	require.Equal(t, ops.StatusPartial, end.Status)
	require.Equal(t, 2, end.Done)
	require.Equal(t, 1, end.Failed)
	require.Contains(t, end.Error, `kept at the source: "s2"`)
	require.NoFileExists(t, filepath.Join(f.rootA, "s1"))
	require.FileExists(t, filepath.Join(f.rootA, "s2"))
	require.NoFileExists(t, filepath.Join(f.rootA, "s3"), "a failed removal does not stop the ones after it")

	del.allow()
	ok, err := f.svc.Requeue(ctx, op.ID, ops.StatusPartial)
	require.NoError(t, err)
	require.True(t, ok)
	end = waitForOp(t, f.svc, op.ID)
	require.Equal(t, ops.StatusOK, end.Status, end.Error)
	require.Equal(t, 3, end.Done)
	require.NoFileExists(t, filepath.Join(f.rootA, "s2"))
	require.Equal(t, []string{"s1", "s2", "s3"}, namesIn(t, f.rootB), "no -copy of what the first run carried")
}

// countingWrites counts B's writes per path.
type countingWrites struct {
	*local.Driver
	mu     sync.Mutex
	writes map[string]int
	fail   error
}

func (w *countingWrites) Write(ctx context.Context, p string, r io.Reader, n int64) error {
	w.mu.Lock()
	w.writes[p]++
	fail := w.fail
	w.mu.Unlock()
	if fail != nil {
		return fail
	}
	return w.Driver.Write(ctx, p, r, n)
}

// A removal that stopped part-way (the record of it written, some of the
// folder gone) is finished by the Retry: up to the first 0.69 build every
// Retry answered "still present after an interrupted removal".
func TestTransferRetryFinishesAnInterruptedRemoval(t *testing.T) {
	del := &failingDeletes{partway: map[string]string{"tree": "a"}}
	cw := &countingWrites{writes: map[string]int{}}
	f := newCrossFixtureWrapped(t,
		func(d storage.Driver) storage.Driver { del.Driver = d.(*local.Driver); return del },
		func(d storage.Driver) storage.Driver { cw.Driver = d.(*local.Driver); return cw })
	for _, name := range []string{"a", "b", "c"} {
		writeA(t, f, "tree/"+name, name)
	}
	ctx := context.Background()
	op, err := f.svc.SubmitTo(ctx, ops.OpMove, f.stA.ID, f.stB.ID, []string{"tree"}, "/")
	require.NoError(t, err)
	go f.svc.Run(ctx)
	defer f.svc.Stop()
	end := waitForOp(t, f.svc, op.ID)
	require.Equal(t, ops.StatusFailed, end.Status)
	require.NoFileExists(t, filepath.Join(f.rootA, "tree", "a"))
	require.FileExists(t, filepath.Join(f.rootA, "tree", "b"))

	ok, err := f.svc.Requeue(ctx, op.ID, ops.StatusFailed)
	require.NoError(t, err)
	require.True(t, ok)
	end = waitForOp(t, f.svc, op.ID)
	require.Equal(t, ops.StatusOK, end.Status, end.Error)
	require.NoDirExists(t, filepath.Join(f.rootA, "tree"))
	for _, name := range []string{"a", "b", "c"} {
		require.Equal(t, name, readB(t, f, "tree/"+name))
	}
	require.Len(t, cw.writes, 3)
	for p, n := range cw.writes {
		require.Equal(t, 1, n, "%s was written again", p)
	}
	require.Equal(t, []string{"tree"}, namesIn(t, f.rootB))
}

// The first file that fails ends the job's writes: no file is started after
// it (a quota refusal, a full disk), so the destination is not left with a
// random part of the folder.
func TestTransferFirstFailureStopsTheRest(t *testing.T) {
	cw := &countingWrites{writes: map[string]int{}, fail: errors.New("no space left on device")}
	f := newCrossFixture(t, func(d storage.Driver) storage.Driver { cw.Driver = d.(*local.Driver); return cw })
	f.svc.SetTransferWorkers(1)
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		writeA(t, f, "tree/"+name, name)
	}
	op := f.run(t, ops.OpCopy, []string{"tree"}, "/")
	require.Equal(t, ops.StatusFailed, op.Status)
	require.Contains(t, op.Error, "no space left on device")
	require.Len(t, cw.writes, 1, "no file is started after the first one failed")
}

// sizeless is A's driver not knowing its files' sizes: it says 0, as a WebDAV
// server that sends no getcontentlength does.
type sizeless struct{ *local.Driver }

func (d *sizeless) List(ctx context.Context, p string) ([]storage.Object, error) {
	objs, err := d.Driver.List(ctx, p)
	for i := range objs {
		if objs[i].Kind == storage.KindFile {
			objs[i].Size = 0
		}
	}
	return objs, err
}

func (d *sizeless) Stat(ctx context.Context, p string) (storage.Object, error) {
	o, err := d.Driver.Stat(ctx, p)
	if o.Kind == storage.KindFile {
		o.Size = 0
	}
	return o, err
}

func TestTransferCarriesFilesOfUnknownSize(t *testing.T) {
	f := newCrossFixtureWrapped(t, func(d storage.Driver) storage.Driver { return &sizeless{d.(*local.Driver)} }, nil)
	writeA(t, f, "tree/a", "alpha")
	writeA(t, f, "one", "single")
	op := f.run(t, ops.OpCopy, []string{"tree", "one"}, "/")
	require.Equal(t, ops.StatusOK, op.Status, op.Error)
	require.Equal(t, "alpha", readB(t, f, "tree/a"))
	require.Equal(t, "single", readB(t, f, "one"))
}

// readCounting counts A's reads per path.
type readCounting struct {
	*local.Driver
	mu    sync.Mutex
	reads map[string]int
}

func (d *readCounting) Read(ctx context.Context, p string) (io.ReadCloser, error) {
	d.mu.Lock()
	d.reads[p]++
	d.mu.Unlock()
	return d.Driver.Read(ctx, p)
}

// A run that carries on does not read again what it verified and nobody
// changed since: 500 GB resumed is not 1 TB read.
func TestTransferResumeDoesNotRereadVerifiedFiles(t *testing.T) {
	rc := &readCounting{reads: map[string]int{}}
	w := &transferBarrier{entered: make(chan string, 20), release: make(chan struct{}), writes: map[string]int{}, blockAt: 3}
	f := newCrossFixtureWrapped(t,
		func(d storage.Driver) storage.Driver { rc.Driver = d.(*local.Driver); return rc },
		func(d storage.Driver) storage.Driver { w.Driver = d.(*local.Driver); return w })
	f.svc.SetTransferWorkers(1)
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		writeA(t, f, "tree/"+name, name)
	}
	ctx := context.Background()
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	op, err := f.svc.SubmitTo(ctx, ops.OpCopy, f.stA.ID, f.stB.ID, []string{"tree"}, "/")
	require.NoError(t, err)
	go f.svc.Run(run)
	w.wait(t)
	cancel()
	f.svc.Stop()
	close(w.release)

	require.NoError(t, f.svc.Migrate(ctx))
	go f.svc.Run(ctx)
	defer f.svc.Stop()
	end := waitForOp(t, f.svc, op.ID)
	require.Equal(t, ops.StatusOK, end.Status, end.Error)
	total := 0
	for _, n := range rc.reads {
		total += n
	}
	// Five files read once, and the one the stop interrupted once more.
	require.Equal(t, 6, total, "reads: %v", rc.reads)
}

// A move of the person's own files adds nothing to what they use (the
// sources go at the end): the quota does not refuse it. A copy of the same
// files is asked for every byte.
func TestTransferQuotaMoveOfOwnFilesIsNotCharged(t *testing.T) {
	f := newCrossFixture(t, nil)
	ctx := context.Background()
	u, err := f.store.CreateUser(ctx, "mover@test.invalid", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	for _, name := range []string{"mine1", "mine2"} {
		writeA(t, f, name, "abc")
		_, err := f.store.CreateNode(ctx, &model.Node{
			StorageID: f.stA.ID, Name: name, Path: name, PathHash: opsPathHash(f.stA.ID, name),
			Type: model.NodeTypeFile, Size: 3, OwnerID: &u.ID,
		})
		require.NoError(t, err)
	}
	var asked atomic.Int64
	f.svc.SetTransferQuota(func(_ context.Context, actor, _, add int64) error {
		asked.Add(1)
		if actor == u.ID && add > 0 {
			return errors.New("limit")
		}
		return nil
	})
	as := auth.WithUser(ctx, u)
	go f.svc.Run(ctx)
	defer f.svc.Stop()

	cp, err := f.svc.SubmitTo(as, ops.OpCopy, f.stA.ID, f.stB.ID, []string{"mine1"}, "/")
	require.NoError(t, err)
	end := waitForOp(t, f.svc, cp.ID)
	require.Equal(t, ops.StatusFailed, end.Status)
	require.Contains(t, end.Error, "limit")
	require.NoFileExists(t, filepath.Join(f.rootB, "mine1"))

	mv, err := f.svc.SubmitTo(as, ops.OpMove, f.stA.ID, f.stB.ID, []string{"mine1", "mine2"}, "/")
	require.NoError(t, err)
	end = waitForOp(t, f.svc, mv.ID)
	require.Equal(t, ops.StatusOK, end.Status, end.Error)
	require.Equal(t, "abc", readB(t, f, "mine1"))
	require.Equal(t, "abc", readB(t, f, "mine2"))
	require.NoFileExists(t, filepath.Join(f.rootA, "mine1"))
}
