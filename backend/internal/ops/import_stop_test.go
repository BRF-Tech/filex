package ops_test

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil/opswait"
)

// waitingImport is an import that goes on until its context ends.
type waitingImport struct {
	entered chan int64

	mu    sync.Mutex
	ended []string
}

func (w *waitingImport) RunImport(ctx context.Context, run *ops.ImportRun) (ops.ImportCounts, error) {
	w.entered <- run.OpID
	<-ctx.Done()
	return ops.ImportCounts{Done: 3, Skipped: 1}, ctx.Err()
}

func (w *waitingImport) Lane(context.Context, *ops.Op) string { return "one" }
func (w *waitingImport) Sweep(context.Context)                {}

func (w *waitingImport) ImportEnded(_ context.Context, _ int64, status string, _ ops.ImportCounts, _ error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ended = append(w.ended, status)
}

func (w *waitingImport) told() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.ended...)
}

func submitImport(t *testing.T, f *restartFixture) int64 {
	t.Helper()
	op, err := f.svc.SubmitImport(context.Background(), "somewhere", f.st.ID, "to/", func(int64) error { return nil })
	require.NoError(t, err)
	return op.ID
}

// The server's stop leaves an import for the next start; a Cancel that comes
// while it stops is kept, and is told once.
func TestImport_ACancelDuringTheStopIsKept(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		name := "stop"
		if cancelled {
			name = "cancel during the stop"
		}
		t.Run(name, func(t *testing.T) {
			onRestart(t, func(t *testing.T, f *restartFixture) {
				w := &waitingImport{entered: make(chan int64, 4)}
				f.setup = func(s *ops.Service) { s.SetImporter(w) }
				f.boot(t)
				f.run()
				id := submitImport(t, f)
				require.Equal(t, id, <-w.entered)
				if cancelled {
					said := false
					restore := ops.SetStopHook(func(id int64) { said, _ = f.svc.Cancel(context.Background(), id) })
					f.stop()
					restore()
					require.True(t, said)
					assert.Equal(t, ops.StatusCancelled, f.status(t, id))
					assert.Equal(t, []string{ops.StatusCancelled}, w.told())
					return
				}
				f.stop()
				assert.Equal(t, ops.StatusRunning, f.status(t, id))
				assert.Empty(t, w.told(), "a stop is not an end")
				f.boot(t)
				f.run()
				assert.Equal(t, id, <-w.entered, "the next start carries it on")
			})
		})
	}
}

// An import cancelled while it waits for its turn never ran, and is told once.
func TestImport_CancelledWhileItWaits(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		w := &waitingImport{entered: make(chan int64, 4)}
		f.setup = func(s *ops.Service) { s.SetImporter(w) }
		f.boot(t)
		f.run()
		first := submitImport(t, f)
		require.Equal(t, first, <-w.entered)
		second := submitImport(t, f)
		done := f.svc.ImportDone(second)
		ok, err := f.svc.Cancel(context.Background(), second)
		require.NoError(t, err)
		require.True(t, ok)
		if done != nil {
			<-done
		}
		assert.Equal(t, ops.StatusCancelled, f.status(t, second))
		assert.Equal(t, []string{ops.StatusCancelled}, w.told())
		assert.Empty(t, w.entered)
	})
}

// importServer is one more server on f's database that imports with w, running
// until the test ends.
func (f *restartFixture) importServer(t *testing.T, w ops.Importer) *ops.Service {
	t.Helper()
	s := ops.NewForDialect(f.db, f.dialect, func(int64) (storage.Driver, error) { return f.as, nil })
	s.SetLease(3 * time.Second)
	s.SetImporter(w)
	require.NoError(t, s.Migrate(context.Background()))
	run, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); s.Stop() })
	go s.Run(run)
	return s
}

