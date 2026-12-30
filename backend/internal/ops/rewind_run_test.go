package ops_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/testutil/opswait"
)

// steppedRewind gets to file done and waits there.
type steppedRewind struct {
	done    int
	stepped chan struct{}
}

func (w steppedRewind) RunRewind(ctx context.Context, run *ops.RewindRun) (ops.RewindCounts, error) {
	c := ops.RewindCounts{Total: 9, Done: w.done}
	run.Step(ctx, c)
	w.stepped <- struct{}{}
	<-ctx.Done()
	return c, ctx.Err()
}

func (steppedRewind) RewindEnded(context.Context, int64, string, error) {}

// A rewind that gets further than before is not one the server dies under
// without advancing, however soon it dies after: it is known before the lease
// is next renewed. One that stands where it stood counts on.
func TestLease_ARewindThatAdvancesIsNotHeld(t *testing.T) {
	for name, tc := range map[string]struct{ done, crashes int }{
		"further":   {done: 3, crashes: 0},
		"no nearer": {done: 2, crashes: ops.MaxUncleanStops - 1},
	} {
		t.Run(name, func(t *testing.T) {
			onRestart(t, func(t *testing.T, f *restartFixture) {
				ctx := context.Background()
				w := steppedRewind{done: tc.done, stepped: make(chan struct{}, 4)}
				f.setup = func(s *ops.Service) { s.SetRewinder(w) }
				f.boot(t)
				// The row is another server's before SubmitRewind starts the job:
				// written after it, the job's own goroutine may have taken it.
				op, err := f.svc.SubmitRewind(ctx, ops.OpRewind, f.st.ID, "/", 9, func(id int64) error {
					return f.svc.Held(ctx, id, "dead.1", -time.Minute, ops.MaxUncleanStops-2, 2)
				})
				require.NoError(t, err)
				if over := f.svc.RewindOver(op.ID); over != nil {
					<-over // it found the row taken
				}
				f.run()
				defer f.stop()
				select {
				case <-w.stepped:
				case <-time.After(opswait.Budget):
					t.Fatal("it never went on")
				}
				var crashes int
				require.NoError(t, f.db.QueryRowContext(ctx, `SELECT crashes FROM pending_ops`).Scan(&crashes))
				require.Equal(t, tc.crashes, crashes)
			})
		})
	}
}
