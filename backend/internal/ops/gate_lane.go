package ops

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/rowgate"
)

// The queue and the row gate (internal/rowgate, sec055).
//
// The main worker runs every tenant's copies, moves, deletes and upload
// commits one job at a time, and the finishing lane every rename, restore and
// purge. A job that moves, deletes, renames or restores holds its storage's
// row gate; while a storage judgement (a directory of a scan, a batch of the
// tombstone pass, a folder of the lazy catalogue) holds that gate, the job
// would wait - and every other storage's jobs, and every other tenant's, with
// it. So a lane asks first (rowgate.Judged): a job whose storage is being
// judged right now goes back to the queue as it was, the lane leaves that
// storage's later jobs where they are for the round (one storage's jobs keep
// their order), and the other storages' run.
//
// ⚠⚠ The job put back is announced to the gate and its lane is woken (issue
// #127). Up to 0.57.4 it was tried again at the lane's next round only - its
// 5 s ticker, or the next job submitted - and a scan holds the gate for one
// directory, lets go of it and takes it again microseconds later for the
// next: every try met a judgement, and on a local storage of tens of
// thousands of entries a delete sat "Queued" for the scan's whole run, minutes,
// then ran two seconds after it. Now (awaitTurn) the job announces itself
// (rowgate.Want), so the scan finishes the directory or batch in hand and takes
// no next one; the lane is woken the moment the judgement lets go
// (rowgate.Await, then the lane's poke) and runs the job, which ends the
// announcement once it holds the gate (endTurn). The announcement lasts
// turnFor at most: a job its lane does not reach in time (busy with another
// storage's long job, or cancelled meanwhile) holds the scan back no longer
// than that. While it waits the row says why (WaitReason, in the reader's
// words in WaitText): the tray shows that instead of a bare "Queued".
//
// A judgement that takes the gate between that question and the job's own
// rowgate.Move costs the job one judgement's wait, and only that: a change
// never waits behind a judgement that is merely waiting, and no new judgement
// starts while a change waits (rowgate).

// errSourceJudged: a cross-storage move found a judgement holding its source
// storage's row gate before a byte travelled (crossTransfer). Not a failure:
// execute puts the row back from that item on (putBackFrom).
var errSourceJudged = errors.New("ops: the source storage is being judged; the move waits for its turn")

// putBackFrom returns a running row to the queue with the items from i on
// (the ones before it are done, and their counts stay on the row), and
// reports whether it did. The row reads as begun when it is claimed again.
// A row that could not be put back is the caller's to run on.
func (s *Service) putBackFrom(ctx context.Context, op *Op, i int) bool {
	rest, err := json.Marshal(op.Sources[i:])
	if err != nil {
		return false
	}
	// One step with Cancel's look at the handle (returnStopped).
	s.claimMu.Lock()
	defer s.claimMu.Unlock()
	if v, ok := s.cancels.Load(op.ID); ok && v.(*cancelHandle).cancelled.Load() {
		return false
	}
	res, err := s.db.ExecContext(context.WithoutCancel(ctx), s.q(
		`UPDATE pending_ops SET status=?, sources_json=?, done=?, failed=?`+progressed+released+` WHERE id=? AND owner=? AND status=?`),
		StatusPending, string(rest), op.Done, op.Failed, op.ID, op.hold.key(), StatusRunning)
	if err != nil {
		slog.Warn("ops: put a job back for its storage's row gate", slog.Int64("op", op.ID), slog.String("err", err.Error()))
		return false
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false
	}
	op.putBack = true
	s.quit(op.hold)
	s.cancels.Delete(op.ID)
	slog.Debug("ops: a storage judgement holds the source's row gate; the job's remaining items wait for their turn",
		slog.Int64("op", op.ID), slog.Int64("storage", op.StorageID), slog.Int("left", len(op.Sources)-i))
	return true
}

// takesGate is a kind whose job holds its storage's row gate.
func takesGate(op *Op) bool {
	switch op.Kind {
	case OpMove, OpDelete, OpRename, OpRenameBatch, OpRestore:
		return true
	}
	return false
}

// waitsForAJudgement reports whether op would wait for a judgement holding
// its storage's row gate if it ran now.
func waitsForAJudgement(op *Op) bool {
	return op != nil && takesGate(op) && rowgate.Judged(op.StorageID)
}

// putBack returns a claimed job to the queue as it was before the claim: it
// is waiting again, and a job claimed for the first time does not read as
// begun (claimWhere's resumed). It reports whether it did: a job a Cancel
// came for while it was claimed is ended instead (endClaimed).
//
// ⚠ A write that fails is owed (owe), and the job stays claimed meanwhile, so
// a Cancel still reaches it. Up to 0.74.1 it was logged and forgotten: the
// row said "running" until the server was started again.
func (s *Service) putBack(ctx context.Context, op *Op) bool {
	defer s.tellEnded(ctx)
	s.claimMu.Lock()
	defer s.claimMu.Unlock()
	return s.putBackLocked(ctx, op)
}

