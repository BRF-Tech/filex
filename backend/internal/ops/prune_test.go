package ops_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/ops"
)

// The steps of a transfer that ended ok go with it: an ok row never runs
// again. Finished rows older than the retention are pruned, and the steps
// of those with them.
func TestTransferStepsAndFinishedRowsArePruned(t *testing.T) {
	f := newCrossFixture(t, nil)
	writeA(t, f, "x", "x")
	ctx := context.Background()
	op := f.run(t, ops.OpCopy, []string{"x"}, "/")
	require.Equal(t, ops.StatusOK, op.Status, op.Error)
	n, err := f.svc.TransferSteps(ctx, op.ID)
	require.NoError(t, err)
	require.Zero(t, n, "an ok transfer keeps no steps")

	failed := f.run(t, ops.OpCopy, []string{"missing", "x"}, "dir/")
	require.Equal(t, ops.StatusPartial, failed.Status)
	n, err = f.svc.TransferSteps(ctx, failed.ID)
	require.NoError(t, err)
	require.NotZero(t, n, "a partial transfer keeps its steps for its Retry")

	pruned, err := f.svc.PruneFinished(ctx, ops.FinishedRetention)
	require.NoError(t, err)
	require.Zero(t, pruned, "nothing is old enough yet")
	require.NoError(t, f.svc.AgeFinished(ctx, 31*24*time.Hour))
	pruned, err = f.svc.PruneFinished(ctx, ops.FinishedRetention)
	require.NoError(t, err)
	require.Equal(t, int64(2), pruned)
	_, err = f.svc.Get(ctx, failed.ID)
	require.Error(t, err)
	n, err = f.svc.TransferSteps(ctx, failed.ID)
	require.NoError(t, err)
	require.Zero(t, n, "the steps went with their row")
}
