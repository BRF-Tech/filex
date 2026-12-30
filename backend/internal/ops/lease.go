package ops

// Whose job it is.
//
// Two servers may work on one database: during a rolling update, or for good
// behind one address. A job at work belongs to the claim that took it: the
// row carries a token of that claim (owner) and a time by which it must have
// been heard from (lease_until). The server that holds it moves that time
// forward every few seconds; every write the job makes to its row names the
// token, so a claim that has lost the row changes nothing in it.
//
// A row is taken from its owner only once its time is up (reclaim), which a
// running queue looks for every few seconds and once when it starts. Up to
// 0.74.1 a server that STARTED took every row that said `running`, also one
// another server was working on, and both carried it out; so did `filex thumb
// backfill`, which only reads the storages.
//
// The database's clock is the only one asked: two servers' own may differ.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/apierr"
)

const (
	// defaultLease is how long a job at work is left alone when nothing is
	// heard from its server: a killed server's jobs go on after it.
	defaultLease = 30 * time.Second
	// reclaimEvery is how often a running queue looks for jobs whose server
	// is gone.
	reclaimEvery = 5 * time.Second
	// MaxUncleanStops is how many times in a row the server may die under a
	// job that gets no further before the job is not started by itself any
	// more (HeldCode): it may be what kills it.
	MaxUncleanStops = 5
	// HeldCode is the error code of such a job.
	HeldCode = "job_on_hold"
)

// progressed goes into a write that says the job has got further than any run
// before it: the server's earlier deaths under it count no more.
const progressed = `, crashes=0, furthest=0`

// markedAt is progressed for a job that says how far it is, given three times:
// only further than before counts.
//
// ⚠ crashes first: MySQL reads a column assigned earlier in the same statement
// as what it was just given.
const markedAt = `crashes=CASE WHEN furthest < ? THEN 0 ELSE crashes END, furthest=CASE WHEN furthest < ? THEN ? ELSE furthest END`

// released goes into a write that takes the row out of the job's hands.
const released = `, owner='', lease_until=NULL`

// atWork is the SQL list of the statuses of a row somebody works on.
const atWork = `'running','pausing','cancelling'`

// errLeaseLost is the cause of a job's context when its row may be another
// server's by now. The job ends as it does when the server stops.
var errLeaseLost = errors.New("ops: the job's lease could not be kept")

// hold is one claim of one row, for as long as this process has it.
type hold struct {
	id    int64
	kind  string
	token string
	// handle is the running job's; nil until it starts, and for an archive
	// job that waits (SubmitJob).
	handle atomic.Pointer[cancelHandle]
	// lost: the row is another's, or may be.
	lost atomic.Bool
	// further: the job got further than any run before it. mark is how far
	// this run is, for a job that starts from the beginning each time.
	further atomic.Bool
	mark    atomic.Int64

	gone chan struct{}
	once sync.Once
}

// key is the token the job's writes name; an op with no claim behind it (none
// in this package runs so) matches a row nobody owns.
func (h *hold) key() string {
	if h == nil {
		return ""
	}
	return h.token
}

func (h *hold) isLost() bool { return h != nil && h.lost.Load() }

func (h *hold) gotFurther() {
	if h != nil {
		h.further.Store(true)
	}
}

// steer gives the hold the running job's handle, to end it with.
func (h *hold) steer(ch *cancelHandle) {
	if h == nil {
		return
	}
	h.handle.Store(ch)
	if h.lost.Load() && ch.cut != nil {
		ch.cut()
	}
}

func (h *hold) lose() {
	h.lost.Store(true)
	if ch := h.handle.Load(); ch != nil && ch.cut != nil {
		ch.cut()
	}
}

// SetLease sets how long a job is left alone when nothing is heard from its
// server. Before Run.
func (s *Service) SetLease(d time.Duration) { s.lease = d }

func (s *Service) leaseTime() time.Duration {
	if s.lease <= 0 {
		return defaultLease
	}
	return s.lease
}

// newToken names one claim. The part before the dot is this Service's.
func (s *Service) newToken() string {
	return s.proc + "." + strconv.FormatInt(s.claims.Add(1), 10)
}

