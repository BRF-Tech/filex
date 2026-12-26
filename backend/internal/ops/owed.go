package ops

// No row says "running" with nobody running it.
//
// A job's row changes hands with single writes: the claim, the put-back, the
// end. Each can fail while the server lives on (a locked database, a lost
// connection), and a row left `running` by one was nobody's until the next
// start requeued it. So a write that must land is owed: it is kept, and tried
// again each time a lane looks for work, which is every few seconds, until it
// lands or the server stops (then the row is taken up as any job whose server
// is gone: lease.go).

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"
)

// lockedWrite is how long a write made under claimMu may take, all the owed
// ones of a round together. Every Cancel and every lane's claim waits for that
// lock, and so does the stopping server: a database that does not answer must
// not hold them. A write it cuts off is owed, and tried again.
const lockedWrite = 3 * time.Second

// owe keeps a write to id's row for retryOwed. Under claimMu.
func (s *Service) owe(id int64, write func(context.Context) error) {
	if s.owed == nil {
		s.owed = map[int64]func(context.Context) error{}
	}
	s.owed[id] = write
}

// retryOwed tries every write owed. One that lands may have given a lane
// something to do, so all of them look again.
func (s *Service) retryOwed(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	defer s.tellEnded(ctx)
	s.claimMu.Lock()
	landed := false
	bound, done := context.WithTimeout(ctx, lockedWrite)
	defer done()
	for id, write := range s.owed {
		if bound.Err() != nil {
			break
		}
		if write(bound) == nil {
			delete(s.owed, id)
			landed = true
		}
	}
	s.claimMu.Unlock()
	if landed {
		s.poke()
		s.pokeArchive()
		s.pokeFinishing()
		s.pokeTransfer()
	}
}

// settle writes how op ended: set is the SET list, args its values. A
// write that fails is owed. The row is released with it: a version without the
// lease (0.74) that runs the row again leaves its owner there, and it would read
// as one whose server is gone (lapsed).
func (s *Service) settle(op *Op, set string, args ...any) { s.settleThen(op, nil, set, args...) }

// settleThen is settle with what may be done only once the end is on the row
// (then): it runs after the write that lands, the first or an owed one, and
// not at all when the row was no longer this job's to end.
func (s *Service) settleThen(op *Op, then func(context.Context), set string, args ...any) {
	write := func(ctx context.Context) error {
		n, err := s.writeWorking(ctx, op, set+released, args...)
		if err == nil && n > 0 && then != nil {
			then(ctx)
		}
		if err == nil {
			s.quit(op.hold)
		}
		return err
	}
	err := write(context.Background())
	if err == nil {
		return
	}
	slog.Warn("ops: write a job's outcome; it is tried again", slog.Int64("op", op.ID), slog.String("err", err.Error()))
	s.claimMu.Lock()
	defer s.claimMu.Unlock()
	s.owe(op.ID, write)
}

// writeWorking changes op's row if it is still this claim's and at work, and
// says how many rows that was.
//
// ⚠⚠ The status and the claim (lease.go) are named in every such write, the first one too. A server that
// is being replaced ends its jobs while the new one runs (a rolling update):
// the new one had taken the row up and ended it, and the old one's write then
// put an ended job back in the queue, which copied the item a second time or
// deleted the file put at its name since. The same goes for a write the
// database took and whose answer was lost.
func (s *Service) writeWorking(ctx context.Context, op *Op, set string, args ...any) (int64, error) {
	args = append(slices.Clone(args), op.ID, op.hold.key())
	res, err := s.db.ExecContext(ctx, s.q(`UPDATE pending_ops SET `+set+` WHERE id=? AND owner=? AND status IN ('running','pausing','cancelling')`), args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// unreadRow is a row a lane has claimed and could not read back.
type unreadRow struct {
	tries int
	since time.Time
}

// A row is failed as unreadable after this many tries, no sooner than this
// long after the first: the database had answered the claim each time.
const (
	unreadTries         = 3
	defaultReadPatience = 30 * time.Second
)

// unreadable puts op's row, claimed and not readable, back in the queue - or
// ends it as failed once it has had its tries. Kept in the queue for good it
// would be claimed first at every round, and hold back every later job on its
// paths.
func (s *Service) unreadable(ctx context.Context, op *Op, cause error) {
	s.claimMu.Lock()
	u := s.unread[op.ID]
	if u.tries == 0 {
		u.since = time.Now()
	}
	u.tries++
	patience := s.readPatience
	if patience <= 0 {
		patience = defaultReadPatience
	}
	over := !s.claimed[op.ID] && u.tries >= unreadTries && time.Since(u.since) >= patience
	if !over {
		if s.unread == nil {
			s.unread = map[int64]unreadRow{}
		}
		s.unread[op.ID] = u
		s.putBackLocked(ctx, op)
		s.claimMu.Unlock()
		slog.Warn("ops: a claimed job's row cannot be read; it is tried again", slog.Int64("op", op.ID), slog.Int("tries", u.tries), slog.String("err", cause.Error()))
		return
	}
	delete(s.unread, op.ID)
	delete(s.claimed, op.ID)
	s.claimMu.Unlock()
	slog.Error("ops: a job's row cannot be read; the job is failed", slog.Int64("op", op.ID), slog.String("err", cause.Error()))
	s.fail(ctx, op, fmt.Sprintf("the queue could not read this job back from the database: %v", cause))
	s.dropCancelled(op.ID)
}

// failureText is encodeFailure for the end of a job: when no item of this run
// failed, the reason is the one an earlier run kept (noteFailure).
func (s *Service) failureText(ctx context.Context, op *Op, err error, tail string) string {
	if err == nil && tail == "" {
		if kept, gerr := s.itemStep(context.WithoutCancel(ctx), op, failureKey); gerr == nil && kept != "" {
			return kept
		}
	}
	return encodeFailure(err, tail)
}
