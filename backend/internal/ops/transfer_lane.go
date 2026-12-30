package ops

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"golang.org/x/sync/errgroup"
)

const transferCond = `kind IN ('copy','move') AND COALESCE(dest_storage_id,0)<>0 AND dest_storage_id<>storage_id`
const DefaultTransferWorkers = 4

var errPausing = errors.New("transfer pausing")

// IsTransfer reports whether op is a copy or a move between two storages: a
// job of the transfer lane (transferCond says the same in SQL), which can be
// paused, resumed and retried.
func (op *Op) IsTransfer() bool {
	return op != nil && (op.Kind == OpCopy || op.Kind == OpMove) && op.DestStorageID != 0 && op.DestStorageID != op.StorageID
}

// Set before Run. The walker and catalogue stay ordered; only file I/O fans out.
func (s *Service) SetTransferWorkers(n int) { s.transferWorkers = max(1, min(n, 64)) }

// SetTransferQuota sets the ceiling a transfer's bytes are held to: before a
// file is written, check is asked whether the person who queued the job may
// add `add` more bytes on the destination storage
// (quota.Service.CheckTransferOn: their own quota and their tenant's).
//
// ⚠ Not the per-file upload limit (max_upload_bytes). That limits what a
// person uploads; a transfer carries bytes the server already stores, and up
// to 0.68 no transfer was held to it.
func (s *Service) SetTransferQuota(check func(ctx context.Context, actorID, storageID, add int64) error) {
	s.transferQuota = check
}
func (s *Service) pokeTransfer() {
	select {
	case s.transferWake <- struct{}{}:
	default:
	}
}
func (s *Service) runTransferLane(ctx context.Context, stop <-chan struct{}) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		s.drainLane(ctx, transferCond, s.pokeTransfer)
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-tick.C:
		case <-s.transferWake:
		}
	}
}

func (s *Service) Pause(ctx context.Context, id int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, s.q(`UPDATE pending_ops SET status=CASE WHEN status='pending' THEN 'paused' ELSE 'pausing' END WHERE id=? AND `+transferCond+` AND status IN ('pending','running')`), id)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	if v, ok := s.cancels.Load(id); ok {
		v.(*cancelHandle).pausing.Store(true)
	}
	// A paused job no longer holds back the jobs queued behind it on its
	// paths (path_order.go).
	s.pokeOthers(true)
	return true, nil
}

// finishPause ends op's run as paused when that was asked for, and reports
// whether the run is over. One another server was asked to cancel meanwhile
// (cancelElsewhere) is cancelled here: the run goes on to its end as such.
func (s *Service) finishPause(ctx context.Context, op *Op) bool {
	res, err := s.db.ExecContext(ctx, s.q(`UPDATE pending_ops SET status='paused', done=?, failed=?`+released+` WHERE id=? AND owner=? AND status='pausing'`), op.Done, op.Failed, op.ID, op.hold.key())
	if err != nil {
		// An uncertain pause must never authorize the move deletion barrier.
		if ctx.Err() == nil {
			s.fail(ctx, op, err.Error())
		}
		return true
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.quit(op.hold)
		return true
	}
	var status string
	if s.db.QueryRowContext(ctx, s.q(`SELECT status FROM pending_ops WHERE id=? AND owner=?`), op.ID, op.hold.key()).Scan(&status) == nil && status == StatusCancelling {
		op.transfer.handle.cancel()
	}
	return false
}

// Requeue is a compare-and-swap on a previously authorized row. Keep its id:
// the immutable journal belongs to this attempt and must never be copied.
func (s *Service) Requeue(ctx context.Context, id int64, from string) (bool, error) {
	if from != StatusPaused && from != StatusFailed && from != StatusPartial && from != StatusCancelled {
		return false, nil
	}
	settled, told := settledFrom(ctx)
	if told {
		s.settledMu.Lock()
		defer s.settledMu.Unlock()
	}
	res, err := s.db.ExecContext(ctx, s.q(`UPDATE pending_ops SET status='pending',started_at=NULL,finished_at=NULL,error='',failed=0`+progressed+released+` WHERE id=? AND status=? AND `+transferCond), id, from)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	if told {
		if s.settled == nil {
			s.settled = make(map[int64]map[string]bool)
		}
		s.settled[id] = settled
	}
	s.pokeTransfer()
	return true, nil
}

