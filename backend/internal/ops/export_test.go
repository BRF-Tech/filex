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

// BoundSource is boundSource, for a test outside the package.
var BoundSource = boundSource

// Held makes id's row one at work by the claim named owner, heard from until
// left from now (in the past when negative, and begun before that), after
// `crashes` unclean stops.
func (s *Service) Held(ctx context.Context, id int64, owner string, left time.Duration, crashes, furthest int) error {
	since, until := `CURRENT_TIMESTAMP`, s.ahead(left)
	if left <= 0 {
		since, until = s.cutoff(time.Minute-left), s.cutoff(-left)
	}
	_, err := s.db.ExecContext(ctx, s.q(`UPDATE pending_ops SET status='running', started_at=`+since+`, owner=?, lease_until=`+until+`, crashes=?, furthest=? WHERE id=?`), owner, crashes, furthest, id)
	return err
}

// Lapse makes the lease of id's row one that ran out since the row was begun, its
// owner unchanged.
func (s *Service) Lapse(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, s.q(`UPDATE pending_ops SET started_at=`+s.cutoff(2*time.Minute)+`, lease_until=`+s.cutoff(time.Minute)+` WHERE id=?`), id)
	return err
}

// LookForGone is one round of a running queue's search for jobs whose server is
// gone (runReclaimer, every few seconds).
func (s *Service) LookForGone(ctx context.Context) { _ = s.takeUp(ctx, s.lapsed()) }

// GiveUp ends the claim named token of id's row as a stopping server does.
func (s *Service) GiveUp(id int64, token string) {
	s.letGo(&hold{id: id, token: token, gone: make(chan struct{})})
}

// WorkedOnByOld makes id's row one a server of a version before the lease took
// ago ago: running, its owner the one that was there. since leaves what an
// earlier lease said.
func (s *Service) WorkedOnByOld(ctx context.Context, id int64, ago time.Duration, owner string, since bool) error {
	set := `status='running', owner=?, started_at=` + s.cutoff(ago)
	if since {
		set += `, lease_until=` + s.cutoff(ago+time.Minute)
	} else {
		set += `, lease_until=NULL`
	}
	_, err := s.db.ExecContext(ctx, s.q(`UPDATE pending_ops SET `+set+` WHERE id=?`), owner, id)
	return err
}

// Twin is one more server on s's database, for what it is asked while s works.
func (s *Service) Twin() *Service { return NewForDialect(s.db, s.dialect, s.storageResolver) }

// ActiveTrashEmpty is the empty a new request joins.
func (s *Service) ActiveTrashEmpty(ctx context.Context, key string) (*Op, error) {
	return s.activeTrashEmpty(ctx, key)
}

// Leased reports whether id's row names a lease.
func (s *Service) Leased(ctx context.Context, id int64) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, s.q(`SELECT COUNT(*) FROM pending_ops WHERE id=? AND lease_until IS NOT NULL`), id).Scan(&n)
	return n > 0, err
}

// RowLease is what id's row says of its claim.
type RowLease struct {
	Status, Owner     string
	Crashes, Furthest int
}

func (s *Service) RowLease(ctx context.Context, id int64) (r RowLease, err error) {
	err = s.db.QueryRowContext(ctx, s.q(`SELECT status, owner, crashes, furthest FROM pending_ops WHERE id=?`), id).
		Scan(&r.Status, &r.Owner, &r.Crashes, &r.Furthest)
	return r, err
}

// SetPickWait shortens how long PickName waits for a name somebody else has;
// the returned func puts it back.
func SetPickWait(d time.Duration) (restore func()) {
	was := PickWait
	PickWait = d
	return func() { PickWait = was }
}
