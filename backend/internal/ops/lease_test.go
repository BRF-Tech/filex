package ops_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil/opswait"
)

// slowWork is an app runner whose jobs go on until let is closed or their
// context ends.
type slowWork struct {
	runs    atomic.Int32
	entered chan struct{}
	let     chan struct{}
	ended   chan bool // whether a run was cut off as by a stopping server
	report  int64     // what the job says it has done
}

func newSlowWork() *slowWork {
	return &slowWork{entered: make(chan struct{}, 8), let: make(chan struct{}), ended: make(chan bool, 8)}
}

func (w *slowWork) RunPluginAction(ctx context.Context, _ *ops.Op, live func(int64, int64)) error {
	w.runs.Add(1)
	if w.report > 0 {
		live(w.report, 100*w.report)
	}
	w.entered <- struct{}{}
	select {
	case <-w.let:
		return nil
	case <-ctx.Done():
		w.ended <- ops.Stopping(ctx)
		return ctx.Err()
	}
}

func (w *slowWork) wait(t *testing.T) {
	t.Helper()
	select {
	case <-w.entered:
	case <-time.After(opswait.Budget):
		t.Fatal("the job never started")
	}
}

// server is one more server on f's database, running until the test ends.
func (f *restartFixture) server(t *testing.T, w ops.PluginRunner, lease time.Duration) *ops.Service {
	t.Helper()
	s := ops.NewForDialect(f.db, f.dialect, func(int64) (storage.Driver, error) { return f.as, nil })
	s.SetLease(lease)
	s.SetPluginRunner(w)
	require.NoError(t, s.Migrate(context.Background()))
	run, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); s.Stop() })
	go s.Run(run)
	return s
}

func rowLease(t *testing.T, s *ops.Service, id int64) ops.RowLease {
	t.Helper()
	r, err := s.RowLease(context.Background(), id)
	require.NoError(t, err)
	return r
}

// A server that starts beside another one leaves its jobs alone, for longer
// than a lease lasts unheard of: the one at work keeps it.
//
// Before: the second server's start put every running row back in the queue
// and ran the job a second time beside the first.
func TestLease_TwoServersRunAJobOnce(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		w := newSlowWork()
		a := f.server(t, w, 3*time.Second)
		id := f.submit(t, ops.OpPluginAction, []string{"x"}, "job")
		a.Poke()
		w.wait(t)
		b := f.server(t, w, 3*time.Second)
		time.Sleep(8 * time.Second)
		require.EqualValues(t, 1, w.runs.Load(), "the job was run by both servers")
		require.Equal(t, ops.StatusRunning, rowLease(t, b, id).Status)
		close(w.let)
		require.Equal(t, ops.StatusOK, statusWithin(t, b, id, opswait.Budget).Status)
		require.EqualValues(t, 1, w.runs.Load())
	})
}

// A job of a server that died waits for its lease to run out, and goes on in
// one that lives, without being started.
func TestLease_ADeadServersJobGoesOn(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		w := newSlowWork()
		close(w.let)
		id := f.submit(t, ops.OpPluginAction, []string{"x"}, "job")
		require.NoError(t, f.svc.Held(context.Background(), id, "dead.1", 4*time.Second, 0, 0))
		b := f.server(t, w, 3*time.Second)
		time.Sleep(time.Second)
		require.Equal(t, ops.RowLease{Status: ops.StatusRunning, Owner: "dead.1"}, rowLease(t, b, id), "taken from a server that may be alive")
		require.Equal(t, ops.StatusOK, statusWithin(t, b, id, opswait.Budget).Status)
		require.EqualValues(t, 1, w.runs.Load())
	})
}

// Opening the queue - what `filex thumb backfill` and a server that has not
// started yet do - changes no row.
func TestLease_OpeningTheQueueTouchesNoRow(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		ctx := context.Background()
		id := f.submit(t, ops.OpPluginAction, []string{"x"}, "job")
		require.NoError(t, f.svc.Held(ctx, id, "dead.1", -time.Minute, 2, 7))
		f.boot(t)
		require.Equal(t, ops.RowLease{Status: ops.StatusRunning, Owner: "dead.1", Crashes: 2, Furthest: 7}, rowLease(t, f.svc, id))
	})
}

