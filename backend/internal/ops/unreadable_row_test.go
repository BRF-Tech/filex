package ops_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/ops"
)

// A row nobody can ever read is failed in the end: kept waiting for good it
// would hold back every later job on its paths, and never say why.
func TestClaim_ARowThatStaysUnreadableIsFailed(t *testing.T) {
	f := newOpsFixture(t)
	sqlDB := dbOf(t, f)
	f.svc.SetReadPatience(50 * time.Millisecond)
	ctx := context.Background()
	op, err := f.svc.Submit(ctx, ops.OpDelete, f.st.ID, []string{"a.txt"}, "")
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(ctx, `UPDATE pending_ops SET created_at='unreadable' WHERE id=?`, op.ID)
	require.NoError(t, err)
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	go f.svc.Run(run)
	defer f.svc.Stop()
	require.Eventually(t, func() bool {
		f.svc.Poke()
		return rawStatus(t, sqlDB, op.ID) == ops.StatusFailed
	}, opsWait, 20*time.Millisecond)
	var msg string
	require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT error FROM pending_ops WHERE id=?`, op.ID).Scan(&msg))
	assert.Contains(t, msg, "could not read")
}