// transferRun is one run of a transfer job: what it carried and must remove
// at the end (a move), and what it holds against the quota.
type transferRun struct {
	handle *cancelHandle
	// removals are the move's sources carried whole and verified. Each one is
	// removed on its own at the job's end (execute): one that cannot be does
	// not keep the others (#234).
	removals []removal
	mirror   sync.Mutex
	quota    *TransferQuota
}

// removal is one source a move removes once the whole job has carried it.
type removal struct {
	src, dst string
	before   storage.Object
}

// filePool runs one source's file writes, at most transferWorkers at a time.
//
// ⚠ The first file that fails ends ctx: the walk queues no further file and
// the writes in flight stop. Up to the first 0.69 build the walk queued every
// file whatever happened to the ones before it, and a refusal (quota, a full
// disk, permissions) left a random subset at the destination.
type filePool struct {
	// job is the job's own context (Cancel and a shutdown end it); ctx is
	// job, ended as well by the first file that fails (stop).
	job    context.Context
	ctx    context.Context
	stop   context.CancelFunc
	g      *errgroup.Group
	slots  chan struct{}
	handle *cancelHandle
	// first is the failure that stopped the pool: not the context errors of
	// the writes it stopped, which may reach errgroup before it does.
	firstOnce sync.Once
	first     error
}

func (s *Service) newFilePool(job context.Context, h *cancelHandle) *filePool {
	inner, stop := context.WithCancel(job)
	g, ctx := errgroup.WithContext(inner)
	return &filePool{job: job, ctx: ctx, stop: stop, g: g, slots: make(chan struct{}, max(1, s.transferWorkers)), handle: h}
}

// wait waits for the writes in flight and returns the first that failed.
func (p *filePool) wait() error {
	err := p.g.Wait()
	p.stop()
	if p.first != nil {
		return p.first
	}
	return err
}

type journal struct {
	s     *Service
	op    *Op
	files *filePool
}

func stepKey(key string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(key))) }

func (j *journal) get(ctx context.Context, key string) (string, error) {
	var value string
	err := j.s.db.QueryRowContext(ctx, j.s.q(`SELECT payload FROM op_transfer_steps WHERE op_id=? AND step_key=?`), j.op.ID, stepKey(key)).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

// put writes key's step, replacing what an earlier run wrote there: a file's
// step goes from "writing" to "verified", and a removal a run did not finish
// is recorded again by the run that finishes it. One statement, so a stop
// between two never leaves the step unrecorded.
func (j *journal) put(ctx context.Context, key, value string) error {
	return j.putIn(ctx, j.s.db, key, value)
}

// putIn is put on db: the database, or a transaction on it.
func (j *journal) putIn(ctx context.Context, db interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}, key, value string) error {
	q := `INSERT INTO op_transfer_steps (op_id,step_key,payload) VALUES (?,?,?) ON CONFLICT (op_id,step_key) DO UPDATE SET payload=excluded.payload`
	if j.s.dialect == "mysql" {
		q = `INSERT INTO op_transfer_steps (op_id,step_key,payload) VALUES (?,?,?) ON DUPLICATE KEY UPDATE payload=VALUES(payload)`
	}
	_, err := db.ExecContext(ctx, j.s.q(q), j.op.ID, stepKey(key), value)
	return err
}

// dropJournal forgets job id's steps: it ended ok, and an ok row is never run
// again (Requeue). A failed, partial or cancelled row keeps them - its Retry
// carries on from them - until it is pruned (prune.go).
func (s *Service) dropJournal(ctx context.Context, id int64) {
	if _, err := s.db.ExecContext(ctx, s.q(`DELETE FROM op_transfer_steps WHERE op_id=?`), id); err != nil {
		slog.Warn("ops: forget a finished transfer's steps", slog.Int64("op", id), slog.String("err", err.Error()))
	}
}

// What a file's step says.
const (
	// stepWriting is written BEFORE the first byte: whatever is at the
	// destination from then on is this job's, and a run that carries on
	// writes it again.
	stepWriting = "writing"
	// stepVerified: the file landed whole and was checked.
	stepVerified = "verified"
)

// fileStep is the journal's record of one file of a transfer.
type fileStep struct {
	State string `json:"s"`
	Src   stamp  `json:"src"`
	Dst   stamp  `json:"dst"`
	// Sum is the SHA-256 of what was carried, for the row of a file a resumed
	// job keeps instead of carrying it again.
	Sum string `json:"sum,omitempty"`
}

