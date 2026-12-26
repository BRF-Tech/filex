package ops

// "Import from another cloud" as an ops job (handlers/imports_run.go does the
// work, through Transfer).
//
// Like "empty the trash now" and "repair thumbnails" it runs in a goroutine of
// its own (background.go): an import of a whole account lasts hours, and the
// queue's single worker would hold every rename and delete for that long. It
// is in the operations centre, it is cancelled the way every op is, and a
// restart does not forget it: the row is requeued at the next boot and the
// importer carries on from its own records.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

// OpImport is an import from another cloud (see the file comment). The row
// names no address and no account of the source: whoever may see the
// destination's operations sees the row.
const OpImport = "import"

// importsAtOnce is how many imports run at the same time, at most one of each
// lane (Importer.Lane); the others wait as queued rows. Each holds a connection
// to somebody else's server and one to the destination for as long as it runs.
const importsAtOnce = 2

// ImportTurn is how long a run keeps its place while another one waits for it.
//
// A place that is wanted is given on once the turn is over, at that moment: a
// large file, or a server that sends it slowly, holds nobody up. The run
// itself is not broken off. It finishes the file in hand beside the others,
// and then waits at the end of the queue (ImportRun.Turn) and goes on from the
// very next file. A run in that state has one connection open for one file,
// and a person has one run at a time, so there are at most as many of them as
// people importing. With nobody waiting a turn has no end.
var ImportTurn = 30 * time.Minute

// ImportRun is how a running import says where it stands.
type ImportRun struct {
	// OpID is the row; ActorID is who asked.
	OpID, ActorID int64

	op   *Op // the row, with the claim this run writes under (lease.go)
	s    *Service
	gate *progressGate
	lp   *liveProgress
	lane string
	turn *importTurn
}

// Turn is asked before each entry: nil at once while the run has its place.
// Where its place was given on (ImportTurn) it waits for another. The error is
// ctx's.
func (r *ImportRun) Turn(ctx context.Context) error {
	if r.s.imports.has(r.turn) {
		return ctx.Err()
	}
	slog.Info("import: waiting for its next turn", slog.Int64("op", r.OpID))
	t := r.s.imports.take(ctx, r.lane)
	if t == nil {
		return ctx.Err()
	}
	r.turn = t
	return nil
}

// Found sets what the import has to go through: files, and their bytes.
func (r *ImportRun) Found(ctx context.Context, files int, bytes int64) {
	r.lp.total.Store(bytes)
	r.s.note(context.WithoutCancel(ctx), r.op, `total=?`, files)
}

// Bytes counts bytes dealt with: read, or known to be here already.
func (r *ImportRun) Bytes(n int64) { r.lp.done.Add(n) }

// Step writes the counts so far, at most once a second.
func (r *ImportRun) Step(ctx context.Context, c ImportCounts) {
	// How far it is: files, beside the bytes the job's lease reads off r.lp.
	r.op.hold.mark.Store(int64(c.Done))
	r.gate.maybe(func() { r.s.writeImportCounts(ctx, r.op, c) })
}

// ImportCounts is what an import has done so far, in files.
type ImportCounts struct {
	// Done is every file settled, whichever way; Failed and Skipped are the
	// ones among them that were not carried: could not be, or left alone.
	Done, Failed, Skipped int
}

// Importer does the work behind an OpImport row. The error is why it stopped
// before it had gone through everything; files that failed are in the counts.
type Importer interface {
	RunImport(ctx context.Context, run *ImportRun) (ImportCounts, error)
	// Lane names whom op's place is counted to: of one lane, one import runs at
	// a time, so that one tenant's people do not hold every place. "" is not
	// counted.
	Lane(ctx context.Context, op *Op) string
	// ImportEnded is told the row's final status, once it is written.
	ImportEnded(ctx context.Context, opID int64, status string, c ImportCounts, err error)
	// Sweep lets go of what nobody has used for long; asked once a day.
	Sweep(ctx context.Context)
}

// importLane is the Service's import half.
type importLane struct {
	importer Importer
	runs     sync.Map // op id -> chan struct{}, closed when the run ends

	mu      sync.Mutex
	running map[string]int // lane -> how many have a place
	placed  []*importTurn  // the runs that have one, the longest first
	waiting []*importTurn  // in the order they asked
	due     *time.Timer    // when the next turn is over, while somebody waits
}