// An import at work is its server's: another one that runs beside it, for
// longer than a lease lasts unheard of, does not start it a second time.
func TestLease_TwoServersRunAnImportOnce(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		w := &waitingImport{entered: make(chan int64, 4)}
		a := f.importServer(t, w)
		op, err := a.SubmitImport(context.Background(), "somewhere", f.st.ID, "to/", func(int64) error { return nil })
		require.NoError(t, err)
		require.Equal(t, op.ID, <-w.entered)
		b := f.importServer(t, w)
		time.Sleep(8 * time.Second)
		assert.Empty(t, w.entered, "the import was run a second time")
		row := rowLease(t, b, op.ID)
		assert.Equal(t, ops.StatusRunning, row.Status)
		assert.NotEmpty(t, row.Owner, "the row of an import at work names its claim")
	})
}

// An import whose server died goes on in one that lives, without a start.
func TestLease_ADeadServersImportGoesOn(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		w := &waitingImport{entered: make(chan int64, 4)}
		// f.svc never runs: the row is there before any server that would.
		id := f.submit(t, ops.OpPluginAction, []string{"somewhere"}, "to/")
		_, err := f.db.ExecContext(context.Background(), `UPDATE pending_ops SET kind='`+ops.OpImport+`' WHERE id=`+strconv.FormatInt(id, 10))
		require.NoError(t, err)
		require.NoError(t, f.svc.Held(context.Background(), id, "dead.1", 4*time.Second, 0, 0))
		f.importServer(t, w)
		select {
		case got := <-w.entered:
			assert.Equal(t, id, got)
		case <-time.After(opswait.Budget):
			t.Fatal("the import of a dead server never went on")
		}
	})
}

// sweptImport says when it was asked to sweep: a start asks once it has read the
// imports that wait.
type sweptImport struct {
	*waitingImport
	swept chan struct{}
}

func (w sweptImport) Sweep(context.Context) { w.swept <- struct{}{} }

// leftImport is an import whose server has stopped, and the next one booted but
// not running yet.
func (f *restartFixture) leftImport(t *testing.T, w ops.Importer, entered <-chan int64) int64 {
	t.Helper()
	f.setup = func(s *ops.Service) { s.SetImporter(w) }
	f.boot(t)
	f.run()
	id := submitImport(t, f)
	require.Equal(t, id, <-entered)
	f.stop()
	f.boot(t)
	return id
}

// An import the server died under five times in a row ends, as its own button
// starts it again. On hold it was said to be finished, and could be started a
// second time beside the one that waited.
func TestLease_AnImportTheServerDiesUnderEnds(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		ctx := context.Background()
		w := &waitingImport{entered: make(chan int64, 4)}
		id := f.leftImport(t, w, w.entered)
		require.NoError(t, f.svc.Held(ctx, id, "dead.1", -time.Minute, ops.MaxUncleanStops-1, 0))
		f.run()
		defer f.stop()
		end := statusWithin(t, f.svc, id, opswait.Budget)
		require.Equal(t, ops.StatusFailed, end.Status)
		require.Equal(t, ops.HeldCode, end.ErrorCode)
		assert.Contains(t, ops.SayImport("en", end), "Stopped before the end")
		assert.Contains(t, ops.SayImport("tr", end), "durdu")
		require.Eventually(t, func() bool { return len(w.told()) > 0 }, opswait.Budget, 10*time.Millisecond)
		assert.Equal(t, []string{ops.StatusFailed}, w.told())
		assert.Empty(t, w.entered, "it was started a sixth time")
	})
}

// A server whose database does not answer when it starts goes on with the
// imports that waited once it does.
func TestImport_GoesOnAfterAStartThatCouldNotReadTheQueue(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		w := sweptImport{&waitingImport{entered: make(chan int64, 4)}, make(chan struct{}, 4)}
		id := f.leftImport(t, w, w.entered)
		<-w.swept // the first server's
		for _, q := range []string{
			`UPDATE pending_ops SET status='pending', started_at=NULL, owner='', lease_until=NULL`,
			`ALTER TABLE pending_ops RENAME TO pending_ops_away`,
		} {
			_, err := f.db.Exec(q)
			require.NoError(t, err)
		}
		f.run()
		defer f.stop()
		<-w.swept
		_, err := f.db.Exec(`ALTER TABLE pending_ops_away RENAME TO pending_ops`)
		require.NoError(t, err)
		select {
		case got := <-w.entered:
			require.Equal(t, id, got)
		case <-time.After(opswait.Budget):
			t.Fatal("the import waits for ever")
		}
	})
}
