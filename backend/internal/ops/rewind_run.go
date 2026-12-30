package ops

// "Go back to an earlier moment" as two ops jobs (internal/rewind does the
// work, through Rewinder): the preview, which reads what happened since and
// changes nothing, and the run, which changes the files.
//
// Each runs in a goroutine of its own (background.go), as an import does: the
// run of a large folder lasts hours, and the queue's single worker would hold
// every rename and delete for that long. A server that goes away leaves the
// row to be taken up again (lease.go), and the rewind goes on from its items.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

const (
	OpRewind        = "rewind"
	OpRewindPreview = "rewind-preview"
)

// RewindCounts is how far a rewind's job is, in files. Done is every file
// settled, Failed and Skipped the ones among them that were not put back.
type RewindCounts struct{ Total, Done, Failed, Skipped int }

// RewindRun is how a running job says where it stands.
type RewindRun struct {
	OpID, ActorID int64
	Preview       bool

	op   *Op
	s    *Service
	gate *progressGate
}

// Step writes the counts so far, at most once a second.
func (r *RewindRun) Step(ctx context.Context, c RewindCounts) {
	r.op.hold.mark.Store(int64(c.Done))
	r.gate.maybe(func() { r.s.writeRewindCounts(ctx, r.op, c) })
}

// Rewinder does the work behind the two kinds.
type Rewinder interface {
	RunRewind(ctx context.Context, run *RewindRun) (RewindCounts, error)
	// RewindEnded is told the row's final status, once it is written.
	RewindEnded(ctx context.Context, opID int64, status string, err error)
}

type rewindLane struct {
	rewinder Rewinder
	runs     sync.Map // op id -> chan struct{}, closed when the run ends
}

func isRewind(kind string) bool { return kind == OpRewind || kind == OpRewindPreview }

// SetRewinder wires the work. Without it SubmitRewind refuses. Call before Run.
func (s *Service) SetRewinder(r Rewinder) { s.rewinds.rewinder = r }

// SubmitRewind starts a job for the folder dir of a storage. bind is told the
// row's id before it can start.
func (s *Service) SubmitRewind(ctx context.Context, kind string, storageID int64, dir string, total int, bind func(opID int64) error) (*Op, error) {
	if s.rewinds.rewinder == nil {
		return nil, errors.New("ops: no rewinder wired")
	}
	srcJSON, _ := json.Marshal([]string{dir})
	id, err := s.insertOp(ctx, "", kind, storageID, storageID, string(srcJSON), dir, total)
	if err != nil {
		return nil, fmt.Errorf("ops: insert: %w", err)
	}
	if err := bind(id); err != nil {
		_, _ = s.db.ExecContext(context.WithoutCancel(ctx), s.q(`DELETE FROM pending_ops WHERE id=?`), id)
		return nil, err
	}
	op, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	s.startRewind(op)
	return op, nil
}

// RewindOver is closed when the run behind op id has ended, or nil when this
// process is not running it.
func (s *Service) RewindOver(id int64) <-chan struct{} { return doneOf(&s.rewinds.runs, id) }

func (s *Service) startRewind(op *Op) { s.startOwnRun(&s.rewinds.runs, op, s.runRewind) }

// writeRewindCounts also says when the job has got further than any run before
// it. ⚠ Not left to the lease's next renewal (renew): a server that dies sooner
// than that, again and again, had its job put on hold for not advancing.
func (s *Service) writeRewindCounts(ctx context.Context, op *Op, c RewindCounts) {
	s.note(context.WithoutCancel(ctx), op, `total=?, done=?, failed=?, skipped=?, `+markedAt,
		c.Total, c.Done, c.Failed, c.Skipped, c.Done, c.Done, c.Done)
}

func (s *Service) runRewind(ctx, life context.Context, op *Op, ch *cancelHandle) {
	wctx := context.WithoutCancel(ctx)
	if !s.claimOwn(wctx, op, ch) {
		return // cancelled before it started (Cancel wrote the row), or another server's now
	}
	run := &RewindRun{OpID: op.ID, Preview: op.Kind == OpRewindPreview, op: op, s: s,
		gate: &progressGate{every: time.Second, now: time.Now}}
	var (
		counts RewindCounts
		err    error
	)
	if why := s.tenantRefusal(ctx, op); why != "" {
		err = errors.New(why)
	} else {
		if op.ActorID != nil {
			run.ActorID = *op.ActorID
			ctx = quotastore.WithActor(ctx, run.ActorID)
		}
		counts, err = s.rewinds.rewinder.RunRewind(s.withSource(ctx, op.ID), run)
	}
	if err != nil && (life.Err() != nil || op.hold.isLost()) && s.leave(op.ID, ch) {
		// The server is stopping: the next start goes on from the items.
		s.writeRewindCounts(wctx, op, counts)
		return
	}
	status, msg := StatusOK, ""
	switch {
	case ch.cancelled.Load():
		status, err = StatusCancelled, nil
	case err != nil:
		status, msg = StatusFailed, encodeFailure(err, "")
	case counts.Failed > 0:
		status = StatusPartial
	}
	slog.Info("rewind: job finished", slog.Int64("op", op.ID), slog.String("kind", op.Kind), slog.String("status", status),
		slog.Int("files", counts.Done), slog.Int("failed", counts.Failed), slog.Int("skipped", counts.Skipped))
	s.settleThen(op, func(ctx context.Context) {
		s.rewinds.rewinder.RewindEnded(ctx, op.ID, status, err)
	}, `status=?, error=?, total=?, done=?, failed=?, skipped=?, finished_at=CURRENT_TIMESTAMP`,
		status, msg, counts.Total, counts.Done, counts.Failed, counts.Skipped)
}

// resumeRewinds starts every job a previous process left behind.
func (s *Service) resumeRewinds(ctx context.Context) {
	if s.rewinds.rewinder != nil {
		s.resumeKind(ctx, OpRewindPreview, "rewind preview", s.startRewind)
		s.resumeKind(ctx, OpRewind, "rewind", s.startRewind)
	}
}

// SayRewind is where a rewind's job stands, in lang.
func SayRewind(lang string, op *Op) string {
	if op == nil {
		return ""
	}
	if op.Kind == OpRewindPreview {
		switch op.Status {
		case StatusPending, StatusRunning, StatusCancelling:
			return srvtext.Text(lang, "server.rewind.preparing", nil)
		case StatusOK, StatusPartial:
			return srvtext.Text(lang, "server.rewind.ready", nil)
		}
		return ""
	}
	back := max(op.Done-op.Failed-op.Skipped, 0)
	vars := srvtext.Vars{
		"done":  srvtext.Number(lang, int64(op.Done)),
		"total": srvtext.Number(lang, int64(op.Total)),
		"count": srvtext.Number(lang, int64(back)),
		"left":  srvtext.Number(lang, int64(op.Failed+op.Skipped)),
	}
	switch op.Status {
	case StatusPending, StatusRunning, StatusCancelling:
		return srvtext.Text(lang, "server.rewind.running", vars)
	case StatusCancelled:
		return srvtext.Text(lang, "server.rewind.stopped", vars)
	case StatusFailed:
		return srvtext.Text(lang, "server.rewind.broken", vars)
	}
	if op.Failed+op.Skipped > 0 {
		return srvtext.Text(lang, "server.rewind.partly", vars)
	}
	return srvtext.Text(lang, "server.rewind.done", vars)
}
