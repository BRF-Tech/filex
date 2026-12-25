package wasmplugin

// A server that stops while an app's job writes its outputs: the outputs are
// one result, and the job is not run again over the ones that are there.

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

// stoppingSink calls stop inside the first output it writes and, when stuck,
// writes no other one until its context ends; the first neither when none.
type stoppingSink struct {
	*memSink
	stop  context.CancelFunc
	stuck bool
	none  bool
	n     int
}

func (s *stoppingSink) CommitSibling(ctx context.Context, storageID int64, dir, name string, r io.Reader, size int64, actor *int64) (string, error) {
	s.n++
	if s.n == 1 {
		s.stop()
	}
	if s.none || (s.n > 1 && s.stuck) {
		<-ctx.Done()
		return "", ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return s.memSink.CommitSibling(ctx, storageID, dir, name, r, size, actor)
}

func (h *harness) queued(t *testing.T, p *Installed, opID int64, paths ...string) *model.AppPluginJob {
	t.Helper()
	for _, rel := range paths {
		h.writeFile(t, rel, "x")
	}
	pj, _ := json.Marshal(paths)
	job := &model.AppPluginJob{ID: NewJobID(), OpID: &opID, PluginID: p.Row.ID, PluginName: p.Row.Name, ActionID: "upper",
		StorageID: h.st.ID, PathsJSON: string(pj), ParamsJSON: "{}", Locale: "en", Label: "x", Status: model.AppPluginJobPending}
	require.NoError(t, h.store.CreateAppPluginJob(context.Background(), job))
	return job
}

func (h *harness) runQueued(t *testing.T, ctx context.Context, job *model.AppPluginJob) (*model.AppPluginJob, error) {
	t.Helper()
	err := h.reg.RunPluginAction(ctx, &ops.Op{ID: *job.OpID, Kind: ops.OpPluginAction, StorageID: h.st.ID, Dest: job.ID}, nil)
	got, gerr := h.store.GetAppPluginJob(context.Background(), job.ID)
	require.NoError(t, gerr)
	return got, err
}

func TestJobStop_TheOutputsBegunAreFinished(t *testing.T) {
	h := newHarness(t, nil)
	p := h.install(t)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	h.reg.SetOutputSink(&stoppingSink{memSink: h.sink, stop: stop})
	got, err := h.runQueued(t, ctx, h.queued(t, p, 7, "docs/a.txt", "docs/b.txt"))
	require.NoError(t, err)
	assert.Equal(t, model.AppPluginJobOK, got.Status)
	assert.Equal(t, []string{"docs/a-upper.txt", "docs/b-upper.txt"}, h.sink.siblings)
}

func TestJobStop_OutOfTimeItSaysWhatIsThere(t *testing.T) {
	h := newHarness(t, nil)
	h.reg.outputGrace = 50 * time.Millisecond
	p := h.install(t)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	h.reg.SetOutputSink(&stoppingSink{memSink: h.sink, stop: stop, stuck: true})
	job := h.queued(t, p, 8, "docs/a.txt", "docs/b.txt")
	got, err := h.runQueued(t, ctx, job)
	require.Error(t, err)
	assert.Equal(t, model.AppPluginJobFailed, got.Status, "it would run again and write the first output twice")
	assert.Equal(t, []JobOutput{{Path: "docs/a-upper.txt"}}, outputsOf(got))
	require.NotNil(t, got.FinishedAt)

	row := &ops.Op{ID: 8, Kind: ops.OpPluginAction, Status: ops.StatusFailed}
	h.reg.DecorateOps(srvtext.WithReader(context.Background(), "tr"), []*ops.Op{row})
	assert.Equal(t, "restarted", row.ErrorCode)
	assert.Contains(t, row.ErrorText, "Yazılanlar: a-upper.txt.")
	assert.Equal(t, []ops.OpOutput{{Path: "main://docs/a-upper.txt"}}, row.Outputs)
}

func TestJobStop_NothingWrittenRunsAgain(t *testing.T) {
	h := newHarness(t, nil)
	h.reg.outputGrace = 50 * time.Millisecond
	p := h.install(t)
	job := h.queued(t, p, 9, "docs/a.txt")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	// The app has done its work, and the stop comes inside its first write.
	sink := &stoppingSink{memSink: h.sink, stop: stop, none: true}
	h.reg.SetOutputSink(sink)
	got, err := h.runQueued(t, ctx, job)
	require.ErrorIs(t, err, ops.ErrOutOfTime)
	require.Equal(t, 1, sink.n)
	assert.Equal(t, model.AppPluginJobPending, got.Status)
	assert.Empty(t, outputsOf(got))
	h.reg.SetOutputSink(h.sink)
	got, err = h.runQueued(t, context.Background(), got)
	require.NoError(t, err)
	assert.Equal(t, model.AppPluginJobOK, got.Status)
	assert.Equal(t, []string{"docs/a-upper.txt"}, h.sink.siblings)
}

// A process killed between two outputs leaves the row running, with the ones
// it had written on it.
func TestJobStop_AKilledServersOutputsAreNotWrittenTwice(t *testing.T) {
	h := newHarness(t, nil)
	p := h.install(t)
	job := h.queued(t, p, 10, "docs/a.txt", "docs/b.txt")
	job.Status, job.OutputsJSON = model.AppPluginJobRunning, `[{"path":"docs/a-upper.txt"}]`
	require.NoError(t, h.store.UpdateAppPluginJob(context.Background(), job))
	got, err := h.runQueued(t, context.Background(), job)
	require.Error(t, err)
	assert.Equal(t, model.AppPluginJobFailed, got.Status)
	assert.Empty(t, h.sink.siblings)
}

// The queue's row can be behind the job's own: a server killed between the two
// writes, or an old one still at it while the new one starts.
func TestJobStop_ADoneJobIsNotRunAgain(t *testing.T) {
	h := newHarness(t, nil)
	p := h.install(t)
	job := h.queued(t, p, 12, "docs/a.txt")
	_, err := h.runQueued(t, context.Background(), job)
	require.NoError(t, err)
	got, err := h.runQueued(t, context.Background(), job)
	require.NoError(t, err)
	assert.Equal(t, model.AppPluginJobOK, got.Status)
	assert.Equal(t, []string{"docs/a-upper.txt"}, h.sink.siblings, "its outputs were written twice")
}

func TestJobEnded_AFailureBeforeTheJobRanReachesItsRow(t *testing.T) {
	h := newHarness(t, nil)
	p := h.install(t)
	job := h.queued(t, p, 13, "docs/a.txt")
	h.reg.JobEnded(context.Background(), &ops.Op{ID: 13, Dest: job.ID, Status: ops.StatusFailed, Error: "storage: offline"})
	got, err := h.store.GetAppPluginJob(context.Background(), job.ID)
	require.NoError(t, err)
	assert.Equal(t, model.AppPluginJobFailed, got.Status)
	assert.Equal(t, "storage: offline", got.Error)
}

func TestJobEnded_ThePersonsCancelReachesTheJobsOwnRow(t *testing.T) {
	h := newHarness(t, nil)
	p := h.install(t)
	job := h.queued(t, p, 11, "docs/a.txt")
	h.reg.JobEnded(context.Background(), &ops.Op{ID: 11, Dest: job.ID, Status: ops.StatusCancelled})
	got, err := h.store.GetAppPluginJob(context.Background(), job.ID)
	require.NoError(t, err)
	assert.Equal(t, model.AppPluginJobCancelled, got.Status)
	assert.NotNil(t, got.FinishedAt)
}