// importTurn is a run's place, or its wait for one; ready is closed when it
// has it.
type importTurn struct {
	lane  string
	ready chan struct{}
	since time.Time // when it got the place
	held  bool      // it still has it (importLane.mu)
}

// take waits for a place in lane; nil when ctx ended first.
func (l *importLane) take(ctx context.Context, lane string) *importTurn {
	t := &importTurn{lane: lane, ready: make(chan struct{})}
	l.mu.Lock()
	l.waiting = append(l.waiting, t)
	l.next()
	l.mu.Unlock()
	select {
	case <-t.ready:
		return t
	case <-ctx.Done():
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if i := slices.Index(l.waiting, t); i >= 0 {
		l.waiting = slices.Delete(l.waiting, i, i+1)
	}
	// It may have been given its place at the same moment.
	l.free(t)
	l.next()
	return nil
}

// leave gives t's place on, if it still has it.
func (l *importLane) leave(t *importTurn) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.free(t)
	l.next()
}

// has: t still has its place.
func (l *importLane) has(t *importTurn) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return t.held
}

func (l *importLane) free(t *importTurn) {
	if !t.held {
		return
	}
	t.held = false
	if l.running[t.lane]--; l.running[t.lane] <= 0 {
		delete(l.running, t.lane)
	}
	l.placed = slices.DeleteFunc(l.placed, func(p *importTurn) bool { return p == t })
}

// next gives the places there are to the first waiting runs that may have
// one: a free one, or the one of a run whose turn is over (ImportTurn).
func (l *importLane) next() {
	if l.running == nil {
		l.running = map[string]int{}
	}
	if l.due != nil {
		l.due.Stop()
		l.due = nil
	}
	now := time.Now()
	l.waiting = slices.DeleteFunc(l.waiting, func(t *importTurn) bool {
		if in := l.inTheWay(t); in != nil {
			if now.Sub(in.since) < ImportTurn {
				return false
			}
			l.free(in)
		}
		t.since, t.held = now, true
		l.running[t.lane]++
		l.placed = append(l.placed, t)
		close(t.ready)
		return true
	})
	if len(l.waiting) == 0 {
		return
	}
	for _, p := range l.placed {
		// One whose turn is over and who still stands here is in nobody's way.
		if left := ImportTurn - now.Sub(p.since); left > 0 {
			l.due = time.AfterFunc(left, func() {
				l.mu.Lock()
				defer l.mu.Unlock()
				l.next()
			})
			return
		}
	}
}

// inTheWay is the run whose place t would have to get, nil when one is free
// for it: its own lane's, or the one that has had its place the longest.
func (l *importLane) inTheWay(t *importTurn) *importTurn {
	if t.lane != "" && l.running[t.lane] > 0 {
		for _, p := range l.placed {
			if p.lane == t.lane {
				return p
			}
		}
	}
	if len(l.placed) >= importsAtOnce {
		return l.placed[0]
	}
	return nil
}

// SetImporter wires the import. Without it SubmitImport refuses. Call before
// Run.
func (s *Service) SetImporter(i Importer) { s.imports.importer = i }

// SubmitImport queues an import into dest on storageID and starts it (or lets
// it wait for its turn). label is what the row names as its source. bind is
// told the row's id before the import can start.
func (s *Service) SubmitImport(ctx context.Context, label string, storageID int64, dest string, bind func(opID int64) error) (*Op, error) {
	if s.imports.importer == nil {
		return nil, errors.New("ops: no importer wired")
	}
	srcJSON, _ := json.Marshal([]string{label})
	id, err := s.insertOp(ctx, "", OpImport, storageID, storageID, string(srcJSON), dest, 0)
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
	s.startImport(op)
	return op, nil
}

// ImportDone is closed when the run behind op id has ended, or nil when this
// process is not running it.
func (s *Service) ImportDone(id int64) <-chan struct{} { return doneOf(&s.imports.runs, id) }

func (s *Service) startImport(op *Op) { s.startOwnRun(&s.imports.runs, op, s.runImport) }

