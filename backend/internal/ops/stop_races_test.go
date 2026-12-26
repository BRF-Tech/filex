package ops_test

// What meets a stopping server: a Cancel, a second server on the same
// database, an object store's hidden markers, a database that does not take
// the job's end, a storage that hangs. On every engine the environment
// names, where the engine has a say in it.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/opswait"
)

func (f *restartFixture) status(t *testing.T, id int64) string {
	t.Helper()
	var s string
	require.NoError(t, f.db.QueryRowContext(context.Background(), fmt.Sprintf(`SELECT status FROM pending_ops WHERE id=%d`, id)).Scan(&s))
	return s
}

// A Cancel that comes once the job has seen the stop, and before its row says
// so, was answered "cancelled" and the job ran again at the next start.
func TestStop_ACancelDuringTheStopIsKept(t *testing.T) {
	for _, kind := range []string{ops.OpCopy, ops.OpDelete, ops.OpUploadCommit, ops.OpPluginAction} {
		t.Run(kind, func(t *testing.T) {
			onRestart(t, func(t *testing.T, f *restartFixture) {
				w := &waitingWork{entered: make(chan struct{})}
				f.setup = func(s *ops.Service) { s.SetUploadCommitter(w); s.SetPluginRunner(w) }
				f.boot(t)
				f.seedFolder(t, "src", abcd)
				f.seedFolder(t, "to", nil)
				f.drv.arm(1, false)
				dest := "to/"
				if kind == ops.OpDelete {
					dest = ""
				}
				id := f.submit(t, kind, []string{"src"}, dest)
				f.run()
				byWorker := kind == ops.OpUploadCommit || kind == ops.OpPluginAction
				if byWorker {
					<-w.entered
				} else {
					f.held(t)
				}
				said := false
				restore := ops.SetStopHook(func(id int64) { said, _ = f.svc.Cancel(context.Background(), id) })
				f.stop()
				restore()
				require.True(t, said, "the cancel was refused")
				// A delete waits once more, to put back what it had moved.
				waits := ops.StatusCancelled
				if kind == ops.OpDelete {
					waits = ops.StatusPending
				}
				assert.Equal(t, waits, f.status(t, id))
				if byWorker {
					assert.Equal(t, []string{ops.StatusCancelled}, w.ended, "who does the work still waits for the next start")
				}
				f.drv.arm(-1, false)
				f.boot(t)
				f.run()
				time.Sleep(200 * time.Millisecond)
				assert.Equal(t, ops.StatusCancelled, statusWithin(t, f.svc, id, opswait.Budget).Status)
				if kind == ops.OpDelete {
					assert.Equal(t, whole("src"), f.tree(t, false))
				}
				if byWorker {
					assert.Equal(t, 1, w.runs)
				}
			})
		})
	}
}

// The same when it comes a moment earlier, before the queue has looked: the
// upload or the app had seen the stop and left its job as one that goes on.
func TestStop_ACancelAfterTheWorkerSawTheStopReachesIt(t *testing.T) {
	for _, kind := range []string{ops.OpUploadCommit, ops.OpPluginAction} {
		t.Run(kind, func(t *testing.T) {
			onRestart(t, func(t *testing.T, f *restartFixture) {
				w := &waitingWork{entered: make(chan struct{})}
				f.setup = func(s *ops.Service) { s.SetUploadCommitter(w); s.SetPluginRunner(w) }
				f.boot(t)
				id := f.submit(t, kind, []string{"x"}, "job")
				said := false
				w.onStop = func() { said, _ = f.svc.Cancel(context.Background(), id) }
				f.run()
				<-w.entered
				f.stop()
				require.True(t, said)
				assert.Equal(t, ops.StatusCancelled, f.status(t, id))
				assert.Equal(t, []string{ops.StatusCancelled}, w.ended)
			})
		})
	}
}

