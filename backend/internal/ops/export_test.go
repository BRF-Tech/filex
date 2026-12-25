package ops

import (
	"context"
	"strconv"
	"time"
)

// Life is the context the background runs live in, which Stop ends.
func (s *Service) Life() context.Context { return s.lifeCtx() }

// WithHandle is ctx as a job sees it, and the Cancel of that job.
func WithHandle(ctx context.Context) (context.Context, func()) {
	job, end := context.WithCancelCause(ctx)
	ch := newCancelHandle(end)
	return context.WithValue(job, handleKey{}, ch), ch.cancel
}

// SetTurnFor shortens how long a job put back for a judgement keeps its
// storage's scan back (turnFor), for the tests that watch the announcement run
// out; the returned func puts it back.
func SetTurnFor(d time.Duration) (restore func()) {
	was := turnFor.Swap(int64(d))
	return func() { turnFor.Store(was) }
}

// SetClaimHook runs fn each time a lane has claimed a row, before the lane
// does anything with it (claimHook), for the tests that cancel a job in that
// instant (#282); the returned func takes it away.
func SetClaimHook(fn func(id int64)) (restore func()) {
	claimHook.Store(&fn)
	return func() { claimHook.Store(nil) }
}

// SetStopHook runs fn when a job the stopping server cut off is about to be put
// back or left (stopHook); the returned func takes it away.
func SetStopHook(fn func(id int64)) (restore func()) {
	stopHook.Store(&fn)
	return func() { stopHook.Store(nil) }
}

// Poke wakes the main worker for a round, as a job submitted does.
func (s *Service) Poke() { s.poke() }

// TransferSteps counts the journal steps job id keeps (op_transfer_steps).
func (s *Service) TransferSteps(ctx context.Context, id int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, s.q(`SELECT COUNT(*) FROM op_transfer_steps WHERE op_id=?`), id).Scan(&n)
	return n, err
}

// AgeFinished moves every finished row's finish back by `by` (SQLite), for
// the tests of PruneFinished.
func (s *Service) AgeFinished(ctx context.Context, by time.Duration) error {
	_, err := s.db.ExecContext(ctx, `UPDATE pending_ops SET finished_at=datetime(finished_at, '-`+strconv.FormatInt(int64(by/time.Second), 10)+` seconds') WHERE finished_at IS NOT NULL`)
	return err
}

// SetReadPatience shortens how long a row that cannot be read is tried.
func (s *Service) SetReadPatience(d time.Duration) { s.readPatience = d }