// stamp is what a driver says about a file without reading it.
type stamp struct {
	Size  int64  `json:"n"`
	Mtime int64  `json:"m,omitempty"`
	Etag  string `json:"e,omitempty"`
}

func stampOf(o storage.Object) stamp {
	s := stamp{Size: o.Size, Etag: o.Etag}
	if !o.Mtime.IsZero() {
		s.Mtime = o.Mtime.UnixNano()
	}
	return s
}

// vouches reports whether b says the file is unchanged since a: the same
// size, and the same modification time or etag. A size alone vouches for
// nothing.
func (a stamp) vouches(b stamp) bool {
	return a == b && (a.Mtime != 0 || a.Etag != "")
}

func (j *journal) step(ctx context.Context, key string) (fileStep, error) {
	raw, err := j.get(ctx, key)
	if err != nil || raw == "" {
		return fileStep{}, err
	}
	var st fileStep
	if json.Unmarshal([]byte(raw), &st) != nil {
		// Not this build's record: treated as a file this job began, which
		// is read before it is trusted.
		return fileStep{State: stepWriting}, nil
	}
	return st, nil
}

func (j *journal) putStep(ctx context.Context, key string, st fileStep) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := j.put(ctx, key, string(b)); err != nil {
		return err
	}
	if st.State == stepVerified {
		j.op.hold.gotFurther() // no later run writes this file again
	}
	return nil
}

// identical reads src and dst through and reports whether they hold the same
// bytes. The size a driver declares is not asked: a source that does not know
// its size says 0 (a WebDAV server without getcontentlength).
func identical(ctx context.Context, a, b storage.Driver, src, dst string) (bool, error) {
	digest := func(d storage.Driver, p string) (string, int64, error) {
		r, err := d.Read(ctx, p)
		if err != nil {
			return "", 0, err
		}
		defer r.Close()
		h := sha256.New()
		n, err := io.Copy(h, r)
		if err != nil {
			return "", 0, err
		}
		return string(h.Sum(nil)), n, nil
	}
	x, nx, err := digest(a, src)
	if err != nil {
		return false, err
	}
	y, ny, err := digest(b, dst)
	if err != nil {
		return false, err
	}
	return nx == ny && x == y, nil
}

