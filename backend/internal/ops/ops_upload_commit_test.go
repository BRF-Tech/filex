package ops_test

// The `upload-commit` op kind: the queue owns the retry/progress bookkeeping,
// the injected UploadCommitter owns the bytes and every post-write hook. Same
// division as DBSync, and for the same reason — the DB mirror, search index,
// thumbnails and the writehook live in the handler layer, which cannot be
// imported from here without a cycle.

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/testutil/opswait"
)

type fakeCommitter struct {
	mu   sync.Mutex
	got  []string
	err  error
	fail bool
}

func (c *fakeCommitter) CommitUpload(_ context.Context, uploadID string, _ func(done, total int64)) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = append(c.got, uploadID)
	if c.fail {
		return c.err
	}
	return nil
}

func TestOps_UploadCommit_DispatchesToCommitter(t *testing.T) {
	f := newOpsFixture(t)
	c := &fakeCommitter{}
	f.svc.SetUploadCommitter(c)

	op := f.runOp(t, ops.OpUploadCommit, []string{"11111111-2222-3333-4444-555555555555"}, "")
	assert.Equal(t, ops.StatusOK, op.Status)
	assert.Equal(t, 1, op.Done)

	c.mu.Lock()
	defer c.mu.Unlock()
	assert.Equal(t, []string{"11111111-2222-3333-4444-555555555555"}, c.got,
		"the op's single source is the staged upload id, not a path")
}

// A failing transfer must surface as a failed op — that is what tells the UI
// (and a retry) that the bytes did not move.
func TestOps_UploadCommit_FailurePropagates(t *testing.T) {
	f := newOpsFixture(t)
	f.svc.SetUploadCommitter(&fakeCommitter{fail: true, err: errors.New("backend refused")})

	op := f.runOp(t, ops.OpUploadCommit, []string{"aaaaaaaa-2222-3333-4444-555555555555"}, "")
	assert.Equal(t, ops.StatusFailed, op.Status)
	assert.Contains(t, op.Error, "backend refused")
}

// With no committer wired the op fails loudly. Silently succeeding would tell
// the user their file is saved when nothing ever moved it.
func TestOps_UploadCommit_NoCommitterFails(t *testing.T) {
	f := newOpsFixture(t)
	op := f.runOp(t, ops.OpUploadCommit, []string{"bbbbbbbb-2222-3333-4444-555555555555"}, "")
	assert.Equal(t, ops.StatusFailed, op.Status)
	assert.Contains(t, op.Error, "upload committer")
}

func TestOps_Submit_RejectsUnknownKind(t *testing.T) {
	f := newOpsFixture(t)
	_, err := f.svc.Submit(context.Background(), "not-a-kind", f.st.ID, []string{"x"}, "")
	require.Error(t, err)
}

// halfwayCommitter copies half of a file, says so through the worker's
// progress callback, then waits for the test: an upload commit caught in the
// middle of writing the staged file to its storage, the moment the browser
// polls GET /ops/{id}.
type halfwayCommitter struct {
	total   int64
	halfway chan struct{}
	release chan struct{}
}

func (c *halfwayCommitter) CommitUpload(ctx context.Context, _ string, progress func(done, total int64)) error {
	progress(0, c.total)
	progress(c.total/2, c.total)
	close(c.halfway)
	select {
	case <-c.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	progress(c.total, c.total)
	return nil
}

// Issue #144: the commit copies the staged file into its storage from the first
// byte to the last, and on a NAS taking a 40 GB video that is minutes of a row
// that read only "Saving". The op carries the copy's bytes while it runs - on
// Get, which the browser's upload polls, and on List, which the trays poll -
// and drops them once it ends, like a cross-storage transfer's.
func TestOps_UploadCommit_ReportsBytesWhileItRuns(t *testing.T) {
	f := newOpsFixture(t)
	const size = int64(40 << 20)
	c := &halfwayCommitter{total: size, halfway: make(chan struct{}), release: make(chan struct{})}
	f.svc.SetUploadCommitter(c)

	ctx := context.Background()
	op, err := f.svc.Submit(ctx, ops.OpUploadCommit, f.st.ID, []string{"cccccccc-2222-3333-4444-555555555555"}, "")
	require.NoError(t, err)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go f.svc.Run(runCtx)
	defer f.svc.Stop()
	// Registered after Stop so it runs before it: on a failed assertion the
	// worker is still parked in the commit, and Stop would wait for ever.
	release := sync.OnceFunc(func() { close(c.release) })
	defer release()

	select {
	case <-c.halfway:
	case <-time.After(10 * time.Second):
		t.Fatal("the commit never started")
	}

	mid, err := f.svc.Get(ctx, op.ID)
	require.NoError(t, err)
	assert.Equal(t, ops.StatusRunning, mid.Status)
	assert.Equal(t, size/2, mid.BytesDone, "Get carries the bytes copied so far")
	assert.Equal(t, size, mid.BytesTotal, "and the size of the file")

	listed, err := f.svc.List(ctx, "")
	require.NoError(t, err)
	var inList *ops.Op
	for _, o := range listed {
		if o.ID == op.ID {
			inList = o
		}
	}
	require.NotNil(t, inList)
	assert.Equal(t, size/2, inList.BytesDone, "List carries them too")

	release()
	deadline := time.Now().Add(opswait.Budget)
	for {
		cur, err := f.svc.Get(ctx, op.ID)
		require.NoError(t, err)
		if cur.Status == ops.StatusOK {
			assert.Zero(t, cur.BytesTotal, "a finished commit no longer carries live counters")
			assert.Zero(t, cur.BytesDone)
			break
		}
		require.NotEqual(t, ops.StatusFailed, cur.Status, cur.Error)
		if time.Now().After(deadline) {
			t.Fatalf("the commit never finished: %s", cur.Status)
		}
		time.Sleep(15 * time.Millisecond)
	}
}
