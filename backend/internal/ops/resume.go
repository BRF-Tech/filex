package ops

// A copy, a move or a delete inside one storage carrying on after the server
// stopped in the middle of it.
//
// ⚠⚠ Up to 0.74.1 a server that stopped (an update, a restart) ended the job
// in hand as `cancelled`, although nobody had cancelled it: terminal, so the
// next start never took it up, and a folder on an object store stayed half in
// one place and half in the other. A stop is not a Cancel (stopping): the row
// goes back to the queue with what is left of it (returnStopped), and a row a
// killed process left `running` is taken up again (lease.go). Either way
// the run that carries on must know what the last one had begun, or it would
// write the item a second time beside its own half (`-copy`), or put the rest
// of a folder in the trash under a second key and lose the first.
//
// So before it touches an item, a job writes down where the item goes
// (itemKey, in op_transfer_steps, the table of the transfers' journal):
//
//   - copy: what is at that place and is the source's beginning is taken for
//     the job's own half and is written again; anything else there is
//     somebody's file, and is neither replaced nor taken for the copy. A file
//     somebody else put there that is empty, or that begins as the source
//     does, looks the same as a half and is written over. Not on an object
//     store, where a copy is whole or absent (halves);
//   - move, delete: what had arrived stays, what is left at the source joins
//     it, and a source goes only through the driver's own Move, which removes
//     a file once its copy is whole. Nothing is dropped because it is at both
//     ends;
//   - all three: an item whose bytes had all gone over before the stop gets
//     the catalogue's half of the change, which is what was missing.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// ErrCancelled is the cause (context.Cause) of a job's context that a Cancel
// ended: a person asked. A context that ended without it is the server
// stopping, and the job is run again at the next start (Stopping).
var ErrCancelled = errors.New("ops: the job was cancelled")

// Stopping reports whether a job's context has ended because the server is
// stopping, not because somebody cancelled the job. What a job writes down as
// its end (a failure, a cancelled state, a notification) must not be written
// then: it has not ended.
//
// ⚠ Asked of the job's cancel handle, which the queue asks as well: a Cancel
// that comes after the stop does not change the context any more, and the
// upload or the app's job said "goes on at the next start" while its row said
// cancelled. One that comes after both have asked is told to them (EndNotice).
func Stopping(ctx context.Context) bool {
	if ch, ok := ctx.Value(handleKey{}).(*cancelHandle); ok {
		return stopping(ctx, ch)
	}
	return ctx.Err() != nil && !errors.Is(context.Cause(ctx), ErrCancelled)
}

// handleKey is where a job's context keeps its cancel handle.
type handleKey struct{}

// ErrOutOfTime is the cause of a context of Outlast whose time ran out.
var ErrOutOfTime = errors.New("ops: the server stopped before the job's last writes were done")

// Outlast is ctx for writes that belong together and must not be cut in two by
// a stopping server: it goes on for up to limit after the stop (then its cause
// is ErrOutOfTime). A Cancel ends it at once, as it ends ctx, also one that
// comes after the stop: ctx has ended then, and only the job's handle says it.
func Outlast(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	out, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	var said <-chan struct{}
	if ch, ok := ctx.Value(handleKey{}).(*cancelHandle); ok {
		said = ch.said
	}
	unhook := context.AfterFunc(ctx, func() {
		if said == nil && !Stopping(ctx) {
			cancel(context.Cause(ctx))
			return
		}
		t := time.NewTimer(limit)
		defer t.Stop()
		select {
		case <-t.C:
			cancel(ErrOutOfTime)
		case <-said:
			cancel(ErrCancelled)
		case <-out.Done():
		}
	})
	return out, func() { unhook(); cancel(nil) }
}

// errEnded marks an error of a job that is over although the server is
// stopping (Ended).
type errEnded struct{ error }

func (e errEnded) Unwrap() error { return e.error }