func (s *Service) putBackLocked(ctx context.Context, op *Op) bool {
	back, err := s.tryPutBack(ctx, op)
	if err != nil {
		slog.Warn("ops: put a claimed job back in the queue; it is tried again", slog.Int64("op", op.ID), slog.String("err", err.Error()))
		if _, ok := s.claimed[op.ID]; !ok {
			s.claimed[op.ID] = false
		}
		s.owe(op.ID, func(ctx context.Context) error {
			_, err := s.tryPutBack(ctx, op)
			return err
		})
	}
	return back
}

// tryPutBack is putBack's one try, under claimMu.
func (s *Service) tryPutBack(ctx context.Context, op *Op) (bool, error) {
	ctx = context.WithoutCancel(ctx)
	// A Cancel came for it, here (claimed) or in another server: a delete that has
	// items to put back waits for the run that does.
	//
	// ⚠ Asked first when none came here: the row may be waiting already (a claim
	// whose commit failed, a put-back whose answer was lost), and putBackFirst
	// takes a waiting delete for a cancelled one.
	cancelled := s.claimed[op.ID]
	if !cancelled {
		var n int
		if err := s.db.QueryRowContext(ctx, s.q(`SELECT COUNT(*) FROM pending_ops WHERE id=? AND owner=? AND status='cancelling'`), op.ID, op.hold.key()).Scan(&n); err != nil {
			return false, err
		}
		cancelled = n > 0
	}
	if cancelled {
		waits, err := s.putBackFirst(ctx, op.ID, "", nil, `owner=? AND status IN ('running','cancelling')`, op.hold.key())
		if waits {
			s.quit(op.hold)
			delete(s.claimed, op.ID)
			op.Status = StatusPending
		}
		if waits || err != nil {
			return waits, err
		}
	}
	if s.claimed[op.ID] {
		if _, err := s.db.ExecContext(ctx, s.q(
			`UPDATE pending_ops SET status=?, finished_at=CURRENT_TIMESTAMP`+released+` WHERE id=? AND owner=? AND status=?`),
			StatusCancelled, op.ID, op.hold.key(), StatusRunning); err != nil {
			return false, err
		}
		s.quit(op.hold)
		delete(s.claimed, op.ID)
		s.untold = append(s.untold, op.ID)
		op.Status = StatusCancelled
		s.dropCancelled(op.ID)
		return false, nil
	}
	set := `status=?, started_at=NULL`
	if op.resumed {
		set = `status=?`
	}
	res, err := s.db.ExecContext(ctx, s.q(`UPDATE pending_ops SET `+set+released+` WHERE id=? AND owner=? AND status=?`), StatusPending, op.ID, op.hold.key(), StatusRunning)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if s.isCross(op) {
			// A Pause came for it while it was claimed.
			if _, err = s.db.ExecContext(ctx, s.q(`UPDATE pending_ops SET status='paused'`+released+` WHERE id=? AND owner=? AND status='pausing'`), op.ID, op.hold.key()); err != nil {
				return false, err
			}
		}
		// Or a Cancel, in another server.
		res, err := s.db.ExecContext(ctx, s.q(`UPDATE pending_ops SET status='cancelled', finished_at=CURRENT_TIMESTAMP`+released+` WHERE id=? AND owner=? AND status='cancelling'`), op.ID, op.hold.key())
		if err != nil {
			return false, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			s.untold = append(s.untold, op.ID)
			op.Status = StatusCancelled
			s.dropCancelled(op.ID)
		}
		delete(s.claimed, op.ID)
		s.quit(op.hold)
		return false, nil
	}
	s.quit(op.hold)
	delete(s.claimed, op.ID)
	op.Status = StatusPending
	return true, nil
}

// holdBack puts op back for the judgement holding its storage's gate (putBack)
// and announces it (announce), so wake - its lane's poke - runs it as soon as
// that judgement lets go.
func (s *Service) holdBack(ctx context.Context, op *Op, wake func()) {
	if s.putBack(ctx, op) {
		s.announce(op, wake)
	}
}

// stillJudged is the storages whose put-back jobs of one lane (the finishing
// lane's when finishing, the main worker's otherwise) still wait for a
// judgement holding their gate: the lane leaves those storages' jobs where
// they are for the round, as it does a storage it puts a job back for.
//
// ⚠ Up to 0.57.5 the lane claimed such a job again at every round - its 5 s
// tick, any job submitted - only to put it back: for that moment the tray
// showed the row as running ("Deleting") without the reason it waits (#282).
// Its turn's watcher wakes the lane the moment the judgement lets go
// (announce), so nothing is lost by leaving it.
func (s *Service) stillJudged(finishing bool) []int64 {
	var held []int64
	s.turns.Range(func(_, v any) bool {
		t := v.(*turn)
		if t.finishing == finishing && !slices.Contains(held, t.storageID) && rowgate.Judged(t.storageID) {
			held = append(held, t.storageID)
		}
		return true
	})
	return held
}

// WaitStorageScan is a queued row's WaitReason while a judgement of its
// storage (a scan's directory, a tombstone batch, a lazy folder) holds the row
// gate the job needs: it runs as soon as that judgement lets go.
const WaitStorageScan = "storage_scan"