func (s *Service) writeImportCounts(ctx context.Context, op *Op, c ImportCounts) {
	s.note(context.WithoutCancel(ctx), op, `done=?, failed=?, skipped=?`, c.Done, c.Failed, c.Skipped)
}

// runImport is one run, from its turn to its final row.
func (s *Service) runImport(ctx, life context.Context, op *Op, ch *cancelHandle) {
	wctx := context.WithoutCancel(ctx)
	lane := s.imports.importer.Lane(ctx, op)
	turn := s.imports.take(ctx, lane)
	if turn == nil {
		// Cancelled while it waited (Cancel wrote the row, and tellEnded says
		// so), or the server stops: the row stays pending for the next boot.
		return
	}
	run := &ImportRun{OpID: op.ID, op: op, s: s, lane: lane, turn: turn,
		gate: &progressGate{every: time.Second, now: time.Now}, lp: &liveProgress{}}
	defer func() { s.imports.leave(run.turn) }()
	if !s.claimOwn(wctx, op, ch) {
		return // cancelled before it started (Cancel wrote the row), or another server's now
	}
	s.live.Store(op.ID, run.lp)
	defer s.live.Delete(op.ID)

	var (
		counts ImportCounts
		err    error
	)
	if why := s.tenantRefusal(ctx, op); why != "" {
		err = errors.New(why)
	} else {
		if op.ActorID != nil {
			run.ActorID = *op.ActorID
			ctx = quotastore.WithOwner(ctx, run.ActorID)
			ctx = quotastore.WithActor(ctx, run.ActorID)
		}
		counts, err = s.imports.importer.RunImport(s.withSource(ctx, op.ID), run)
	}
	if err != nil && (life.Err() != nil || op.hold.isLost()) && s.leave(op.ID, ch) {
		// The server is stopping. The row stays running - taken up by the
		// next start, where the import carries on.
		s.writeImportCounts(wctx, op, counts)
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
	slog.Info("import finished", slog.Int64("op", op.ID), slog.String("status", status),
		slog.Int("files", counts.Done), slog.Int("failed", counts.Failed), slog.Int("skipped", counts.Skipped))
	s.settleThen(op, func(ctx context.Context) {
		s.imports.importer.ImportEnded(ctx, op.ID, status, counts, err)
	}, `status=?, error=?, done=?, failed=?, skipped=?, finished_at=CURRENT_TIMESTAMP`,
		status, msg, counts.Done, counts.Failed, counts.Skipped)
}

// resumeImports starts every import a previous process left behind (reclaim
// put them back to pending).
func (s *Service) resumeImports(ctx context.Context) {
	if s.imports.importer == nil {
		return
	}
	s.resumeWaitingImports(ctx)
	go func() {
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			s.imports.importer.Sweep(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// resumeWaitingImports is resumeImports without the daily sweep, for a start
// whose rows could not be read at first (runReclaimer).
func (s *Service) resumeWaitingImports(ctx context.Context) {
	if s.imports.importer != nil {
		s.resumeKind(ctx, OpImport, "import", s.startImport)
	}
}

// SayImport is where an import stands, in lang. Which files failed is not
// here: the import's own list names them, to the person it belongs to.
func SayImport(lang string, op *Op) string {
	if op == nil {
		return ""
	}
	here := max(op.Done-op.Failed-op.Skipped, 0)
	switch op.Status {
	case StatusPending:
		return srvtext.Text(lang, "server.import.queued", nil)
	case StatusRunning, StatusCancelling:
		if op.Total == 0 {
			return srvtext.Text(lang, "server.import.counting", nil)
		}
		return srvtext.Text(lang, "server.import.running", srvtext.Vars{
			"done":  srvtext.Number(lang, int64(op.Done)),
			"total": srvtext.Number(lang, int64(op.Total)),
		})
	case StatusCancelled:
		return counted(lang, "server.import.cancelled", here, nil)
	case StatusPartial:
		return counted(lang, "server.import.partly", op.Failed, nil)
	case StatusFailed:
		return counted(lang, "server.import.stopped", here, nil)
	}
	return counted(lang, "server.import.done", here, nil)
}