// Many times over, with the two at whatever distance they fall: a Cancel that
// was answered yes is never followed by a job that waits.
func TestStop_CancelAndStopTogether(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		for i := range 25 {
			w := &waitingWork{entered: make(chan struct{})}
			f.setup = func(s *ops.Service) { s.SetPluginRunner(w) }
			f.boot(t)
			id := f.submit(t, ops.OpPluginAction, []string{"x"}, "job")
			f.run()
			<-w.entered
			said := make(chan bool)
			go func(svc *ops.Service) {
				time.Sleep(time.Duration(i*40) * time.Microsecond)
				ok, _ := svc.Cancel(context.Background(), id)
				said <- ok
			}(f.svc)
			f.stop()
			if ok := <-said; ok {
				assert.Equal(t, ops.StatusCancelled, f.status(t, id), "round %d", i)
			} else {
				assert.Equal(t, ops.StatusPending, f.status(t, id), "round %d", i)
			}
			_, err := f.svc.Cancel(context.Background(), id)
			require.NoError(t, err)
		}
	})
}

// A job cancelled while it waits is told to who would have done its work: an
// upload's session said "committing" for good.
func TestCancel_AJobThatNeverRanIsToldToItsWorker(t *testing.T) {
	for _, kind := range []string{ops.OpUploadCommit, ops.OpPluginAction} {
		t.Run(kind, func(t *testing.T) {
			f := newOpsFixture(t)
			w := &waitingWork{entered: make(chan struct{})}
			f.svc.SetUploadCommitter(w)
			f.svc.SetPluginRunner(w)
			op, err := f.svc.Submit(context.Background(), kind, f.st.ID, []string{"x"}, "job")
			require.NoError(t, err)
			ok, err := f.svc.Cancel(context.Background(), op.ID)
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, []string{ops.StatusCancelled}, w.ended)
		})
	}
}

// The old server was not heard from for so long that the new one took the job
// up, and ended it before the old one writes that it waits.
func TestStop_ALateServerDoesNotReopenAnEndedJob(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		w := &waitingWork{entered: make(chan struct{})}
		f.setup = func(s *ops.Service) { s.SetPluginRunner(w) }
		f.boot(t)
		id := f.submit(t, ops.OpPluginAction, []string{"x"}, "job")
		f.run()
		<-w.entered
		restore := ops.SetStopHook(func(id int64) {
			next := ops.NewForDialect(f.db, f.dialect, func(int64) (storage.Driver, error) { return f.as, nil })
			next.SetPluginRunner(w)
			assert.NoError(t, next.Migrate(context.Background()))
			assert.NoError(t, next.Lapse(context.Background(), id))
			run, cancel := context.WithCancel(context.Background())
			defer next.Stop()
			defer cancel()
			go next.Run(run)
			assert.Equal(t, ops.StatusOK, statusWithin(t, next, id, opswait.Budget).Status)
		})
		f.stop()
		restore()
		assert.Equal(t, ops.StatusOK, f.status(t, id), "the old server put an ended job back in the queue")
		f.boot(t)
		f.run()
		time.Sleep(200 * time.Millisecond)
		assert.Equal(t, 2, w.runs)
	})
}

// An empty folder on an object store is a hidden object, which a stop can cut
// off between its copy and its removal like any other: no listing shows it,
// and the folder it kept came back at the old place.
func TestStop_AnObjectStoresFolderLeavesNoMarkerBehind(t *testing.T) {
	for _, kind := range []string{ops.OpMove, ops.OpDelete} {
		for _, at := range []string{"src/.empty", "src/sub/.empty", "src/sub/deep/.empty"} {
			t.Run(kind+" "+at, func(t *testing.T) {
				onRestart(t, func(t *testing.T, f *restartFixture) {
					ctx := context.Background()
					f.seedFolder(t, "src", map[string]string{"a.txt": "a"})
					f.seedFolder(t, "to", nil)
					for _, dir := range []string{"src/sub", "src/sub/deep"} {
						require.NoError(t, f.as.(storage.Mkdirer).Mkdir(ctx, dir))
					}
					node := f.row(t, "src")
					f.drv.armAt(-1, at, true)
					dest := "to/"
					if kind == ops.OpDelete {
						dest = ""
					}
					id := f.submit(t, kind, []string{"src"}, dest)
					f.stopInside(t)
					require.Contains(t, f.drv.keys("src"), strings.TrimPrefix(at, "src/"))
					end := f.restart(t, id)
					require.Equal(t, ops.StatusOK, end.Status, end.Error)

					assert.Empty(t, f.drv.keys("src"), "the folder is still at its old place")
					row, err := f.store.GetNode(ctx, node.ID)
					require.NoError(t, err)
					assert.Equal(t, []string{".empty", "a.txt", "sub/.empty", "sub/deep/.empty"}, f.drv.keys(strings.Trim(row.Path, "/")))
				})
			})
		}
	}
}