// Ended is err for a job that must not be run again from the beginning at the
// next start: what it did cannot be done twice.
func Ended(err error) error { return errEnded{err} }

// EndNotice is implemented by an UploadCommitter or a PluginRunner that keeps
// a state of its own for a job. JobEnded tells it that the queue ended the job
// without it: cancelled while it waited or once the stop had cut it off, or
// failed before it was handed over (op.Status, op.Error), as when its storage
// cannot be opened. It may be told of a job it has ended itself.
type EndNotice interface {
	JobEnded(ctx context.Context, op *Op)
}

// tell is for a job the queue has ended itself. Whoever does its work was never
// asked, or saw the server's stop and not the Cancel that came after it, and
// left the job as one that goes on.
func (s *Service) tell(ctx context.Context, id int64) {
	s.claimMu.Lock()
	s.untold = append(s.untold, id)
	s.claimMu.Unlock()
	s.tellEnded(ctx)
}

// tellEnded tells whoever does the work of each job in untold. One whose end
// is still owed is told once it is written; one that did not end that way
// after all (another server had it) is not told.
func (s *Service) tellEnded(ctx context.Context) {
	s.claimMu.Lock()
	ids := s.untold
	s.untold = nil
	s.claimMu.Unlock()
	ctx = context.WithoutCancel(ctx)
	for _, id := range ids {
		op, err := s.Get(ctx, id)
		if err != nil {
			slog.Warn("ops: read a job that ended without running", slog.Int64("op", id), slog.String("err", err.Error()))
			continue
		}
		if op.Status != StatusCancelled && op.Status != StatusFailed {
			s.claimMu.Lock()
			if _, owed := s.owed[id]; owed {
				s.untold = append(s.untold, id)
			}
			s.claimMu.Unlock()
			continue
		}
		var worker any
		switch op.Kind {
		case OpUploadCommit:
			worker = s.uploadCommitter
		case OpPluginAction:
			worker = s.pluginRunner
		case OpRewind, OpRewindPreview:
			if r := s.rewinds.rewinder; r != nil {
				r.RewindEnded(ctx, op.ID, op.Status, failureOf(op))
			}
		case OpImport:
			if i := s.imports.importer; i != nil {
				i.ImportEnded(ctx, op.ID, op.Status, ImportCounts{Done: op.Done, Failed: op.Failed, Skipped: op.Skipped}, failureOf(op))
			}
		}
		if n, ok := worker.(EndNotice); ok {
			n.JobEnded(ctx, op)
		}
	}
}

// failureOf is the error op's row ended with, nil when it did not fail.
func failureOf(op *Op) error {
	if op.Status != StatusFailed {
		return nil
	}
	return apierr.New(op.ErrorCode, op.ErrorParams, errors.New(op.Error))
}

// stopping is Stopping for a job's handle: a Cancel wins over a stop that
// comes with it.
func stopping(ctx context.Context, ch *cancelHandle) bool {
	return ctx.Err() != nil && !ch.cancelled.Load()
}

// itemKey is the step a job writes before it touches its i-th item. Items of
// a copy or a move run in the order they were given, and one item may be
// named twice, so its place names it.
func itemKey(i int) string { return "item:" + strconv.Itoa(i) }

// trashKey is the step of one item of a delete: several run at once and in no
// order, and none is there twice (topMostSources).
func trashKey(src string) string { return "trash:" + normOpPath(src) }

const (
	// failureKey keeps what the first run's last failed item said, for the
	// row's error once a later run ends the job.
	failureKey = "failure"
	// cancelKey says that a Cancel came for a delete that was running, before
	// what it had moved is put back: a server killed during that runs the row
	// again, and must go on putting back and not delete the rest.
	cancelKey = "cancelled"
	// baseKey keeps the counts of a delete whose row went back to the queue
	// without the items it had finished (stopBase).
	baseKey = "base"
)