func newProc() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ahead is "that long from now" on the database's clock (cutoff's opposite).
func (s *Service) ahead(d time.Duration) string {
	secs := strconv.FormatInt(max(1, int64(d/time.Second)), 10)
	switch s.dialect {
	case "postgres":
		return `(NOW() + INTERVAL '` + secs + ` seconds')`
	case "mysql":
		return `(NOW() + INTERVAL ` + secs + ` SECOND)`
	}
	return `datetime('now', '+` + secs + ` seconds')`
}

// now is the database's clock.
func (s *Service) now() string {
	if s.dialect == "sqlite" {
		return `datetime('now')`
	}
	return `NOW()`
}

// nobodys is the SQL condition of a row no living server answers for, as a
// server that starts may read it: what has no lease was left by a version that
// kept none. See lapsed for a server that is running.
func (s *Service) nobodys() string {
	return `(owner='' OR lease_until IS NULL OR lease_until < ` + s.now() + `)`
}

// nobodysBefore is nobodys for the look of a server that started ago ago, and
// could not have it then: what a version without the lease has begun since is
// that server's (lapsed).
func (s *Service) nobodysBefore(ago time.Duration) string {
	// Up to a whole second: begun in the same one is not begun before.
	ago = (ago + time.Second - 1).Truncate(time.Second)
	return `(` + s.nobodys() + ` AND (started_at IS NULL OR started_at <= ` + s.cutoff(ago) + `))`
}

// lapsed is the SQL condition of a row at work whose lease ran out or was
// given up (letGo).
//
// ⚠ Not a row without a lease. A server of a version before the lease (0.74)
// that works beside this one claims its rows so, the ones it took a second ago
// too: taken from it at every round, each of its jobs would run twice. Nor one
// begun since its lease: such a server had it after that, and leaves the owner
// that was on the row.
func (s *Service) lapsed() string {
	return `(lease_until < ` + s.now() + ` AND (started_at IS NULL OR started_at <= lease_until))`
}

// archiveLaneCond is the archive lane's rows. An archive job is its server's
// from the moment it is queued: what it runs is in that server's memory only.
func (s *Service) archiveLaneCond() string {
	return `kind IN (` + archiveKinds + `) AND (owner LIKE '` + s.proc + `.%' OR ` + s.nobodys() + `)`
}

// take notes that the claim named token has id's row, since asked at the
// latest, and keeps it.
func (s *Service) take(id int64, kind, token string, asked time.Time) *hold {
	h := &hold{id: id, kind: kind, token: token, gone: make(chan struct{})}
	if old, ok := s.holds.Swap(id, h); ok {
		old.(*hold).once.Do(func() { close(old.(*hold).gone) })
	}
	go s.keep(h, asked)
	return h
}

// quit ends the hold; the row is no longer this claim's to write.
func (s *Service) quit(h *hold) {
	if h == nil {
		return
	}
	s.holds.CompareAndDelete(h.id, h)
	h.once.Do(func() { close(h.gone) })
}

// keep moves h's lease forward until the hold ends. Once it could run out
// before the next try, or the row is another's, the job is ended (lose).
func (s *Service) keep(h *hold, good time.Time) {
	lease := s.leaseTime()
	every := lease / 3
	patience := every / 2
	wait := every
	var seen int64 // objects counted at the last round
	t := time.NewTimer(wait)
	defer t.Stop()
	for {
		select {
		case <-h.gone:
			return
		case <-t.C:
		}
		asked := time.Now()
		ctx, done := context.WithTimeout(context.Background(), patience)
		mine, err := s.renew(ctx, h, &seen)
		done()
		switch {
		case err == nil && !mine:
			select {
			case <-h.gone:
				return
			default:
			}
			slog.Warn("ops: another server has taken this job over; it ends here", slog.Int64("op", h.id))
			h.lose()
			s.dropWaiting(h)
			return
		case err == nil:
			good, wait = asked, every
		case s.dialect != "sqlite" && time.Since(good)+every/3+patience >= lease:
			// ⚠ Not on SQLite: it has one connection, and a long statement of
			// this very process keeps the renewal waiting for it. Nothing is
			// down then, and a server that did take the row over says so once
			// the renewal gets through.
			slog.Warn("ops: the database does not answer; the job stops before another server may take it over",
				slog.Int64("op", h.id), slog.String("err", err.Error()))
			h.lose()
			return
		default:
			wait = every / 3
		}
		t.Reset(wait)
	}
}

