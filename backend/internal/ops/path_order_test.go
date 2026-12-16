package ops_test

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/ops"
)

// A delete of a folder queued while a transfer of it runs waits for the
// transfer, as it did when one worker took every job in order; a job on other
// paths does not wait.
func TestTransferHoldsBackJobsOnItsPaths(t *testing.T) {
	f, w := transferFixture(t, 1)
	ctx := context.Background()
	writeA(t, f, "other", "x")
	cp, err := f.svc.SubmitTo(ctx, ops.OpCopy, f.stA.ID, f.stB.ID, []string{"tree"}, "/")
	require.NoError(t, err)
	go f.svc.Run(ctx)
	defer f.svc.Stop()
	release := sync.OnceFunc(func() { close(w.release) })
	defer release()
	w.wait(t)

	behind, err := f.svc.Submit(ctx, ops.OpDelete, f.stA.ID, []string{"tree/c"}, "")
	require.NoError(t, err)
	free, err := f.svc.Submit(ctx, ops.OpDelete, f.stA.ID, []string{"other"}, "")
	require.NoError(t, err)
	require.Equal(t, ops.StatusOK, waitForOp(t, f.svc, free.ID).Status, "a job on other paths runs")
	cur, err := f.svc.Get(ctx, behind.ID)
	require.NoError(t, err)
	require.Equal(t, ops.StatusPending, cur.Status, "the delete inside the folder being carried waits")
	require.FileExists(t, filepath.Join(f.rootA, "tree", "c"))

	release()
	end := waitForOp(t, f.svc, cp.ID)
	require.Equal(t, ops.StatusOK, end.Status, end.Error)
	require.Equal(t, "c", readB(t, f, "tree/c"))
	require.Equal(t, ops.StatusOK, waitForOp(t, f.svc, behind.ID).Status)
	require.NoFileExists(t, filepath.Join(f.rootA, "tree", "c"))
}