// Where a copy is whole or absent, a file that only begins as the source does
// - an empty one, above all - was put there by somebody else.
func TestStop_AnObjectStoresShorterFileIsSomebodyElses(t *testing.T) {
	for name, body := range map[string]string{"empty": "", "same beginning": "01234"} {
		for _, kind := range []string{ops.OpCopy, ops.OpMove} {
			t.Run(kind+" "+name, func(t *testing.T) {
				onRestart(t, func(t *testing.T, f *restartFixture) {
					f.seed(t, "big.txt", "0123456789")
					f.seedFolder(t, "to", nil)
					f.drv.arm(0, false)
					id := f.submit(t, kind, []string{"big.txt"}, "to/")
					f.stopInside(t)
					require.NoError(t, os.WriteFile(filepath.Join(f.drv.root, "to", "big.txt"), []byte(body), 0o644))
					end := f.restart(t, id)
					require.Equal(t, ops.StatusOK, end.Status, end.Error)
					got := f.tree(t, false)
					assert.Equal(t, body, got["to/big.txt"], "somebody's file was replaced")
					assert.Equal(t, "0123456789", got["to/big-copy.txt"])
				})
			})
		}
	}
}

// The steps a job wrote go once its end is on the row, not before: a server
// that stops between the two runs the job again, and needs them. (SQLite's
// trigger is what refuses the write.)
func TestClaim_TheStepsStayUntilTheEndIsWritten(t *testing.T) {
	f := newOpsFixture(t)
	sqlDB := dbOf(t, f)
	ctx := context.Background()
	f.seedFile(t, "a.txt", "hello")
	f.seedDir(t, "to")
	op, err := f.svc.Submit(ctx, ops.OpCopy, f.st.ID, []string{"a.txt"}, "to/")
	require.NoError(t, err)
	answer := refuse(t, sqlDB, ops.StatusOK)
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	go f.svc.Run(run)
	defer f.svc.Stop()
	require.Eventually(t, func() bool {
		cur, err := f.svc.Get(ctx, op.ID)
		return err == nil && cur.Done == 1
	}, opsWait, 5*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	require.Equal(t, ops.StatusRunning, rawStatus(t, sqlDB, op.ID))
	n, err := f.svc.TransferSteps(ctx, op.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, n, "a restart now would copy the file a second time")
	answer()
	assert.Equal(t, ops.StatusOK, statusWithin(t, f.svc, op.ID, 20*time.Second).Status)
	require.Eventually(t, func() bool {
		n, err := f.svc.TransferSteps(ctx, op.ID)
		return err == nil && n == 0
	}, opsWait, 5*time.Millisecond)
}

// partWritten is an app job that had written some of its outputs.
type partWritten struct{ runs int }

func (p *partWritten) RunPluginAction(ctx context.Context, _ *ops.Op, _ func(int64, int64)) error {
	p.runs++
	<-ctx.Done()
	return ops.Ended(errors.New("some of it is there"))
}

func TestStop_AJobThatSaysItIsOverIsNotRunAgain(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		p := &partWritten{}
		f.setup = func(s *ops.Service) { s.SetPluginRunner(p) }
		f.boot(t)
		id := f.submit(t, ops.OpPluginAction, []string{"x"}, "job")
		f.run()
		require.Eventually(t, func() bool { return f.status(t, id) == ops.StatusRunning }, opsWait, 5*time.Millisecond)
		time.Sleep(50 * time.Millisecond)
		f.stop()
		end, err := f.svc.Get(context.Background(), id)
		require.NoError(t, err)
		assert.Equal(t, ops.StatusFailed, end.Status)
		assert.Equal(t, "some of it is there", end.Error)
		assert.Equal(t, 1, p.runs)
	})
}