// A claim that has lost its row ends its job as a stopping server does, and
// writes nothing over what the row's new owner writes.
func TestLease_ALostRowEndsTheJob(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		w := newSlowWork()
		a := f.server(t, w, 3*time.Second)
		id := f.submit(t, ops.OpPluginAction, []string{"x"}, "job")
		a.Poke()
		w.wait(t)
		require.NoError(t, a.Held(context.Background(), id, "other.1", time.Hour, 1, 5))
		select {
		case stopping := <-w.ended:
			assert.True(t, stopping, "the job was told that somebody cancelled it")
		case <-time.After(opswait.Budget):
			t.Fatal("the job goes on although its row is another server's")
		}
		time.Sleep(500 * time.Millisecond)
		require.Equal(t, ops.RowLease{Status: ops.StatusRunning, Owner: "other.1", Crashes: 1, Furthest: 5}, rowLease(t, a, id))
	})
}

// A server that stops in its time gives its jobs up at once, and it does not
// count as one that died under them.
func TestLease_AStopGivesTheRowUp(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		w := newSlowWork()
		f.setup = func(s *ops.Service) { s.SetPluginRunner(w) }
		f.boot(t)
		id := f.submit(t, ops.OpPluginAction, []string{"x"}, "job")
		f.run()
		w.wait(t)
		f.stop()
		require.Equal(t, ops.RowLease{Status: ops.StatusPending}, rowLease(t, f.svc, id))
	})
}

// A job the server died under five times in a row at the same point is not
// started a sixth time by itself. It is on hold, says why, and goes on when
// somebody resumes it.
func TestLease_AfterFiveUncleanStopsTheJobIsOnHold(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		ctx := context.Background()
		w := newSlowWork()
		close(w.let)
		f.seedFolder(t, "src", abcd)
		f.seedFolder(t, "to", nil)
		app := f.submit(t, ops.OpPluginAction, []string{"x"}, "job")
		cp := f.submit(t, ops.OpCopy, []string{"src"}, "to/")
		fourth := f.submit(t, ops.OpPluginAction, []string{"x"}, "job-4")
		for id, crashes := range map[int64]int{app: ops.MaxUncleanStops - 1, cp: ops.MaxUncleanStops - 1, fourth: ops.MaxUncleanStops - 2} {
			require.NoError(t, f.svc.Held(ctx, id, "dead.1", -time.Minute, crashes, 0))
		}
		s := f.server(t, w, 3*time.Second)
		require.Equal(t, ops.StatusOK, statusWithin(t, s, fourth, opswait.Budget).Status, "one unclean stop fewer is not too many")
		for _, id := range []int64{app, cp} {
			got, err := s.Get(srvtext.WithReader(ctx, "tr"), id)
			require.NoError(t, err)
			require.Equal(t, ops.StatusPaused, got.Status)
			require.True(t, got.OnHold())
			require.Contains(t, got.ErrorText, "üst üste 5 kez")
			require.True(t, got.Cancellable)
		}
		require.EqualValues(t, 1, w.runs.Load())

		for _, id := range []int64{app, cp} {
			ok, err := s.ResumeHeld(ctx, id)
			require.NoError(t, err)
			require.True(t, ok)
			end := statusWithin(t, s, id, opswait.Budget)
			require.Equal(t, ops.StatusOK, end.Status, end.Error)
			require.Zero(t, rowLease(t, s, id).Crashes)
			ok, err = s.ResumeHeld(ctx, id)
			require.NoError(t, err)
			require.False(t, ok, "it is not on hold any more")
		}
		require.Contains(t, f.tree(t, false), "to/src/a.txt")
	})
}

// What counts is getting further than the runs before: then the earlier
// deaths are forgotten, and otherwise they are not.
func TestLease_GettingFurtherForgetsTheUncleanStops(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		for name, tc := range map[string]struct {
			before int
			want   ops.RowLease
		}{
			"further":     {before: 40, want: ops.RowLease{Status: ops.StatusRunning, Crashes: 0, Furthest: 50}},
			"not further": {before: 50, want: ops.RowLease{Status: ops.StatusRunning, Crashes: 3, Furthest: 50}},
		} {
			t.Run(name, func(t *testing.T) {
				w := newSlowWork()
				w.report = 50
				id := f.submit(t, ops.OpPluginAction, []string{"x"}, "job")
				require.NoError(t, f.svc.Held(context.Background(), id, "dead.1", -time.Minute, 2, tc.before))
				s := f.server(t, w, 3*time.Second)
				w.wait(t)
				time.Sleep(2 * time.Second) // one renewal at least
				got := rowLease(t, s, id)
				got.Owner = ""
				require.Equal(t, tc.want, got)
				close(w.let)
				require.Equal(t, ops.StatusOK, statusWithin(t, s, id, opswait.Budget).Status)
			})
		}
	})
}