// turnFor is how long a job put back for a judgement keeps new judgements of
// its storage back (rowgate.Want). The lane is woken the moment the judgement
// in hand lets go and normally runs the job within milliseconds; the bound is
// for a lane that is busy elsewhere. Under the storage sync's GateWait (30 s),
// past which a judgement that stepped back defers the whole scan. Atomic so a
// test can shorten it while another test's lane is still winding down.
var turnFor = func() *atomic.Int64 {
	var d atomic.Int64
	d.Store(int64(rowgate.WantFor))
	return &d
}()

// turn is one put-back job's turn at its storage's gate: end calls off its
// announcement (rowgate.Want) and the watcher that wakes its lane. storageID
// and finishing (the job is the finishing lane's) are what stillJudged reads.
type turn struct {
	end       func()
	storageID int64
	finishing bool
}

// announce tells op's storage gate that op, just put back, wants it
// (rowgate.Want), and wakes op's lane (wake) once the judgement holding the
// gate lets go (rowgate.Await): the job runs before the next judgement starts
// instead of at the lane's next tick. One turn per job: a job put back again
// replaces its turn.
//
// The announcement runs out after turnFor (rowgate.Want's own timer); the
// watcher does not: a judgement that holds the gate longer than that (one
// huge directory) still wakes the lane when it lets go. The watcher ends with
// the turn (endTurn), once it has woken the lane and turnFor has passed, or
// when the service stops - so at most one per job, never past its job. The
// row says why it waits (attachWait) for as long as the turn stands.
//
// The first time a job is put back is said at INFO, once per job: a scan holds
// a gate for a moment many times a minute, and saying every round of it would
// drown the log.
func (s *Service) announce(op *Op, wake func()) {
	if old, ok := s.turns.Load(op.ID); ok {
		old.(*turn).end()
	}
	lasts := time.Duration(turnFor.Load())
	cancelWant := rowgate.Want(op.StorageID, lasts)
	runsOut := time.Now().Add(lasts)
	ctx, stopWatch := context.WithCancel(s.lifeCtx())
	t := &turn{storageID: op.StorageID, finishing: finishesOnceStarted(op.Kind)}
	var once sync.Once
	t.end = func() {
		once.Do(func() {
			cancelWant()
			stopWatch()
		})
	}
	s.turns.Store(op.ID, t)
	if _, again := s.heldSince.LoadOrStore(op.ID, time.Now()); !again {
		slog.Info("ops: a scan of the storage holds its row gate; the job waits for its turn and runs once the scan lets go",
			slog.Int64("op", op.ID), slog.Int64("storage", op.StorageID), slog.String("kind", op.Kind))
	} else {
		slog.Debug("ops: a scan of the storage holds its row gate again; the job waits for its turn",
			slog.Int64("op", op.ID), slog.Int64("storage", op.StorageID), slog.String("kind", op.Kind))
	}
	storageID := op.StorageID
	id := op.ID
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		if rowgate.Await(ctx, storageID) == nil {
			wake()
		}
		left := time.NewTimer(time.Until(runsOut))
		defer left.Stop()
		select {
		case <-ctx.Done():
		case <-left.C:
		}
		if s.turns.CompareAndDelete(id, t) {
			t.end()
			// The job has not run (its run ends the turn first): the lane
			// left its storage alone while the turn stood (stillJudged),
			// so it looks again now - and a judgement taken since puts the
			// job back with a turn of its own.
			wake()
		}
	}()
}

// endTurn ends job id's turn, if it has one: the job holds its storage's gate
// (or its fence) now, has started without needing it, has ended, or was
// cancelled. Its announcement is called off at once, so the scan goes on.
func (s *Service) endTurn(id int64) {
	if v, ok := s.turns.LoadAndDelete(id); ok {
		v.(*turn).end()
	}
}

// forgetHeld drops what job id's turns left behind (heldSince) once the job
// has ended or was cancelled.
func (s *Service) forgetHeld(id int64) {
	s.endTurn(id)
	s.heldSince.Delete(id)
}

// attachWait says on a queued row why it has not started (WaitReason, and
// since when it waits: WaitingSince) while its job waits for its turn at its
// storage's gate. Live, from the worker's memory like the byte counters, never
// stored; the reader's sentence for it is sayRows'.
func (s *Service) attachWait(op *Op) {
	if op == nil || op.Status != StatusPending {
		return
	}
	if _, ok := s.turns.Load(op.ID); !ok {
		return
	}
	op.WaitReason = WaitStorageScan
	if v, ok := s.heldSince.Load(op.ID); ok {
		since := v.(time.Time)
		op.WaitingSince = &since
	}
}

// skipping is a lane's claim condition with the storages put back this round
// left out, as source or as destination.
func skipping(cond string, held []int64) string {
	if len(held) == 0 {
		return cond
	}
	ids := make([]string, len(held))
	for i, id := range held {
		ids[i] = strconv.FormatInt(id, 10)
	}
	in := strings.Join(ids, ",")
	return cond + ` AND storage_id NOT IN (` + in + `) AND COALESCE(dest_storage_id, 0) NOT IN (` + in + `)`
}
