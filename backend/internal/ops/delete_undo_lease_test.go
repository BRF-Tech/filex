package ops_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/testutil/opswait"
)

// A delete cancelled from another server, whose own server went before it had
// put its items back, is put back by the one that takes it up: one that starts,
// and one that is running.
func TestDelete_ACancelTheServerDidNotLiveToCarryOutIsCarriedOut(t *testing.T) {
	for name, starts := range map[string]bool{"a server that starts": true, "a server that runs": false} {
		t.Run(name, func(t *testing.T) {
			onRestart(t, func(t *testing.T, f *restartFixture) {
				ctx := context.Background()
				f.seedFolder(t, "src", abcd)
				f.seed(t, "later.txt", "later")
				f.setup = func(s *ops.Service) { s.SetDeleteWorkers(1) }
				f.boot(t)
				f.drv.arm(2, false)
				id := f.submit(t, ops.OpDelete, []string{"src", "later.txt"}, "")
				f.stopInside(t)
				require.NotEmpty(t, f.tree(t, true))
				f.drv.arm(-1, false)

				left := -time.Minute
				if !starts {
					left = 4 * time.Second // not lapsed yet when the server starts
				}
				require.NoError(t, f.svc.Held(ctx, id, "dead.1", left, 0, 0))
				_, err := f.db.ExecContext(ctx, fmt.Sprintf(`UPDATE pending_ops SET status='cancelling' WHERE id=%d`, id))
				require.NoError(t, err)

				f.boot(t)
				f.run()
				require.Eventually(t, func() bool { return rowLease(t, f.svc, id).Status == ops.StatusCancelled },
					opswait.Budget, 20*time.Millisecond)
				want := whole("src")
				want["later.txt"] = "later"
				assert.Equal(t, want, f.tree(t, false))
				assert.Empty(t, f.tree(t, true), "left in the trash, where no row names it")
				f.live(t, "src")
			})
		})
	}
}

// A delete a stopping server was cut off in waits with half a folder in the
// trash. Cancelled there, or while it is on hold, or in the instant its lane has
// claimed it or its stopping server is about to write that it waits, it puts
// that half back before it ends.
func TestDelete_CancelledWhileItWaitsHalfDone_IsPutBack(t *testing.T) {
	for _, when := range []string{"waiting", "on hold", "claimed", "as the server stops"} {
		t.Run(when, func(t *testing.T) {
			onRestart(t, func(t *testing.T, f *restartFixture) {
				ctx := context.Background()
				f.seedFolder(t, "src", abcd)
				f.seed(t, "later.txt", "later")
				f.setup = func(s *ops.Service) { s.SetDeleteWorkers(1) }
				f.boot(t)
				f.drv.arm(2, false)
				id := f.submit(t, ops.OpDelete, []string{"src", "later.txt"}, "")
				cancel := func() {
					ok, err := f.svc.Cancel(ctx, id)
					assert.NoError(t, err)
					assert.True(t, ok)
				}
				restore := func() {}
				if when == "as the server stops" {
					restore = ops.SetStopHook(func(int64) { cancel() })
				}
				f.stopInside(t)
				restore()
				require.NotEmpty(t, f.tree(t, true))
				f.drv.arm(-1, false)
				f.boot(t)

				switch when {
				case "as the server stops":
				case "claimed":
					var once sync.Once
					defer ops.SetClaimHook(func(got int64) {
						if got == id {
							once.Do(cancel)
						}
					})()
				case "on hold":
					_, err := f.db.ExecContext(ctx, fmt.Sprintf(`UPDATE pending_ops SET status='paused' WHERE id=%d`, id))
					require.NoError(t, err)
					cancel()
				default:
					require.Equal(t, ops.StatusPending, f.status(t, id))
					cancel()
				}
				f.run()
				require.Equal(t, ops.StatusCancelled, statusWithin(t, f.svc, id, opswait.Budget).Status)
				want := whole("src")
				want["later.txt"] = "later"
				assert.Equal(t, want, f.tree(t, false))
				assert.Empty(t, f.tree(t, true), "left in the trash, where no row names it")
				f.live(t, "src")
			})
		})
	}
}

// A delete a stopping server was cut off in goes on with its rest, also when the
// commit of its claim fails once: nobody has cancelled it.
func TestDelete_AClaimThatFailsIsNoCancel(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		if f.dialect != "sqlite" {
			t.Skip("the commit is made to fail with SQLite's own means")
		}
		f.seedFolder(t, "src", abcd)
		f.drv.arm(2, false)
		id := f.submit(t, ops.OpDelete, []string{"src"}, "")
		f.stopInside(t)
		require.NotEmpty(t, f.tree(t, true))
		f.drv.arm(-1, false)
		// A reference to nothing, looked at when the claim is committed.
		for _, q := range []string{
			`CREATE TABLE no_parent (id INTEGER PRIMARY KEY)`,
			`CREATE TABLE no_commit (id INTEGER REFERENCES no_parent(id) DEFERRABLE INITIALLY DEFERRED)`,
			`CREATE TRIGGER no_claim AFTER UPDATE ON pending_ops WHEN NEW.status='running' BEGIN INSERT INTO no_commit VALUES (1); END`,
		} {
			_, err := f.db.Exec(q)
			require.NoError(t, err)
		}
		f.boot(t)
		f.run()
		time.Sleep(500 * time.Millisecond)
		require.Equal(t, ops.StatusPending, f.status(t, id), "the claim did not fail: the test does not show what it is for")
		_, err := f.db.Exec(`DROP TRIGGER no_claim`)
		require.NoError(t, err)
		end := statusWithin(t, f.svc, id, opswait.Budget)
		require.Equal(t, ops.StatusOK, end.Status, end.Error)
		assert.Empty(t, f.tree(t, false), "the delete was undone")
	})
}