// What an archive job runs is in one server's memory: the other server does
// not take it from the queue, where it could only end it as interrupted. Once
// its own server has stopped, it does.
func TestLease_AnArchiveJobIsItsServersOwn(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		ctx := context.Background()
		ran := make(chan struct{}, 1)
		submit := func(s *ops.Service) int64 {
			op, err := s.SubmitJob(ctx, ops.OpArchiveCreate, f.st.ID, []string{"a"}, "a.zip", 1, func(context.Context, func(int)) error {
				ran <- struct{}{}
				return nil
			})
			require.NoError(t, err)
			return op.ID
		}
		id := submit(f.svc)
		b := f.server(t, newSlowWork(), 3*time.Second)
		time.Sleep(time.Second)
		require.Equal(t, ops.StatusPending, rowLease(t, b, id).Status, "the other server took it")
		f.run()
		require.Equal(t, ops.StatusOK, statusWithin(t, b, id, opswait.Budget).Status)
		require.Len(t, ran, 1)
		f.stop()

		f.boot(t)
		id = submit(f.svc)
		f.svc.Stop()
		end := statusWithin(t, b, id, opswait.Budget)
		require.Equal(t, ops.StatusFailed, end.Status)
		require.Equal(t, "restarted", end.ErrorCode)
	})
}

// A thumbnail repair or a trash empty is asked for again with its own button:
// it ends instead of standing on hold.
func TestLease_ATrashEmptyTheServerDiesUnderEnds(t *testing.T) {
	f := newTrashFix(t, 0)
	ctx := context.Background()
	res, err := f.conn.Exec(`INSERT INTO pending_ops (kind, storage_id, dest_storage_id, sources_json, dest, total, status) VALUES ('trash-empty', 0, 0, '["days=0"]', '', 1, 'pending')`)
	require.NoError(t, err)
	id, _ := res.LastInsertId()
	require.NoError(t, f.svc.Held(ctx, id, "dead.1", -time.Minute, ops.MaxUncleanStops-1, 0))
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	go f.svc.Run(run)
	end := waitDone(t, f.svc, id)
	require.Equal(t, ops.StatusFailed, end.Status)
	require.Equal(t, ops.HeldCode, end.ErrorCode)
}

// A row without a lease is the job of a server of an older version working
// beside this one: a running queue leaves it alone however long it goes on, and
// also when an earlier lease of the row had run out, its owner still named: an
// older server that runs a row again changes neither. A server that starts takes
// it up, as it always did.
//
// Before: taken at the next round, every five seconds, and run a second time.
func TestLease_AnOlderServersJobIsLeftAlone(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		ctx := context.Background()
		for name, tc := range map[string]struct {
			owner  string
			leased bool
		}{
			"never leased":          {},
			"leased before":         {leased: true},
			"its owner still named": {owner: "dead.1", leased: true},
		} {
			t.Run(name, func(t *testing.T) {
				w := newSlowWork()
				close(w.let)
				id := f.submit(t, ops.OpPluginAction, []string{"x"}, "job")
				for _, ago := range []time.Duration{0, 5 * time.Second, 10 * time.Second} {
					require.NoError(t, f.svc.WorkedOnByOld(ctx, id, ago, tc.owner, tc.leased))
					f.svc.LookForGone(ctx)
					require.Equal(t, ops.RowLease{Status: ops.StatusRunning, Owner: tc.owner}, rowLease(t, f.svc, id), "taken from the older server after %s", ago)
				}
				s := f.server(t, w, 3*time.Second)
				require.Equal(t, ops.StatusOK, statusWithin(t, s, id, opswait.Budget).Status)
				require.EqualValues(t, 1, w.runs.Load())
			})
		}
	})
}