// stopBase is what a delete had counted when it went back to the queue.
type stopBase struct {
	Done   int `json:"done"`
	Failed int `json:"failed"`
}

// firstItem is where a run of a copy, a move or an upload commit starts in
// op.Sources: after the items counted by the runs before it.
func firstItem(op *Op) int {
	i := op.Done + op.Failed - (op.Total - len(op.Sources))
	return max(0, min(i, len(op.Sources)))
}

// noteFailure keeps a failed item's reason for the run that ends the job.
func (s *Service) noteFailure(ctx context.Context, op *Op, err error) {
	msg := encodeFailure(err, "")
	if len(msg) > 16<<10 {
		return
	}
	if perr := (&journal{s: s, op: op}).put(context.WithoutCancel(ctx), failureKey, msg); perr != nil {
		slog.Warn("ops: keep a failed item's reason", slog.Int64("op", op.ID), slog.String("err", perr.Error()))
	}
}

// returnStopped puts a job the stopping server had not finished back in the
// queue, with its counts; the next start runs what is left of it. sources is
// what is left when it is not the row's own list (a delete), nil otherwise.
//
// ⚠⚠ Whether it waits again or was cancelled is decided here, under claimMu,
// in one step with letting go of ch: Cancel looks at ch under the same lock. A
// Cancel that came after the job had asked (stopping) answered "cancelled" and
// the row went back to the queue all the same, to run at the next start.
func (s *Service) returnStopped(ctx context.Context, op *Op, ch *cancelHandle, sources []string) {
	ctx = context.WithoutCancel(ctx)
	if h := stopHook.Load(); h != nil {
		(*h)(op.ID)
	}
	// One another server was asked to cancel stays so, given up as letGo does:
	// whoever takes it up ends it.
	set := `lease_until=CASE WHEN status='cancelling' THEN ` + s.now() + ` ELSE NULL END, status=CASE WHEN status='cancelling' THEN status ELSE ? END, started_at=NULL, done=?, failed=?, crashes=0, owner=''`
	args := []any{StatusPending, op.Done, op.Failed}
	left, leftArgs := `, done=?, failed=?`, []any{op.Done, op.Failed}
	if sources != nil {
		raw, err := json.Marshal(sources)
		base, berr := json.Marshal(stopBase{Done: op.Done, Failed: op.Failed})
		if err == nil && berr == nil {
			// Written before the row: read without the shorter list it is
			// not believed (runDeletes).
			if err = (&journal{s: s, op: op}).put(ctx, baseKey, string(base)); err == nil {
				set, args = set+`, sources_json=?`, append(args, string(raw))
				left, leftArgs = left+`, sources_json=?`, append(leftArgs, string(raw))
			}
		}
	}
	s.claimMu.Lock()
	cancelled := false // under claimMu: an owed write runs on another lane
	write := func(ctx context.Context) error {
		if ch.cancelled.Load() || s.claimed[op.ID] {
			// A delete the stop cut off is not over: the next run puts back what
			// it had moved, and ends it.
			waits, err := s.putBackFirst(ctx, op.ID, left, leftArgs, `owner=? AND status IN (`+atWork+`)`, op.hold.key())
			if err != nil {
				return err
			}
			if waits {
				delete(s.claimed, op.ID)
				s.quit(op.hold)
				return nil
			}
			n, err := s.writeWorking(ctx, op, `status=?, error='', done=?, failed=?, finished_at=CURRENT_TIMESTAMP`+released, StatusCancelled, op.Done, op.Failed)
			if err != nil {
				return err
			}
			cancelled = true
			// Told in any case: a write the database took and whose answer
			// was lost changes no row the second time.
			s.untold = append(s.untold, op.ID)
			if n > 0 {
				s.dropCancelled(op.ID)
				if journaled(op.Kind) {
					s.dropJournal(ctx, op.ID)
				}
			}
		} else if _, err := s.writeWorking(ctx, op, set, args...); err != nil {
			return err
		}
		delete(s.claimed, op.ID)
		s.quit(op.hold)
		return nil
	}
	bound, done := context.WithTimeout(ctx, lockedWrite)
	defer done()
	if err := write(bound); err != nil {
		slog.Warn("ops: put a job back in the queue; it is tried again", slog.Int64("op", op.ID), slog.String("err", err.Error()))
		// Claimed until the write lands, so that a Cancel still reaches it.
		if s.claimed == nil {
			s.claimed = map[int64]bool{}
		}
		s.claimed[op.ID] = false
		s.owe(op.ID, write)
	}
	s.cancels.Delete(op.ID)
	op.putBack = !cancelled
	s.claimMu.Unlock()
	if op.putBack {
		slog.Info("ops: the server is stopping; the job goes on at the next start",
			slog.Int64("op", op.ID), slog.String("kind", op.Kind), slog.Int("done", op.Done), slog.Int("total", op.Total))
	}
	s.tellEnded(ctx)
}