// renew moves h's lease forward, with what the job has done since the last
// time, and reports whether the row is still h's. A Pause or a Cancel another
// server was asked for reaches the job here.
func (s *Service) renew(ctx context.Context, h *hold, seen *int64) (bool, error) {
	mark := h.mark.Load()
	if lp := s.liveFor(h.id); lp != nil {
		mark += lp.done.Load()
		objects, _ := lp.objects.Load()
		if h.kind == OpCopy {
			// A copy looks again at what the runs before it had copied.
			mark += objects
		} else if objects > *seen {
			// What these kinds have done to an object is not there to be
			// done again.
			h.gotFurther()
		}
		*seen = objects
	}
	set := `lease_until=` + s.ahead(s.leaseTime())
	args := []any{}
	further := h.further.Swap(false)
	if further {
		set += progressed
	} else if mark > 0 {
		set += `, ` + markedAt
		args = append(args, mark, mark, mark)
	}
	args = append(args, h.id, h.token)
	if _, err := s.db.ExecContext(ctx, s.q(`UPDATE pending_ops SET `+set+` WHERE id=? AND owner=?`), args...); err != nil {
		if further {
			h.further.Store(true)
		}
		return false, err
	}
	// Asked, not counted: MySQL counts a row whose values did not change as
	// none.
	var n, pausing, cancelling, cancelled int64
	if err := s.db.QueryRowContext(ctx, s.q(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN status='pausing' THEN 1 ELSE 0 END),0), COALESCE(SUM(CASE WHEN status='cancelling' THEN 1 ELSE 0 END),0), COALESCE(SUM(CASE WHEN status='cancelled' THEN 1 ELSE 0 END),0) FROM pending_ops WHERE id=? AND owner=?`),
		h.id, h.token).Scan(&n, &pausing, &cancelling, &cancelled); err != nil {
		return false, err
	}
	if ch := h.handle.Load(); ch != nil {
		if pausing > 0 {
			ch.pausing.Store(true)
		}
		if cancelling > 0 {
			ch.cancel()
		}
	}
	if cancelled > 0 {
		s.dropWaiting(h)
	}
	return n > 0, nil
}

// dropWaiting lets go of the archive job that waits under h, if one does: its
// row was cancelled in another server or is no longer this one's, and what the
// job keeps in memory, a password included, is not wanted any more.
func (s *Service) dropWaiting(h *hold) {
	// Not between a lane's claim of the row and its new hold (claimRow).
	s.claimMu.Lock()
	defer s.claimMu.Unlock()
	select {
	case <-h.gone:
		return
	default:
	}
	s.jobsMu.Lock()
	waits := s.jobs[h.id].hold == h
	s.jobsMu.Unlock()
	if waits {
		s.dropCancelled(h.id)
	}
}

// note writes how far op's job is, if the row is still its.
func (s *Service) note(ctx context.Context, op *Op, set string, args ...any) {
	args = append(args, op.ID, op.hold.key())
	_, _ = s.db.ExecContext(ctx, s.q(`UPDATE pending_ops SET `+set+` WHERE id=? AND owner=?`), args...)
}

// cancelElsewhere asks the server working on id's row to cancel it: the row
// says `cancelling`, and that server reads it with its next renewal. False: no
// other server has it, or it is of a kind that runs to its end once started.
func (s *Service) cancelElsewhere(ctx context.Context, id int64) (bool, error) {
	const theirs = ` WHERE id=? AND owner<>'' AND owner NOT LIKE ? AND kind NOT IN (` + finishingKinds + `) AND status `
	if _, err := s.db.ExecContext(ctx, s.q(`UPDATE pending_ops SET status='cancelling'`+theirs+`IN ('running','pausing')`), id, s.proc+".%"); err != nil {
		return false, err
	}
	var n int
	err := s.db.QueryRowContext(ctx, s.q(`SELECT COUNT(*) FROM pending_ops`+theirs+`='cancelling'`), id, s.proc+".%").Scan(&n)
	return n > 0, err
}

// letGo ends h at the end of its run. A row the job left at work (the server
// is stopping, or the lease was lost) is given up: the next start, or another
// server, takes it at once, and it was no unclean stop. While a write to the
// row is owed the hold stays until that lands.
//
// ⚠ Such a row gets the present for its lease, not none: a running server takes
// only what had one (lapsed).
func (s *Service) letGo(h *hold) {
	if h == nil {
		return
	}
	select {
	case <-h.gone:
		return
	default:
	}
	write := func(ctx context.Context) error {
		_, err := s.db.ExecContext(ctx, s.q(`UPDATE pending_ops SET crashes=0, owner='', lease_until=CASE WHEN status IN (`+atWork+`) THEN `+s.now()+` ELSE NULL END WHERE id=? AND owner=?`), h.id, h.token)
		if err == nil {
			s.quit(h)
		}
		return err
	}
	s.claimMu.Lock()
	defer s.claimMu.Unlock()
	if _, owed := s.owed[h.id]; owed {
		return
	}
	bound, done := context.WithTimeout(context.Background(), lockedWrite)
	defer done()
	if err := write(bound); err != nil {
		slog.Warn("ops: give up a job's row; it is tried again", slog.Int64("op", h.id), slog.String("err", err.Error()))
		s.owe(h.id, write)
	}
}

// claimOwn takes op's waiting row for a run of its own goroutine
// (background.go), and reports whether it was still waiting.
func (s *Service) claimOwn(ctx context.Context, op *Op, ch *cancelHandle) bool {
	token, asked := s.newToken(), time.Now()
	res, err := s.db.ExecContext(ctx, s.q(
		`UPDATE pending_ops SET status=?, started_at=CURRENT_TIMESTAMP, owner=?, lease_until=`+s.ahead(s.leaseTime())+` WHERE id=? AND status=?`),
		StatusRunning, token, op.ID, StatusPending)
	if err != nil {
		slog.Warn("ops: take a job that waited; it waits for the next start", slog.Int64("op", op.ID), slog.String("kind", op.Kind), slog.String("err", err.Error()))
		return false
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false
	}
	op.hold = s.take(op.ID, op.Kind, token, asked)
	op.hold.steer(ch)
	return true
}

// stopHolds is Stop's last word on the rows this process still has: an
// archive job that waits is given up (nobody can run it), and a job still at
// work is not going to have died uncleanly.
func (s *Service) stopHolds() {
	s.jobsMu.Lock()
	var waiting []*hold
	for id := range s.jobs {
		if v, ok := s.holds.Load(id); ok {
			waiting = append(waiting, v.(*hold))
		}
	}
	s.jobsMu.Unlock()
	for _, h := range waiting {
		s.letGo(h)
	}
	ctx, done := context.WithTimeout(context.Background(), lockedWrite)
	defer done()
	s.holds.Range(func(_, v any) bool {
		h := v.(*hold)
		_, err := s.db.ExecContext(ctx, s.q(`UPDATE pending_ops SET crashes=0 WHERE id=? AND owner=?`), h.id, h.token)
		return err == nil
	})
}

// runReclaimer takes up the jobs whose server is gone, every few seconds.
// owing: the start's own look (Run, at began) failed. It is made again until it
// is through: a row without a lease is found by no other.
func (s *Service) runReclaimer(ctx context.Context, stop <-chan struct{}, began time.Time, owing bool) {
	every := min(reclaimEvery, s.leaseTime())
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-t.C:
		}
		if owing && s.takeUp(ctx, s.nobodysBefore(time.Since(began))) == nil {
			owing = false
			// The rows that waited may not have been read either.
			s.resumeTrashEmpties(ctx)
			s.resumeThumbRepairs(ctx)
			s.resumeWaitingImports(ctx)
			s.resumeRewinds(ctx)
		}
		_ = s.takeUp(ctx, s.lapsed())
	}
}

// takeUp puts the jobs whose server is gone (reclaim) back in the queue and
// wakes who runs them.
func (s *Service) takeUp(ctx context.Context, gone string) error {
	back, err := s.reclaim(ctx, gone)
	// What was put back before an error waits already, and no later round
	// finds it again.
	for _, op := range back {
		s.startAgain(ctx, op.id, op.kind)
	}
	if err != nil && ctx.Err() == nil {
		slog.Warn("ops: look for jobs whose server is gone; it is tried again", slog.String("err", err.Error()))
	}
	return err
}

// startAgain wakes whoever runs a row of kind that waits again.
func (s *Service) startAgain(ctx context.Context, id int64, kind string) {
	switch {
	case finishesOnceStarted(kind):
		s.pokeFinishing()
	case kind == OpTrashEmpty, kind == OpThumbRepair, kind == OpImport, isRewind(kind):
		op, err := s.Get(ctx, id)
		if err != nil {
			slog.Warn("ops: read a job to carry on", slog.Int64("op", id), slog.String("err", err.Error()))
			return
		}
		if kind == OpTrashEmpty && s.trashEmptier != nil {
			s.startTrashEmpty(op)
		} else if kind == OpThumbRepair && s.thumbRepairer != nil {
			s.startThumbRepair(op)
		} else if kind == OpImport && s.imports.importer != nil {
			s.startImport(op)
		} else if isRewind(kind) && s.rewinds.rewinder != nil {
			s.startRewind(op)
		}
	case kind == OpArchiveCreate, kind == OpArchiveExtract:
		s.pokeArchive()
	default:
		s.poke()
		s.pokeTransfer()
	}
}

// orphan is a row at work with no living server behind it.
type orphan struct {
	id      int64
	kind    string
	status  string
	owner   string
	crashes int
}

// reclaim puts every row at work whose server is gone (gone: nobodys at the
// start, nobodysBefore when that failed, lapsed from then on) back in the
// queue, and returns those that wait again, also when it ends with an error. One
// that was being paused or cancelled ends so, or waits once more to undo what it
// had begun (noteCancelled). One the server has died under MaxUncleanStops times in a row, without
// getting any further, is not started again: it is paused with HeldCode, for
// the person who asked or an administrator to resume, or failed with it when it
// has a button of its own (ownButton).
//
// A rename, a restore or a purge keeps its started_at: it says the job had
// begun, which is how a rename knows the half-moved folder holding its new
// name is its own (claimWhere, runRename).
func (s *Service) reclaim(ctx context.Context, gone string) ([]orphan, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind, status, owner, crashes FROM pending_ops WHERE status IN (`+atWork+`) AND `+gone+` ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	var found []orphan
	for rows.Next() {
		var o orphan
		if err := rows.Scan(&o.id, &o.kind, &o.status, &o.owner, &o.crashes); err != nil {
			_ = rows.Close()
			return nil, err
		}
		found = append(found, o)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	var back []orphan
	for _, o := range found {
		if _, ours := s.holds.Load(o.id); ours {
			// Still in this process's hands: a lease the database kept from
			// being moved forward.
			continue
		}
		if o.owner != "" {
			// Its server was not heard from again. One that stopped in its
			// time gave the row up (letGo).
			o.crashes++
		}
		set, args, waits, err := s.afterCrash(ctx, o)
		if err != nil {
			return back, fmt.Errorf("ops: note that a job was cancelled: %w", err)
		}
		args = append(args, o.crashes, o.id, o.status, o.owner)
		res, err := s.db.ExecContext(ctx, s.q(`UPDATE pending_ops SET `+set+`, crashes=?`+released+` WHERE id=? AND status=? AND owner=? AND `+gone), args...)
		if err != nil {
			return back, fmt.Errorf("ops: take up a job left at work: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue // another server was first
		}
		if waits {
			slog.Info("ops: a job's server is gone; the job goes on here",
				slog.Int64("op", o.id), slog.String("kind", o.kind), slog.Int("unclean_stops", o.crashes))
			back = append(back, o)
			continue
		}
		s.pokeOthers(true)
		s.pokeOthers(false)
		switch {
		case o.kind == OpImport, isRewind(o.kind):
			// Beside the queue's start: it may ask the source's server to take a
			// password back.
			s.bg.Add(1)
			go func() { defer s.bg.Done(); s.tell(ctx, o.id) }()
		case o.status == StatusCancelling:
			s.tell(ctx, o.id)
		}
		if o.status == StatusRunning {
			slog.Error("ops: the server has stopped uncleanly again and again while this job ran; it is not started again by itself",
				slog.Int64("op", o.id), slog.String("kind", o.kind), slog.Int("unclean_stops", o.crashes))
		}
	}
	return back, nil
}

// afterCrash is what becomes of o's row: the SET list and its values, and
// whether the job waits again.
func (s *Service) afterCrash(ctx context.Context, o orphan) (set string, args []any, waits bool, err error) {
	switch {
	case o.status == StatusPausing:
		return `status='paused'`, nil, false, nil
	case o.status == StatusCancelling:
		undoes, err := s.noteCancelled(ctx, o)
		if err != nil {
			return "", nil, false, err
		}
		if undoes {
			return `status='pending', started_at=NULL`, nil, true, nil
		}
		return `status='cancelled', finished_at=CURRENT_TIMESTAMP`, nil, false, nil
	case o.crashes >= MaxUncleanStops && o.kind != OpArchiveCreate && o.kind != OpArchiveExtract:
		why := apierr.Encode(HeldCode, apierr.Params{"count": strconv.Itoa(o.crashes)},
			fmt.Sprintf("the server stopped %d times in a row while this job ran, before it got any further", o.crashes))
		if ownButton(o.kind) {
			return `status='failed', error=?, finished_at=CURRENT_TIMESTAMP`, []any{why}, false, nil
		}
		return `status='paused', error=?`, []any{why}, false, nil
	case finishesOnceStarted(o.kind):
		return `status='pending'`, nil, true, nil
	}
	return `status='pending', started_at=NULL`, nil, true, nil
}

// ownButton reports whether a job of kind is asked for again with the button that
// asked for it. It ends where another would wait on hold: an import has a row of
// its own that says how its run ended, and a run that waited beside it could be
// started a second time.
func ownButton(kind string) bool {
	return kind == OpTrashEmpty || kind == OpThumbRepair || kind == OpImport || isRewind(kind)
}

// noteCancelled is for a job that was cancelled while it ran, whose server went
// before it had ended it. Of a kind whose next run undoes what this one had
// begun, it writes that down on the row for that run and reports true: the job
// waits once more. ⚠ Written before the row waits: a run that does not read it
// goes on with what was cancelled.
//
// A delete does (cancelKey, runDeletes): what it had moved to the trash would
// stay there with no row to restore it by. Any other job ends as cancelled
// where it stood.
func (s *Service) noteCancelled(ctx context.Context, o orphan) (undoes bool, err error) {
	if o.kind != OpDelete {
		return false, nil
	}
	return true, s.putItemStep(ctx, &Op{ID: o.id}, cancelKey, trashedMark)
}

// OnHold reports whether op is a job the queue does not start by itself any
// more (reclaim).
func (op *Op) OnHold() bool {
	return op != nil && op.Status == StatusPaused && op.ErrorCode == HeldCode
}

// ResumeHeld puts a job on hold back in the queue, whatever its kind; it goes
// on from where it was. False: it is not on hold.
func (s *Service) ResumeHeld(ctx context.Context, id int64) (bool, error) {
	op, err := s.Get(ctx, id)
	if err != nil {
		return false, err
	}
	if !op.OnHold() {
		return false, nil
	}
	set := `status='pending', error='', started_at=NULL`
	if finishesOnceStarted(op.Kind) {
		set = `status='pending', error=''`
	}
	res, err := s.db.ExecContext(ctx, s.q(`UPDATE pending_ops SET `+set+progressed+released+` WHERE id=? AND status=?`), id, StatusPaused)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	s.startAgain(ctx, id, op.Kind)
	return true, nil
}