// A job a stopping server leaves at work goes on in one that is running
// already, and not as one its server died under.
func TestLease_AJobGivenUpGoesOnInARunningServer(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		w := newSlowWork()
		id := f.submit(t, ops.OpPluginAction, []string{"x"}, "job")
		require.NoError(t, f.svc.Held(context.Background(), id, "stopping.1", time.Hour, 2, 0))
		b := f.server(t, w, 3*time.Second)
		f.svc.GiveUp(id, "stopping.1")
		w.wait(t)
		require.Zero(t, rowLease(t, b, id).Crashes)
		close(w.let)
		require.Equal(t, ops.StatusOK, statusWithin(t, b, id, opswait.Budget).Status)
	})
}

// SQLite has one connection. A statement of the server itself that holds it for
// longer than a lease does not end the job.
func TestLease_ABusySQLiteDoesNotEndTheJob(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		if f.dialect != "sqlite" {
			t.Skip("one connection is SQLite's")
		}
		w := newSlowWork()
		a := f.server(t, w, 3*time.Second)
		id := f.submit(t, ops.OpPluginAction, []string{"x"}, "job")
		a.Poke()
		w.wait(t)
		only, err := f.db.Conn(context.Background())
		require.NoError(t, err)
		select {
		case <-w.ended:
			_ = only.Close()
			t.Fatal("the job ended while the database was busy")
		case <-time.After(5 * time.Second):
		}
		require.NoError(t, only.Close())
		close(w.let)
		require.Equal(t, ops.StatusOK, statusWithin(t, a, id, opswait.Budget).Status)
		require.EqualValues(t, 1, w.runs.Load())
	})
}

// A cancel reaches a job another server is working on, and holds when that
// server stops before it has read it.
func TestLease_ACancelReachesTheOtherServersJob(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		for name, stops := range map[string]bool{"goes on": false, "stops": true} {
			t.Run(name, func(t *testing.T) {
				ctx := context.Background()
				w := newSlowWork()
				f.setup = func(s *ops.Service) {
					s.SetPluginRunner(w)
					if !stops {
						s.SetLease(3 * time.Second)
					}
				}
				f.boot(t)
				id := f.submit(t, ops.OpPluginAction, []string{"x"}, "job")
				f.run()
				w.wait(t)
				b := f.server(t, w, 3*time.Second)
				ok, err := b.Cancel(ctx, id)
				require.NoError(t, err)
				require.True(t, ok, "the cancel was refused")
				if stops {
					f.stop()
				}
				require.Eventually(t, func() bool { return rowLease(t, b, id).Status == ops.StatusCancelled },
					opswait.Budget, 20*time.Millisecond)
				require.EqualValues(t, 1, w.runs.Load())
				f.stop()
			})
		}
	})
}

// An error in the middle of a round does not lose the jobs the round had put
// back before it: a trash empty waits for nobody but the one who starts it.
func TestLease_AnErrorHalfWayStartsWhatWasPutBack(t *testing.T) {
	f := newTrashFix(t, 0)
	ctx := context.Background()
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	go f.svc.Run(run)
	// Once a lane works, the start's own look for left jobs is over.
	first, err := f.svc.Submit(ctx, ops.OpDelete, f.sid, []string{"x"}, "")
	require.NoError(t, err)
	waitDone(t, f.svc, first.ID)
	_, err = f.conn.Exec(`CREATE TRIGGER no_put_back BEFORE UPDATE ON pending_ops WHEN OLD.kind='plugin-action' BEGIN SELECT RAISE(ABORT, 'no'); END`)
	require.NoError(t, err)
	res, err := f.conn.Exec(`INSERT INTO pending_ops (kind, storage_id, dest_storage_id, sources_json, dest, total, status, started_at, owner, lease_until) VALUES
		('trash-empty', 0, 0, '["days=0"]', '', 1, 'running', datetime('now','-2 minutes'), 'dead.1', datetime('now','-1 minutes')),
		('plugin-action', 0, 0, '["x"]', '', 1, 'running', datetime('now','-2 minutes'), 'dead.1', datetime('now','-1 minutes'))`)
	require.NoError(t, err)
	last, _ := res.LastInsertId()
	end := waitDone(t, f.svc, last-1)
	require.Equal(t, ops.StatusOK, end.Status, end.Error)
}