// stopHook, when set (SetStopHook, tests only), runs when a job the stopping
// server cut off is about to be put back or left: the instant between the
// job's look at its cancel handle and the queue's.
var stopHook atomic.Pointer[func(id int64)]

// leave lets go of a job whose row stays `running` for the next start to take
// up (a transfer, a trash empty, a thumbnail repair), and reports false when a
// Cancel had come: the caller ends the row as cancelled then. One step with
// Cancel's look at ch, as in returnStopped.
func (s *Service) leave(id int64, ch *cancelHandle) bool {
	if h := stopHook.Load(); h != nil {
		(*h)(id)
	}
	s.claimMu.Lock()
	defer s.claimMu.Unlock()
	if ch.cancelled.Load() {
		return false
	}
	s.cancels.Delete(id)
	return true
}

// itemStep reads the place a run before this one wrote down for an item, ""
// when none had begun it.
func (s *Service) itemStep(ctx context.Context, op *Op, key string) (string, error) {
	return (&journal{s: s, op: op}).get(ctx, key)
}

func (s *Service) putItemStep(ctx context.Context, op *Op, key, place string) error {
	return (&journal{s: s, op: op}).put(ctx, key, place)
}

// at is what the driver says is at p; nil when nothing is. An error is no
// answer and never "nothing".
func at(ctx context.Context, drv storage.Driver, p string) (*storage.Object, error) {
	o, err := drv.Stat(ctx, p)
	if storage.Gone(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

// halves reports whether a copy that stopped may leave half a file on drv. An
// object store's copy is there whole or not at all, so a file there that only
// begins as its source does is somebody else's.
func halves(drv storage.Driver) bool { return !storage.ObjectByObject(drv) }

// ownCopy reports whether the file at dst is taken for a copy of src this job
// had begun (trash.BeginsAs), and whether it is all of it.
func ownCopy(ctx context.Context, drv storage.Driver, src, dst string) (own, whole bool, err error) {
	begins, whole, err := trash.BeginsAs(ctx, drv, src, dst)
	return whole || (begins && halves(drv)), whole, err
}

// copyItem copies one item within its storage, and returns where it landed.
// The name it lands on is held (PickName) until done, which the caller calls
// once the rows are written; it is never nil.
func (s *Service) copyItem(ctx context.Context, drv storage.Driver, op *Op, src string) (dst string, done func(), err error) {
	none := func() {}
	c, ok := drv.(storage.Copier)
	if !ok {
		return "", none, errors.New("driver not copyable")
	}
	key := itemKey(op.item)
	dst, err = s.itemStep(ctx, op, key)
	if err != nil {
		return "", none, err
	}
	if dst != "" {
		done, err := writehook.Onto(ctx, writehook.TurnWait, op.StorageID, dst)
		if err != nil {
			return "", none, err
		}
		var mine, whole bool
		if !s.leftTo(ctx, drv, op.StorageID, dst) {
			mine, whole, err = s.carryOnCopy(ctx, drv, c, src, dst)
		}
		if err == nil && !whole && mine {
			err = c.Copy(ctx, src, dst)
		}
		if err != nil || mine || whole {
			return dst, done, err
		}
		done()
	}
	dst, done, err = PickName(ctx, op.StorageID, "", func(taken Taken) (string, error) {
		return uniqueCopyDest(ctx, drv, src, joinIntoDir(op.Dest, src), taken, s.rowTaken(ctx, op.StorageID))
	})
	if err != nil {
		return "", none, err
	}
	if err := s.putItemStep(ctx, op, key, dst); err != nil {
		return "", done, err
	}
	return dst, done, c.Copy(ctx, src, dst)
}

// carryOnCopy looks at the place an earlier run chose for a copy. done: the
// copy is whole there now. mine: the place is the job's to write, from the
// beginning. Neither: somebody else's item holds it.
func (s *Service) carryOnCopy(ctx context.Context, drv storage.Driver, c storage.Copier, src, dst string) (mine, done bool, err error) {
	from, err := drv.Stat(ctx, src)
	if err != nil {
		return false, false, err
	}
	have, err := at(ctx, drv, dst)
	if err != nil {
		return false, false, err
	}
	switch {
	case have == nil:
		return true, false, nil
	case from.Kind == storage.KindDirectory && have.Kind == storage.KindDirectory:
		return true, true, s.fillFolder(ctx, drv, c, src, dst, 0)
	case from.Kind == storage.KindDirectory || have.Kind == storage.KindDirectory:
		return false, false, nil
	}
	return ownCopy(ctx, drv, src, dst)
}

// children lists dir by name.
func children(ctx context.Context, drv storage.Driver, dir string) (map[string]storage.Object, []storage.Object, error) {
	objs, err := drv.List(ctx, dir)
	if err != nil && !storage.Gone(err) {
		return nil, nil, err
	}
	by := make(map[string]storage.Object, len(objs))
	for _, o := range objs {
		if why := o.Unanswered(); why != "" {
			return nil, nil, fmt.Errorf("list %q: %s", path.Join(dir, o.Name), why)
		}
		by[o.Name] = o
	}
	return by, objs, nil
}

// fillFolder gives the half-made copy dst of the folder src what it still
// lacks. A file already there is kept unless it is the beginning of its
// source, which is what a copy that stopped leaves (ownCopy); one of the
// source's size is not read again. Anything else somebody put or changed there
// meanwhile stays.
//
// Links are left as the drivers' own folder copy leaves them: one to a file is
// copied by value, one to a folder is not followed.
func (s *Service) fillFolder(ctx context.Context, drv storage.Driver, c storage.Copier, src, dst string, depth int) error {
	if depth >= storage.MaxWalkDepth {
		return fmt.Errorf("%q is too deep to carry on copying", src)
	}
	_, want, err := children(ctx, drv, src)
	if err != nil {
		return err
	}
	have, _, err := children(ctx, drv, dst)
	if err != nil {
		return err
	}
	for _, o := range want {
		if err := ctx.Err(); err != nil {
			return err
		}
		dir := o.Kind == storage.KindDirectory
		if o.Kind == storage.KindSymlink || (dir && o.Metadata[storage.MetaLinkTarget] != "") {
			continue
		}
		from, to := path.Join(src, o.Name), path.Join(dst, o.Name)
		h, there := have[o.Name]
		switch {
		case !there:
		case dir && h.Kind == storage.KindDirectory:
			if err := s.fillFolder(ctx, drv, c, from, to, depth+1); err != nil {
				return err
			}
			continue
		case dir || h.Kind != storage.KindFile || h.Size == o.Size:
			continue
		default:
			if !halves(drv) {
				continue
			}
			own, _, err := ownCopy(ctx, drv, from, to)
			if err != nil {
				return err
			}
			if !own {
				continue
			}
		}
		if err := c.Copy(ctx, from, to); err != nil && !storage.Gone(err) {
			return err
		}
	}
	return nil
}

// joinRest moves what is left of src to dst, where an earlier run of the same
// job had begun to move it. It returns where the item is in the end, which is
// dst unless somebody else's item holds that name (free then gives another).
//
// On an object store a folder is only its objects, and is gone with them once
// the marker that kept it has moved too (joinFolders). Any other folder left
// empty is left: a listing need not name everything in it, and removing it
// would.
func joinRest(ctx context.Context, drv storage.Driver, src, dst string, free func() (string, error)) (string, error) {
	from, err := at(ctx, drv, src)
	if err != nil {
		return "", err
	}
	have, err := at(ctx, drv, dst)
	if err != nil {
		return "", err
	}
	switch {
	case from == nil && have == nil:
		return "", storage.ErrNotFound
	case from == nil:
		return dst, nil
	case have == nil:
		return dst, trash.Relocate(ctx, drv, src, dst)
	case from.Kind == storage.KindDirectory && have.Kind == storage.KindDirectory:
		if err := joinFolders(ctx, drv, src, dst, 0); err != nil {
			return "", err
		}
		if !storage.ObjectByObject(drv) {
			slog.Warn("ops: a folder moved in two runs was left behind empty", slog.String("path", src))
		}
		return dst, nil
	case from.Kind == storage.KindFile && have.Kind == storage.KindFile:
		own, _, err := ownCopy(ctx, drv, src, dst)
		if err != nil {
			return "", err
		}
		if own {
			return dst, trash.Relocate(ctx, drv, src, dst)
		}
	}
	other, err := free()
	if err != nil {
		return "", err
	}
	return other, trash.Relocate(ctx, drv, src, other)
}

// joinFolders moves everything in src into dst, which is there already.
//
// ⚠ On an object store the hidden marker that keeps an empty folder is moved
// with it, at every depth. It is in no listing, so a folder whose marker a
// stop had cut off between its copy and its removal stayed at the old place,
// empty, and the next scan listed it again.
func joinFolders(ctx context.Context, drv storage.Driver, src, dst string, depth int) error {
	if depth >= storage.MaxWalkDepth {
		return fmt.Errorf("%q is too deep to carry on moving", src)
	}
	_, rest, err := children(ctx, drv, src)
	if err != nil {
		return err
	}
	have, _, err := children(ctx, drv, dst)
	if err != nil {
		return err
	}
	for _, o := range rest {
		if err := ctx.Err(); err != nil {
			return err
		}
		from, to := path.Join(src, o.Name), path.Join(dst, o.Name)
		if h, there := have[o.Name]; there {
			if o.Kind == storage.KindDirectory && h.Kind == storage.KindDirectory && o.Metadata[storage.MetaLinkTarget] == "" {
				if err := joinFolders(ctx, drv, from, to, depth+1); err != nil {
					return err
				}
				continue
			}
			own := false
			if o.Kind == storage.KindFile && h.Kind == storage.KindFile {
				if own, _, err = ownCopy(ctx, drv, from, to); err != nil {
					return err
				}
			}
			if !own {
				// Two different things under one name: both are kept.
				if to, err = uniqueCopyDest(ctx, drv, from, to); err != nil {
					return err
				}
			}
		}
		if err := trash.Relocate(ctx, drv, from, to); err != nil && !storage.Gone(err) {
			return err
		}
	}
	if !storage.ObjectByObject(drv) {
		return nil
	}
	return moveMarker(storage.WithTally(ctx, nil), drv, src, dst)
}

// moveMarker takes the last of an object store's folder src along, whose
// content has moved to dst: the marker that kept it.
func moveMarker(ctx context.Context, drv storage.Driver, src, dst string) error {
	from := path.Join(src, storage.EmptyMarker)
	marker, err := at(ctx, drv, from)
	if err != nil {
		return err
	}
	if marker != nil && marker.Kind == storage.KindFile {
		if err := trash.Relocate(ctx, drv, from, path.Join(dst, storage.EmptyMarker)); err != nil && !storage.Gone(err) {
			return err
		}
	}
	// What is left of a folder that lists nothing is another tool's marker.
	left, err := at(ctx, drv, src)
	if err != nil || left == nil {
		return err
	}
	del, ok := drv.(storage.Deleter)
	if _, rest, err := children(ctx, drv, src); err != nil || len(rest) > 0 || !ok {
		return err
	}
	return del.Delete(ctx, src)
}

// trashItem puts one item in the trash. An item an earlier run had begun goes
// on under the key that run chose: a second key would leave the first half in
// the trash with no row to restore it by.
func (s *Service) trashItem(ctx context.Context, drv storage.Driver, op *Op, src string) (trash.Outcome, error) {
	if !trash.Supported(drv) {
		return trash.Put(ctx, drv, src) // refuses, in its own words
	}
	step := trashKey(src)
	key, err := s.itemStep(ctx, op, step)
	if err != nil {
		return trash.Outcome{}, err
	}
	if key == trashedMark {
		return trash.Outcome{}, errTrashedBefore
	}
	if key != "" {
		have, err := at(ctx, drv, key)
		if err != nil {
			return trash.Outcome{}, err
		}
		if have != nil {
			got, err := joinRest(ctx, drv, src, key, func() (string, error) {
				return "", errTrashedBefore
			})
			if err != nil {
				return trash.Outcome{}, err
			}
			return trash.Outcome{Key: got, Trashed: true, Files: 1}, nil
		}
		return trash.PutAt(ctx, drv, src, key)
	}
	key = trash.NewKey(path.Base(strings.TrimRight(src, "/")))
	if err := s.putItemStep(ctx, op, step, key); err != nil {
		return trash.Outcome{}, err
	}
	return trash.PutAt(ctx, drv, src, key)
}

// errTrashedBefore: an earlier run of the job put the item in the trash, and
// what stands at its name now is another one, which nobody asked to delete.
var errTrashedBefore = errors.New("ops: the item is in the trash already")

// trashedMark replaces the key in an item's step once its rows have followed.
const trashedMark = "done"

// putBackTrashed is for an item whose delete failed or was cancelled in the
// middle: what of it had moved goes back (trash.Undo), and what cannot is
// listed in the trash, where it can be restored (SyncLeft). On an object
// store the moved half was in no folder and in no list.
//
// Not when the server is stopping: the next start goes on with the delete.
func (s *Service) putBackTrashed(ctx context.Context, drv storage.Driver, op *Op, src string) {
	if Stopping(ctx) || !trash.Supported(drv) {
		return
	}
	off := context.WithoutCancel(ctx)
	key, err := s.itemStep(off, op, trashKey(src))
	if err != nil {
		slog.Warn("ops: read where a failed delete had moved its item", slog.Int64("op", op.ID),
			slog.String("src", src), slog.String("err", err.Error()))
		return
	}
	if key == "" || key == trashedMark {
		return
	}
	if ctx.Err() != nil {
		if err := s.putItemStep(off, op, cancelKey, trashedMark); err != nil {
			slog.Warn("ops: note that a delete was cancelled", slog.Int64("op", op.ID), slog.String("err", err.Error()))
		}
	}
	if left := trash.Undo(off, drv, src, key); s.dbsync != nil {
		s.dbsync.SyncLeft(off, op.StorageID, left)
	}
}

// noteTrashed writes that down.
func (s *Service) noteTrashed(ctx context.Context, op *Op, src string) {
	if err := s.putItemStep(ctx, op, trashKey(src), trashedMark); err != nil {
		slog.Warn("ops: note a trashed item", slog.Int64("op", op.ID), slog.String("err", err.Error()))
	}
}