// reuse decides, for a run that carries on an earlier one, whether the file
// at dst already stands as this job's copy of src (true), is to be written
// (false), or must not be touched (an error).
//
//   - Verified by this job, and neither side changed since (size and
//     modification time or etag): kept, nothing is read (500 GB resumed is
//     not 1 TB read again).
//   - Verified by this job, the destination unchanged, the source changed:
//     written again from the source.
//   - Begun by this job and never verified (a stop, a Cancel or a failure in
//     the middle of the write): read through; the same bytes are kept, a half
//     file is written again.
//   - Never begun by this job, or verified and changed since by somebody
//     else: kept only if it holds the source's bytes, otherwise the file is
//     refused ("destination changed") rather than overwritten.
//
// landed is how big the kept file is: the source may not know its size.
func (j *journal) reuse(ctx context.Context, a, b storage.Driver, src, dst string, st storage.Object, rec fileStep) (landed int64, kept bool, err error) {
	at, err := b.Stat(ctx, dst)
	if errors.Is(err, storage.ErrNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if at.Kind != storage.KindFile {
		return 0, false, fmt.Errorf("destination changed: %q", dst)
	}
	now, was := stampOf(at), rec.Dst
	if rec.State == stepVerified && was == now {
		if rec.Src.vouches(stampOf(st)) && was.vouches(now) {
			return at.Size, true, nil
		}
		if rec.Src != stampOf(st) {
			return 0, false, nil
		}
	}
	if st.Size > 0 && at.Size != st.Size {
		// Not the source's bytes, and no need to read them to know it.
		if rec.State == stepWriting {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("destination changed: %q", dst)
	}
	same, err := identical(ctx, a, b, src, dst)
	if err != nil {
		return 0, false, err
	}
	if same {
		return at.Size, true, j.putStep(ctx, "file:"+dst, fileStep{State: stepVerified, Src: stampOf(st), Dst: now})
	}
	if rec.State == stepWriting {
		return 0, false, nil
	}
	return 0, false, fmt.Errorf("destination changed: %q", dst)
}

// file queues one file of the walk on the job's pool. It returns at once
// unless the pool is full; an error stops the walk (the pool's first failure,
// Cancel, a pause).
func (j *journal) file(ctx context.Context, a, b storage.Driver, w storage.Writer, src, dst string, st storage.Object, h TransferHooks) error {
	p := j.files
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case p.slots <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	// Asked once a slot is free, so a failure or a pause that came while the
	// walk waited for one starts nothing more. A file that has started is
	// written whole.
	if err := ctx.Err(); err != nil {
		<-p.slots
		return err
	}
	if p.handle.pausing.Load() {
		<-p.slots
		return errPausing
	}
	p.g.Go(func() (err error) {
		defer func() {
			// ⚠ The pool's context ends BEFORE the slot is given back: the
			// walk, waiting for that slot, must find it ended. errgroup
			// ends it only once this function has returned - after the
			// slot was free, and the walk could start one more file.
			if err != nil {
				p.firstOnce.Do(func() { p.first = err })
				p.stop()
			}
			<-p.slots
		}()
		return j.carry(p.ctx, a, b, w, src, dst, st, h)
	})
	return nil
}

// carry writes one file, or keeps the copy an earlier run of the job left.
func (j *journal) carry(ctx context.Context, a, b storage.Driver, w storage.Writer, src, dst string, st storage.Object, h TransferHooks) error {
	key := "file:" + dst
	if h.recovering {
		rec, err := j.step(ctx, key)
		if err != nil {
			return err
		}
		landed, kept, err := j.reuse(ctx, a, b, src, dst, st, rec)
		if err != nil {
			return err
		}
		if kept {
			h.Quota.landedOwn(ctx, src, landed)
			if h.OnBytes != nil {
				h.OnBytes(landed)
			}
			if h.OnFile != nil {
				// Only while the file is still the one the record is about: a
				// copy that was compared byte by byte has another stamp.
				sum := rec.Sum
				if landed != rec.Dst.Size {
					sum = ""
				}
				h.OnFile(src, dst, landed, sum)
			}
			return nil
		}
	}
	release, err := h.Quota.hold(ctx, src, st.Size)
	if err != nil {
		return err
	}
	if err := j.putStep(ctx, key, fileStep{State: stepWriting, Src: stampOf(st)}); err != nil {
		release()
		return err
	}
	room, done := h.Quota.roomFor(ctx, src, st)
	h.room = room
	got, sum, err := carryFile(ctx, a, b, w, src, dst, st, h, true)
	release()
	done()
	if err != nil {
		j.dropHalf(b, dst)
		return err
	}
	return j.putStep(ctx, key, fileStep{State: stepVerified, Src: stampOf(st), Dst: stampOf(got), Sum: sum})
}

// dropHalf removes the file a failed write left at dst: the journal names it
// this job's (stepWriting), and a half file under its real name reads as the
// whole one. Not when the server is stopping: the row runs again at the next
// start and writes the file again, as it does after a crash.
func (j *journal) dropHalf(b storage.Driver, dst string) {
	p := j.files
	if p.job.Err() != nil && !p.handle.cancelled.Load() {
		return
	}
	dropPartial(p.job, b, dst)
}

// quotaFor is what holds op to the quota of the person who queued it, nil when
// nothing does.
func (s *Service) quotaFor(op *Op) *TransferQuota {
	check := s.transferQuota
	if check == nil || op.ActorID == nil || *op.ActorID <= 0 {
		return nil
	}
	return &TransferQuota{
		Check: func(ctx context.Context, add int64) error { return check(ctx, *op.ActorID, op.DestStorageID, add) },
		Own:   func(ctx context.Context, src string) bool { return s.ownMove(ctx, op, src) },
	}
}

// ownMove reports whether op is a move and the catalogue names the person who
// queued it as the owner of the file at src. Anything it cannot tell is
// somebody else's: the bytes are asked for.
func (s *Service) ownMove(ctx context.Context, op *Op, src string) bool {
	if op.Kind != OpMove {
		return false
	}
	var owner int64
	err := s.db.QueryRowContext(ctx, s.q(`SELECT COALESCE(owner_id,0) FROM nodes WHERE storage_id=? AND path_hash=? AND deleted_at IS NULL`),
		op.StorageID, pathkey.Hash(op.StorageID, src)).Scan(&owner)
	return err == nil && owner == *op.ActorID
}