// A job that has ended names nobody: a server of an older version that runs it
// again leaves the owner and the lease it finds.
func TestLease_AnEndedJobNamesNobody(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		w := newSlowWork()
		close(w.let)
		s := f.server(t, w, 3*time.Second)
		id := f.submit(t, ops.OpPluginAction, []string{"x"}, "job")
		s.Poke()
		require.Equal(t, ops.StatusOK, statusWithin(t, s, id, opswait.Budget).Status)
		require.Equal(t, ops.RowLease{Status: ops.StatusOK}, rowLease(t, s, id))
		leased, err := s.Leased(context.Background(), id)
		require.NoError(t, err)
		require.False(t, leased)
	})
}

// A queued archive job cancelled in another server leaves its own server's
// memory, with the password it may hold.
func TestLease_AnArchiveJobCancelledElsewhereIsForgotten(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		ctx := context.Background()
		f.setup = func(s *ops.Service) { s.SetLease(3 * time.Second) }
		f.boot(t)
		forgotten := make(chan struct{})
		op, err := f.svc.SubmitJobWithCleanup(ctx, ops.OpArchiveCreate, f.st.ID, []string{"a"}, "a.zip", 1,
			func(context.Context, func(int)) error { return nil }, func() { close(forgotten) })
		require.NoError(t, err)
		ok, err := f.svc.Twin().Cancel(ctx, op.ID)
		require.NoError(t, err)
		require.True(t, ok)
		select {
		case <-forgotten:
		case <-time.After(opswait.Budget):
			t.Fatal("the cancelled job is still in its server's memory")
		}
		require.Equal(t, ops.StatusCancelled, rowLease(t, f.svc, op.ID).Status)
	})
}

// A start whose look for left jobs fails makes it again until it is through: no
// later round finds a row without a lease. What an older server beside this one
// has begun since is left to it.
func TestLease_AStartThatCouldNotLookLooksAgain(t *testing.T) {
	f := newTrashFix(t, 0)
	ctx := context.Background()
	_, err := f.conn.Exec(`CREATE TRIGGER no_put_back BEFORE UPDATE ON pending_ops WHEN OLD.kind='trash-empty' BEGIN SELECT RAISE(ABORT, 'no'); END`)
	require.NoError(t, err)
	empty := func(since string) int64 {
		res, err := f.conn.Exec(`INSERT INTO pending_ops (kind, storage_id, dest_storage_id, sources_json, dest, total, status, started_at) VALUES
			('trash-empty', 0, 0, '["days=0"]', '', 1, 'running', ` + since + `)`)
		require.NoError(t, err)
		id, _ := res.LastInsertId()
		return id
	}
	left := empty(`datetime('now','-2 minutes')`)
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	go f.svc.Run(run)
	// Once a lane works, the start's own look is over.
	first, err := f.svc.Submit(ctx, ops.OpDelete, f.sid, []string{"x"}, "")
	require.NoError(t, err)
	waitDone(t, f.svc, first.ID)
	time.Sleep(1100 * time.Millisecond) // the clock has whole seconds
	theirs := empty(`CURRENT_TIMESTAMP`)
	_, err = f.conn.Exec(`DROP TRIGGER no_put_back`)
	require.NoError(t, err)
	end := waitDone(t, f.svc, left)
	require.Equal(t, ops.StatusOK, end.Status, end.Error)
	require.Equal(t, ops.RowLease{Status: ops.StatusRunning}, rowLease(t, f.svc, theirs), "taken from the older server")
}

// An empty that is being cancelled still runs: a new request joins it.
func TestLease_ATrashEmptyBeingCancelledIsActive(t *testing.T) {
	f := newTrashFix(t, 0)
	res, err := f.conn.Exec(`INSERT INTO pending_ops (kind, storage_id, dest_storage_id, sources_json, dest, total, status) VALUES ('trash-empty', 0, 0, '["days=0"]', '', 1, 'cancelling')`)
	require.NoError(t, err)
	id, _ := res.LastInsertId()
	op, err := f.svc.ActiveTrashEmpty(context.Background(), "")
	require.NoError(t, err)
	require.NotNil(t, op)
	require.Equal(t, id, op.ID)
}