func TestOutlast(t *testing.T) {
	ended := func(t *testing.T, ctx context.Context, cause error) {
		t.Helper()
		select {
		case <-ctx.Done():
			assert.ErrorIs(t, context.Cause(ctx), cause)
		case <-time.After(opsWait):
			t.Fatal("it does not end")
		}
	}
	t.Run("its time runs out after the stop", func(t *testing.T) {
		stop, cancel := context.WithCancel(context.Background())
		job, _ := ops.WithHandle(stop)
		out, done := ops.Outlast(job, time.Millisecond)
		defer done()
		cancel()
		ended(t, out, ops.ErrOutOfTime)
	})
	// The cause is the first thing that ended it: the Cancel, so the stop
	// before it had not.
	t.Run("a cancel after the stop", func(t *testing.T) {
		stop, cancel := context.WithCancel(context.Background())
		job, say := ops.WithHandle(stop)
		out, done := ops.Outlast(job, time.Hour)
		defer done()
		cancel()
		<-job.Done()
		say()
		ended(t, out, ops.ErrCancelled)
	})
	t.Run("a cancel and no stop", func(t *testing.T) {
		job, say := ops.WithHandle(context.Background())
		out, done := ops.Outlast(job, time.Hour)
		defer done()
		say()
		ended(t, out, ops.ErrCancelled)
	})
}

// lastWrites is an app job writing its last outputs while the server stops.
type lastWrites struct {
	entered chan struct{}
	onStop  func()
	cause   error
}

func (l *lastWrites) RunPluginAction(ctx context.Context, _ *ops.Op, _ func(int64, int64)) error {
	out, done := ops.Outlast(ctx, time.Hour)
	defer done()
	close(l.entered)
	<-ctx.Done()
	l.onStop()
	<-out.Done()
	l.cause = context.Cause(out)
	return errors.New("cut off")
}

// A Cancel that comes while a stopping server lets an app write its last
// outputs was answered "cancelled", and they were written all the same.
func TestStop_ACancelEndsTheLastWrites(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		l := &lastWrites{entered: make(chan struct{})}
		f.setup = func(s *ops.Service) { s.SetPluginRunner(l) }
		f.boot(t)
		id := f.submit(t, ops.OpPluginAction, []string{"x"}, "job")
		said := false
		l.onStop = func() { said, _ = f.svc.Cancel(context.Background(), id) }
		f.run()
		<-l.entered
		f.stop()
		require.True(t, said)
		assert.ErrorIs(t, l.cause, ops.ErrCancelled)
		assert.Equal(t, ops.StatusCancelled, f.status(t, id))
	})
}

// A job the queue fails before it hands it over is told to who does its work.
func TestFail_AJobThatIsNotHandedOverIsTold(t *testing.T) {
	for _, kind := range []string{ops.OpUploadCommit, ops.OpPluginAction} {
		t.Run(kind, func(t *testing.T) {
			onRestart(t, func(t *testing.T, f *restartFixture) {
				w := &waitingWork{entered: make(chan struct{})}
				f.svc = ops.NewForDialect(f.db, f.dialect, func(int64) (storage.Driver, error) { return nil, errors.New("offline") })
				f.svc.SetUploadCommitter(w)
				f.svc.SetPluginRunner(w)
				require.NoError(t, f.svc.Migrate(context.Background()))
				id := f.submit(t, kind, []string{"x"}, "job")
				f.run()
				assert.Equal(t, ops.StatusFailed, statusWithin(t, f.svc, id, opswait.Budget).Status)
				f.stop()
				assert.Equal(t, []string{ops.StatusFailed}, w.ended)
				assert.Zero(t, w.runs)
			})
		})
	}
}

// A step on a share that has stopped answering does not end with its context:
// the stop goes on without it, and the next start has the row.
func TestStop_AStepThatHangsDoesNotHoldTheStop(t *testing.T) {
	h := newHold()
	t.Cleanup(h.let)
	f, sqlDB := newLaneFixture(t, func(d *local.Driver) storage.Driver {
		return &heldMover{Driver: d, path: "Leon", h: h}
	})
	f.svc.SetFinishGrace(200 * time.Millisecond)
	f.seedDir(t, "Leon")
	f.seedDir(t, "to")
	ctx := context.Background()
	op, err := f.svc.Submit(ctx, ops.OpMove, f.st.ID, []string{"Leon"}, "to/")
	require.NoError(t, err)
	run, cancel := context.WithCancel(ctx)
	go f.svc.Run(run)
	<-h.entered
	cancel()
	stopped := make(chan struct{})
	go func() { f.svc.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(opsWait):
		t.Fatal("the stop waits for a step that hangs")
	}
	assert.Equal(t, ops.StatusRunning, rawStatus(t, sqlDB, op.ID))
	h.let()
	require.Eventually(t, func() bool { return rawStatus(t, sqlDB, op.ID) != ops.StatusRunning }, opsWait, 5*time.Millisecond)
}
