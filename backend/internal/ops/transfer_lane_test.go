package ops_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
)

type transferBarrier struct {
	*local.Driver
	entered chan string
	release chan struct{}
	mu      sync.Mutex
	writes  map[string]int
	blockAt int
}

func (w *transferBarrier) Write(ctx context.Context, p string, r io.Reader, n int64) error {
	w.mu.Lock()
	w.writes[p]++
	block := len(w.writes) >= w.blockAt
	w.mu.Unlock()
	if block {
		w.entered <- p
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-w.release:
		}
	}
	return w.Driver.Write(ctx, p, r, n)
}
func transferFixture(t *testing.T, blockAt int) (*crossFixture, *transferBarrier) {
	w := &transferBarrier{entered: make(chan string, 20), release: make(chan struct{}), writes: map[string]int{}, blockAt: blockAt}
	f := newCrossFixture(t, func(d storage.Driver) storage.Driver { w.Driver = d.(*local.Driver); return w })
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		writeA(t, f, "tree/"+name, name)
	}
	return f, w
}
func (w *transferBarrier) wait(t *testing.T) string {
	t.Helper()
	select {
	case p := <-w.entered:
		return p
	case <-time.After(10 * time.Second):
		t.Fatal("no transfer arrived")
		return ""
	}
}
func TestTransferLanePauseDrainsBoundedPoolAndFreesMainLane(t *testing.T) {
	f, w := transferFixture(t, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writeA(t, f, "other", "ok")
	op, err := f.svc.SubmitTo(ctx, ops.OpMove, f.stA.ID, f.stB.ID, []string{"tree"}, "/")
	require.NoError(t, err)
	go f.svc.Run(ctx)
	defer f.svc.Stop()
	release := sync.OnceFunc(func() { close(w.release) })
	defer release()
	for i := 0; i < ops.DefaultTransferWorkers; i++ {
		w.wait(t)
	}
	other, err := f.svc.Submit(ctx, ops.OpMove, f.stA.ID, []string{"other"}, "new/")
	require.NoError(t, err)
	require.Equal(t, ops.StatusOK, waitForOp(t, f.svc, other.ID).Status)
	ok, err := f.svc.Pause(ctx, op.ID)
	require.NoError(t, err)
	require.True(t, ok)
	release()
	require.Eventually(t, func() bool { o, err := f.svc.Get(ctx, op.ID); return err == nil && o.Status == ops.StatusPaused }, 10*time.Second, 10*time.Millisecond)
	require.Equal(t, ops.RowLease{Status: ops.StatusPaused}, rowLease(t, f.svc, op.ID), "a paused row still names who had it")
	require.DirExists(t, filepath.Join(f.rootA, "tree"))
	require.Empty(t, w.entered)
	ok, err = f.svc.Requeue(ctx, op.ID, ops.StatusPaused)
	require.NoError(t, err)
	require.True(t, ok)
	end := waitForOp(t, f.svc, op.ID)
	require.Equal(t, ops.StatusOK, end.Status, end.Error)
	require.NoDirExists(t, filepath.Join(f.rootA, "tree"))
	require.Len(t, w.writes, 5)
	for _, count := range w.writes {
		require.Equal(t, 1, count)
	}
}

// A transfer that is being paused and is cancelled in another server ends as
// cancelled. Its pause found no row to pause, and the job ended as failed.
func TestTransferLaneACancelElsewhereWinsOverAPause(t *testing.T) {
	f, w := transferFixture(t, 1)
	f.svc.SetTransferWorkers(1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	op, err := f.svc.SubmitTo(ctx, ops.OpMove, f.stA.ID, f.stB.ID, []string{"tree"}, "/")
	require.NoError(t, err)
	go f.svc.Run(ctx)
	defer f.svc.Stop()
	release := sync.OnceFunc(func() { close(w.release) })
	defer release()
	w.wait(t)
	ok, err := f.svc.Pause(ctx, op.ID)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = f.svc.Twin().Cancel(ctx, op.ID)
	require.NoError(t, err)
	require.True(t, ok)
	release()
	var end *ops.Op
	require.Eventually(t, func() bool {
		end, err = f.svc.Get(ctx, op.ID)
		return err == nil && end.Status != ops.StatusCancelling && end.Status != ops.StatusPausing
	}, 10*time.Second, 10*time.Millisecond)
	require.Equal(t, ops.StatusCancelled, end.Status, end.Error)
	require.DirExists(t, filepath.Join(f.rootA, "tree"))
}

func TestTransferLaneRestartReusesVerifiedFilesAndChosenRoot(t *testing.T) {
	f, w := transferFixture(t, 2)
	f.svc.SetTransferWorkers(1)
	ctx := context.Background()
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	require.NoError(t, os.Mkdir(filepath.Join(f.rootB, "tree"), 0755))
	op, err := f.svc.SubmitTo(ctx, ops.OpCopy, f.stA.ID, f.stB.ID, []string{"tree"}, "/")
	require.NoError(t, err)
	go f.svc.Run(run)
	second := w.wait(t)
	cancel()
	f.svc.Stop()
	close(w.release)
	require.NoError(t, f.svc.Migrate(ctx))
	go f.svc.Run(ctx)
	defer f.svc.Stop()
	end := waitForOp(t, f.svc, op.ID)
	require.Equal(t, ops.StatusOK, end.Status, end.Error)
	require.Equal(t, 1, end.Done)
	require.Len(t, w.writes, 5)
	for p, count := range w.writes {
		require.Contains(t, p, "tree-copy/")
		if p != second {
			require.Equal(t, 1, count)
		}
	}
}

// A move between two storages decides each source on its own: the one that
// failed stays where it was, and the row names it; the one carried whole is
// moved. Up to the first 0.69 build one failure kept EVERY source while the
// row counted them done.
func TestTransferLaneMoveFailureKeepsOnlyTheFailedSource(t *testing.T) {
	f := newCrossFixture(t, nil)
	writeA(t, f, "ok", "a")
	op := f.run(t, ops.OpMove, []string{"ok", "missing"}, "/")
	require.Equal(t, ops.StatusPartial, op.Status)
	require.Equal(t, 1, op.Done)
	require.Equal(t, 1, op.Failed)
	require.NoFileExists(t, filepath.Join(f.rootA, "ok"), "the source carried whole is moved")
	require.Equal(t, "a", readB(t, f, "ok"))
	require.Contains(t, op.Error, `kept at the source: "missing"`)
}
func TestTransferLaneQuotaRefusalBeforeWrite(t *testing.T) {
	f := newCrossFixture(t, nil)
	writeA(t, f, "quota", "abc")
	ctx := context.Background()
	u, err := f.store.CreateUser(ctx, "quota@test.invalid", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	f.svc.SetTransferQuota(func(_ context.Context, actor, storageID, add int64) error {
		if actor == u.ID && storageID == f.stB.ID && add == 3 {
			return errors.New("limit")
		}
		return nil
	})
	op, err := f.svc.SubmitTo(auth.WithUser(ctx, u), ops.OpCopy, f.stA.ID, f.stB.ID, []string{"quota"}, "/")
	require.NoError(t, err)
	go f.svc.Run(ctx)
	defer f.svc.Stop()
	end := waitForOp(t, f.svc, op.ID)
	require.Equal(t, ops.StatusFailed, end.Status)
	require.Contains(t, end.Error, "limit")
	require.NoFileExists(t, filepath.Join(f.rootB, "quota"))
}
