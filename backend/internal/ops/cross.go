package ops

// Cross-storage copy/move — the "copy in one depo, paste into another" gesture.
//
// The same-storage path hands the whole job to the driver: `Copier.Copy` and
// `Mover.Move` are one call each, and the driver does it server-side. Two
// storages have no such call — an S3 bucket cannot rename a file into an SFTP
// host — so the bytes have to travel through filex, and every question the
// driver used to answer for us has to be answered here instead:
//
//   - a directory is walked and rebuilt on the far side, one file at a time,
//     because `Copy` on a tree is a driver-side concept;
//   - the destination name is de-collided against the DESTINATION driver, not
//     the source (which is what `uniqueCopyDest` is doing with an empty `src`:
//     a self-copy is impossible across two storages, only a name clash is);
//   - the file's own mtime is carried over when the target driver can set one,
//     so a moved tree does not read as "everything changed just now" to the
//     next sync run;
//   - the write is verified by size before the source is touched, so a move
//     can never delete an original whose copy did not fully arrive;
//   - a link the source driver could not follow is left behind and NAMED,
//     never read, and a folder link that leads back into the tree being
//     carried is walked once and then refused (Skipped, below).
//
// ⚠ A cross-storage MOVE deletes the source outright — it does not go through
// the trash. That is the maintainer's call (2026-08-29): the point of moving between
// depolar is usually to free the first one, and a trashed copy would keep the
// bytes (and the quota) until the trash is emptied. The delete only runs after
// the destination has been written AND stat-verified — and not at all when the
// transfer left anything behind (crossTransfer): a move deletes only what it
// carried.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"strings"
	"sync/atomic"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/filesum"
	"github.com/brf-tech/filex/backend/internal/rowgate"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// skipName reports the entries a tree walk steps over: filex's own
// directories (syspath.IsDirName). They are storage-local by definition — a
// copied trash is not the destination's trash, version history is keyed by the
// SOURCE storage's node ids (`.versions/<id>/<n>`) and means nothing anywhere
// else, thumbnails are rebuilt on demand, and the desktop's open-with working
// copies belong to an editing session on one storage.
//
// ⚠ This used to be a two-name map of its own (trash, thumbs), so copying a
// storage root carried `.versions/` and `.filex-open/` across. The keep marker
// is still copied on purpose: on a blob-store destination it is what keeps a
// copied EMPTY folder in existence.
func skipName(name string) bool { return syspath.IsDirName(name) }

// TransferHooks let the caller mirror each finished step into whatever
// catalogue it keeps. Both are optional and are called only after the bytes
// are on the far side and verified.
//
// This exists so the agent/MCP surface and the queue can share ONE transfer
// engine. A second implementation of "walk a tree between two drivers" would
// drift — and the half that drifts is always the one nobody watches.
type TransferHooks struct {
	journal    *journal
	recovering bool
	// room is asked for each further stretch of a file whose size the source
	// does not know (boundSource).
	room func(more int64) error
	// Quota holds the transfer to somebody's quota (a job of the queue: its
	// transferRun's). nil asks nothing.
	Quota *TransferQuota
	OnDir func(src, dst string)
	// sum is the SHA-256 of the bytes that were carried, computed while they
	// were (internal/filesum); "" when it is not known.
	OnFile func(src, dst string, size int64, sum string)
	// OnBytes is told how many new bytes were read from a source file, while
	// they stream (issue #27). Unlike the two above it fires before
	// verification — it measures motion, not completion.
	OnBytes func(n int64)
	// Place, when set, is asked before an entry is carried: src is where it
	// is, dst where the walk would put it. It answers where it goes instead
	// (a folder's children follow it), or carry false for "not this one": the
	// caller has settled the entry itself. An error is this entry's failure
	// and goes to Failed. Without it every entry goes to dst.
	Place func(ctx context.Context, src, dst string, o storage.Object) (to string, carry bool, err error)
	// Failed, when set, is told of an entry that could not be carried, and
	// answers nil to go on with the next one or an error to stop. Without it
	// the first failure ends the transfer - what a move needs, which must not
	// delete a source it carried half of.
	//
	// ⚠ Never asked once ctx has ended: a cancelled transfer is not a list of
	// files that failed.
	Failed func(ctx context.Context, src, dst string, o storage.Object, err error) error
}

// failed settles err, the failure of the entry at src: nil means the walk
// goes on without it.
func (h TransferHooks) failed(ctx context.Context, src, dst string, o storage.Object, err error) error {
	if err == nil || h.Failed == nil || ctx.Err() != nil {
		return err
	}
	// Failed already said stop, further down: it is asked once.
	var stop *walkStopped
	if errors.As(err, &stop) {
		return err
	}
	if err := h.Failed(ctx, src, dst, o, err); err != nil {
		return &walkStopped{err}
	}
	return nil
}

// walkStopped is an error Failed answered: the whole walk ends with it.
type walkStopped struct{ error }

func (e *walkStopped) Unwrap() error { return e.error }

// place is Place, or dst without one. carry false with a nil error: settled,
// or failed and passed over.
func (h TransferHooks) place(ctx context.Context, src, dst string, o storage.Object) (string, bool, error) {
	if h.Place == nil {
		return dst, true, nil
	}
	to, carry, err := h.Place(ctx, src, dst, o)
	if err != nil {
		return "", false, h.failed(ctx, src, dst, o, err)
	}
	return to, carry, nil
}

// ErrReservedName is what Failed is told for a folder that has one of filex's
// own names (skipName): the walk steps over it on every transfer, and a
// caller that lists what it left behind hears of it.
var ErrReservedName = errors.New("the folder has one of filex's own names")

// Skipped is one entry inside a transferred folder that was deliberately NOT
// carried, and why.
//
// ⚠⚠ Why a transfer skips at all, measured 2026-09-21 against this code before
// the rule existed (a `local` source, follow_symlinks off, copying a folder
// holding one link of each kind to a second storage):
//
//	broken link            the WHOLE copy failed: read "tree/broken": not found
//	link out of the root   the WHOLE copy failed: symlink target is outside…
//	`cycle -> .`           41 nested duplicate folders written into the
//	                       destination, THEN failed: too many levels of links
//	unresolved link, on a  "ok" — and the bytes of the file the link pointed
//	source whose Read      at, outside the storage, sitting in the destination
//	follows it (sftp, ftp)
//
// The local driver's Read refuses an out-of-root link, which is why the second
// row failed instead of leaking; a remote driver's Read is the SERVER opening
// the path, and a server follows links wherever its account can read. So the
// rule cannot be "Read will say no": a link the driver did not resolve is
// never opened here at all, whatever the driver would do with it.
//
// Skip, don't fail — the rule the same-storage folder copy already follows
// (local.Driver.copyTree): one link nobody can follow must not cost the other
// nine hundred and ninety-nine files. Unlike that copy, this one SAYS what it
// left behind — the op row ends `partial` with the list (Service.execute), and
// a move keeps its source (crossTransfer).
type Skipped struct {
	// Path is the entry's source path, storage-relative.
	Path string `json:"path"`
	// Reason is the source driver's own link state (storage.LinkBroken,
	// LinkOutsideRoot, LinkUnresolved), or SkipCycle / SkipTooDeep.
	Reason string `json:"reason"`
}

// Reasons a transfer gives that are not a driver's link state.
const (
	// SkipCycle — a folder link whose target this walk has already carried
	// once (storage.CycleGuard). Its content is at the destination, reached
	// through the first link; walking it again would only nest copies.
	SkipCycle = "cycle"
	// SkipTooDeep — a folder more than storage.MaxWalkDepth levels below the
	// one being carried. ⚠ This one CAN hold real data nobody linked, which
	// is the reason a move keeps its source when anything was skipped.
	SkipTooDeep = "too_deep"
	// skipLink is a KindSymlink a driver reported without saying why.
	skipLink = "link"
)

// SkipsError is a transfer that finished and left entries behind. It is an
// error so that a caller cannot mistake it for a clean success by ignoring
// it; errors.As tells it apart from a failure.
type SkipsError struct {
	Skipped []Skipped
	// SourceKept is set by a MOVE that did not delete its source because of
	// the entries above (crossTransfer).
	SourceKept bool
}

// skipsShown bounds how many entries the message names; the rest are counted.
// The message is the op row's error column and a toast — a thousand broken
// links must not become a thousand-line toast.
const skipsShown = 5

func (e *SkipsError) Error() string {
	var b strings.Builder
	n := len(e.Skipped)
	noun := "entries were"
	if n == 1 {
		noun = "entry was"
	}
	if e.SourceKept {
		fmt.Fprintf(&b, "copied, but the source was kept: %d %s not carried, and a move deletes only what it carried - ", n, noun)
	} else {
		fmt.Fprintf(&b, "copied, but %d %s left out: ", n, noun)
	}
	for i, s := range e.Skipped {
		if i == skipsShown {
			fmt.Fprintf(&b, ", and %d more", n-skipsShown)
			break
		}
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%q (%s)", s.Path, skipReasonText(s.Reason))
	}
	return b.String()
}

// skipReasonText is the reason in the words the person reads.
func skipReasonText(reason string) string {
	switch reason {
	case storage.LinkBroken:
		return "a broken link"
	case storage.LinkOutsideRoot:
		return "a link pointing outside the storage"
	case storage.LinkUnresolved:
		return "a link this storage does not follow"
	case SkipCycle:
		return "a folder link back into what was already copied"
	case SkipTooDeep:
		return fmt.Sprintf("more than %d folders deep", storage.MaxWalkDepth)
	default:
		return "a link filex cannot follow"
	}
}

// Transfer copies `src` (a file or a whole directory) from one storage driver
// to `dst` on another, verifying every file on arrival. What it deliberately
// did not carry comes back in the list (see Skipped); an error means the
// transfer itself failed.
//
// It does not delete anything: a move is this call followed by the caller's own
// delete, which is the order that makes a failed transfer harmless — and a
// caller that deletes must not do so while the list is non-empty.
func Transfer(ctx context.Context, srcDrv, dstDrv storage.Driver, src, dst string, hooks TransferHooks) ([]Skipped, error) {
	wr, ok := dstDrv.(storage.Writer)
	if !ok {
		return nil, errors.New("destination storage is not writable")
	}
	stat, err := srcDrv.Stat(ctx, src)
	if err != nil {
		return nil, err
	}
	switch stat.Kind {
	case storage.KindDirectory:
		var skipped []Skipped
		err := transferDir(ctx, srcDrv, dstDrv, wr, src, dst, hooks, storage.NewCycleGuard(), 0, &skipped)
		return skipped, err
	case storage.KindSymlink:
		// ⚠ The ONE thing asked for is a link nobody can follow. Skipping it
		// would answer "done" for a transfer that carried nothing; "skip,
		// don't fail" is about the neighbours, and here there are none.
		return nil, fmt.Errorf("%q is %s and was not copied", src, skipReasonText(linkReason(stat)))
	}
	return nil, queueFile(ctx, srcDrv, dstDrv, wr, src, dst, stat, hooks)
}

// linkReason is the driver's own word for why an entry stayed a link.
func linkReason(o storage.Object) string {
	if r := o.Metadata[storage.MetaLinkState]; r != "" {
		return r
	}
	return skipLink
}

// UniqueDest resolves a non-colliding destination on `drv` — `name-copy`,
// `name-copy-2`, … — so a paste never overwrites what is already there.
// It fails with ErrNoFreeName rather than ever returning a taken name; taken
// adds checks the driver cannot make (see Taken).
func UniqueDest(ctx context.Context, drv storage.Driver, dst string, taken ...Taken) (string, error) {
	return uniqueCopyDest(ctx, drv, "", dst, taken...)
}

// UniqueDestNumbered is UniqueDest for a second DOCUMENT rather than a copy:
// `dst` when nothing holds it, else `name (2).ext`, `name (3).ext`, … — the
// numbering the New document dialog suggests for a name already taken. A
// draft saved beside a file of its name lands there (issue #71). Same rules,
// same Taken checks, same ErrNoFreeName as UniqueDest; only the spelling
// differs.
func UniqueDestNumbered(ctx context.Context, drv storage.Driver, dst string, taken ...Taken) (string, error) {
	return uniqueDest(ctx, drv, "", dst, numberedName, taken...)
}

// MoveDest is where a same-storage move of `src` to `dst` lands: `dst` when
// nothing holds it, a free name beside it when something does, and `src`
// itself when the move would put the item back where it already is.
//
// ⚠⚠ The one rule for every same-storage move — the queued worker and the
// manager's synchronous `?action=move` both call it. A driver's Move onto an
// occupied path REPLACES what is there (a local rename does, and so does an
// object store's copy-then-delete), and neither caller checked: measured
// 2026-09-14, moving `a.txt` into a folder holding an `a.txt` finished `ok`
// and the file that had been there was gone, not even in the trash. A copy and
// a cross-storage move already kept both; this makes the same-storage move
// agree with them rather than invent a third behaviour.
func MoveDest(ctx context.Context, drv storage.Driver, src, dst string, taken ...Taken) (string, error) {
	if normOpPath(src) == normOpPath(dst) {
		return src, nil
	}
	return uniqueCopyDest(ctx, drv, src, dst, taken...)
}

// MovedAwaySync is what a DBSync adds to finish a move to another storage
// (handlers.Manager does): once the source is deleted, the access written
// about it - the folder grants at its path and below - is removed with it and
// written to the audit log (task #403). Left on the path, a grant reached
// whatever took the old name next; the source row's shares, comments and stars
// already went with the row.
type MovedAwaySync interface {
	SyncMovedAway(ctx context.Context, srcStorageID int64, src string, dstStorageID int64, dst string)
}

// isCross reports whether this op's two ends live in different storages.
func (s *Service) isCross(op *Op) bool {
	return op.DestStorageID != 0 && op.DestStorageID != op.StorageID
}

// crossTransfer runs one queued source through Transfer, mirrors the result
// into the DB cache, and — when `move` is set — removes the source afterwards.
//
// A move ends by deleting the source under the source storage's row gate. It
// does not start while a judgement of the source storage holds that gate
// (errSourceJudged, before a byte travels: execute puts the row back, as a
// lane does at the claim, gate_lane.go); once the bytes are on the far side,
// it waits for the gate on the job's own context (rowgate.ChangeCtx), so a
// Cancel while it waits keeps the source and ends the job. It is not put back
// there: a second run would copy the item again, beside the first copy.
func (s *Service) crossTransfer(ctx context.Context, srcDrv, dstDrv storage.Driver, op *Op, src string, move bool) error {
	j := &journal{s: s, op: op}
	// The destination a run chose is the job's for good: a run that carries
	// on writes into it again instead of picking a `-copy` beside it.
	dst, err := j.get(ctx, "root:"+src)
	if err != nil {
		return err
	}
	recovering := dst != ""
	if recovering && move {
		removing, err := j.get(ctx, "remove:"+src)
		if err != nil {
			return err
		}
		if removing != "" {
			_, err := srcDrv.Stat(ctx, src)
			switch {
			case storage.Gone(err):
				// The removal had finished; only what follows it is left.
				if _, err := dstDrv.Stat(ctx, dst); err != nil {
					return err
				}
				return s.removeTransferred(ctx, srcDrv, op, src, dst, nil)
			case err != nil:
				return err
			}
			// The removal stopped part-way (a folder on an object store goes
			// object by object). The source was carried whole and verified
			// before it began: what is left of it is walked again against
			// the journal - nothing it verified is read or written again -
			// and removed at the job's end like any other.
		}
	}
	// The name it arrives at is this job's until its rows are written
	// (PickName): nothing else in filex is given it, and nothing is renamed
	// away from it half-written.
	arrived := func() {}
	if recovering {
		if arrived, err = writehook.Onto(ctx, writehook.TurnWait, op.DestStorageID, dst); err != nil {
			return err
		}
		if s.leftTo(ctx, dstDrv, op.DestStorageID, dst) {
			arrived()
			recovering = false
		}
	}
	if !recovering {
		dst, arrived, err = PickName(ctx, op.DestStorageID, "", func(taken Taken) (string, error) {
			return UniqueDest(ctx, dstDrv, joinIntoDir(op.Dest, src), taken, s.rowTaken(ctx, op.DestStorageID))
		})
	}
	if err != nil {
		return err
	}
	defer arrived()
	if !recovering {
		if err := j.put(ctx, "root:"+src, dst); err != nil {
			return err
		}
	}
	if move && rowgate.Judged(op.StorageID) {
		return errSourceJudged
	}
	// The job has started: its turn at the source's gate is over (the copy
	// takes no gate, and the source delete waits for it on its own, counted
	// among the changes waiting: rowgate.FencedChangeCtx).
	s.endTurn(op.ID)
	var before storage.Object
	if move {
		before, err = srcDrv.Stat(ctx, src)
		if err != nil {
			return err
		}
	}
	j.files = s.newFilePool(ctx, op.transfer.handle)
	hooks := TransferHooks{journal: j, recovering: recovering, Quota: op.transfer.quota}
	if s.dbsync != nil {
		// On the job's context, not the pool's: a file that landed is
		// mirrored even when a sibling's failure has ended the pool's.
		mirror := func(ctx context.Context, a, b string) {
			op.transfer.mirror.Lock()
			defer op.transfer.mirror.Unlock()
			s.dbsync.SyncCopyAcross(ctx, op.StorageID, a, op.DestStorageID, b)
		}
		hooks.OnDir = func(a, b string) { mirror(ctx, a, b) }
		hooks.OnFile = func(a, b string, size int64, sum string) {
			mirror(db.WithWrittenDigest(ctx, b, size, sum), a, b)
		}
	}
	if lp := s.liveFor(op.ID); lp != nil {
		hooks.OnBytes = func(n int64) { lp.done.Add(n) }
	}
	skipped, err := Transfer(j.files.ctx, srcDrv, dstDrv, src, dst, hooks)
	if werr := j.files.wait(); werr != nil {
		// The first file that failed is what stopped the walk.
		err = werr
	}
	if err != nil {
		return err
	}
	if len(skipped) > 0 {
		// ⚠⚠ A move deletes only what it carried, and the delete below is one
		// call on the whole tree — there is no "everything except these". A
		// piecemeal delete is NOT the way out: removing the carried files one
		// by one would follow the in-root folder links the walk went through
		// and delete the files at their REAL location, outside the tree being
		// moved. So the whole source stays and the row says why; the copy at
		// the destination is complete, and deleting the source is the
		// person's call once they have seen the list. (A skipped link carries
		// no bytes of its own, but a SkipTooDeep folder does.)
		return &SkipsError{Skipped: skipped, SourceKept: move}
	}

	if !move {
		return nil
	}
	// Removed at the job's end, once every source was carried (execute): a
	// paused or cancelled move has removed nothing.
	op.transfer.removals = append(op.transfer.removals, removal{src: src, dst: dst, before: before})
	return nil
}
func (s *Service) removeTransferred(ctx context.Context, srcDrv storage.Driver, op *Op, src, dst string, before *storage.Object) error {
	del, ok := srcDrv.(storage.Deleter)
	if !ok {
		return fmt.Errorf("copied to destination, but the source storage cannot delete %q - remove it by hand", src)
	}
	// The bytes, then the rows, under the source storage's row gate
	// (internal/rowgate, issue #201): a scan between the two would drop the
	// rows on its own, and the hard delete's bookkeeping would find nothing.
	// Waited for on the job's context: a Cancel while a judgement holds the
	// gate keeps the source (sec055). A folder on an object store is deleted
	// object by object: it fences its prefix instead of holding the source
	// storage's whole scan off (storage.FenceAt, rowgate.FencedChangeCtx).
	named, err := writehook.Names(ctx, writehook.TurnWait, op.StorageID, src)
	if err != nil {
		return fmt.Errorf("copied to destination, but deleting the source failed: %w", err)
	}
	defer named()
	if err := rowgate.FencedChangeCtx(ctx, op.StorageID, storage.FenceAt(ctx, srcDrv, src),
		func() error {
			if before == nil {
				if _, err := srcDrv.Stat(ctx, src); storage.Gone(err) {
					return nil
				}
				return errors.New("source reappeared")
			}
			now, err := srcDrv.Stat(ctx, src)
			if err != nil {
				return err
			}
			if now.Kind != before.Kind || now.Size != before.Size || now.Etag != before.Etag || !now.Mtime.Equal(before.Mtime) {
				return fmt.Errorf("source changed during move: %q", src)
			}
			// Recorded before the first byte goes: a run that stops in the
			// middle of the delete is finished by the next (crossTransfer).
			if err := (&journal{s: s, op: op}).put(ctx, "remove:"+src, dst); err != nil {
				return err
			}
			return del.Delete(ctx, src)
		},
		func() {
			if s.dbsync != nil {
				// The grants first: the hard delete's DeleteRows would
				// remove them as a purge, and the audit log would not say
				// where the item went (task #403). The apps' per-file
				// records too, which go to where the item landed (task
				// #425).
				if ma, ok := s.dbsync.(MovedAwaySync); ok {
					ma.SyncMovedAway(ctx, op.StorageID, src, op.DestStorageID, dst)
				}
				s.dbsync.SyncHardDelete(ctx, op.StorageID, src)
			}
		},
	); err != nil {
		return fmt.Errorf("copied to destination, but deleting the source failed: %w", err)
	}
	return nil
}

// transferDir rebuilds a whole subtree on the destination driver.
//
// Directories are created before their contents (an object store's Mkdir may
// be a no-op, which is fine — the file writes create the prefix) and empty
// folders survive the trip, because a folder the user made is part of what
// they are moving.
//
// depth is srcDir's depth below the folder Transfer was asked to carry (0).
// What the walk refuses goes into *skipped; see Skipped for the rules.
func transferDir(ctx context.Context, srcDrv, dstDrv storage.Driver, wr storage.Writer, srcDir, dstDir string, hooks TransferHooks, guard *storage.CycleGuard, depth int, skipped *[]Skipped) error {
	if hooks.journal != nil && hooks.journal.files.handle.pausing.Load() {
		return errPausing
	}
	if mk, ok := dstDrv.(storage.Mkdirer); ok {
		if err := mk.Mkdir(ctx, dstDir); err != nil && !errors.Is(err, storage.ErrUnsupported) {
			return fmt.Errorf("mkdir %q: %w", dstDir, err)
		}
	}
	if hooks.OnDir != nil {
		hooks.OnDir(srcDir, dstDir)
	}
	objs, err := srcDrv.List(ctx, srcDir)
	if err != nil {
		return hooks.failed(ctx, srcDir, dstDir, storage.Object{Path: srcDir, Name: path.Base(srcDir), Kind: storage.KindDirectory}, err)
	}
	for _, o := range objs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if skipName(o.Name) {
			if hooks.Failed != nil {
				if err := hooks.failed(ctx, path.Join(srcDir, o.Name), path.Join(dstDir, o.Name), o, ErrReservedName); err != nil {
					return err
				}
			}
			continue
		}
		// ⚠ Drivers differ on whether Object.Path is storage-relative or bare;
		// rebuild it from the directory we asked for so both shapes agree.
		childSrc := path.Join(srcDir, o.Name)
		childDst := path.Join(dstDir, o.Name)
		// ⚠ The storage named this entry and could not describe it: its kind may
		// be a guess, its size is not known and what is below it cannot be
		// listed. It is not carried, and it is no skip either: the transfer
		// fails, so a move deletes nothing.
		if why := o.Unanswered(); why != "" {
			if err := hooks.failed(ctx, childSrc, childDst, o, fmt.Errorf("list %q: %s", childSrc, why)); err != nil {
				return err
			}
			continue
		}
		switch o.Kind {
		case storage.KindSymlink:
			// ⚠⚠ Never Read. A driver reports an entry as KindSymlink precisely
			// when it did NOT resolve it — broken, out of the root, or a remote
			// link it will not vouch for — and a remote driver's Read follows
			// it anyway, server side (see Skipped for what that pulled in).
			*skipped = append(*skipped, Skipped{Path: childSrc, Reason: linkReason(o)})
			continue
		case storage.KindDirectory:
			// The same guard every other recursive walk carries (sync/poll.go,
			// storage/kindscan.go, progress.go): a followed folder link names
			// its real target, so `cycle -> .` is walked once and then refused
			// instead of nesting a copy per level until the OS gives up.
			if !guard.Enter(o, depth+1) {
				reason := SkipCycle
				if depth+1 >= storage.MaxWalkDepth {
					reason = SkipTooDeep
				}
				*skipped = append(*skipped, Skipped{Path: childSrc, Reason: reason})
				continue
			}
			to, carry, err := hooks.place(ctx, childSrc, childDst, o)
			if err != nil {
				return err
			}
			if !carry {
				continue
			}
			err = transferDir(ctx, srcDrv, dstDrv, wr, childSrc, to, hooks, guard, depth+1, skipped)
			if err = hooks.failed(ctx, childSrc, to, o, err); err != nil {
				return err
			}
			continue
		}
		// A file — including a link the driver FOLLOWED (in-root, or
		// follow_symlinks on), which it reports as the file it points at and
		// which is carried by value, as the same-storage copy does.
		to, carry, err := hooks.place(ctx, childSrc, childDst, o)
		if err != nil {
			return err
		}
		if !carry {
			continue
		}
		err = queueFile(ctx, srcDrv, dstDrv, wr, childSrc, to, o, hooks)
		if err = hooks.failed(ctx, childSrc, to, o, err); err != nil {
			return err
		}
	}
	return nil
}

// transferFile streams one file's bytes to the destination driver and verifies
// what landed there.
func transferFile(ctx context.Context, srcDrv, dstDrv storage.Driver, wr storage.Writer, src, dst string, stat storage.Object, hooks TransferHooks) error {
	release, err := hooks.Quota.hold(ctx, src, stat.Size)
	if err != nil {
		return err
	}
	room, done := hooks.Quota.roomFor(ctx, src, stat)
	var refused atomic.Pointer[error]
	if room != nil {
		// Kept as it was said: a driver may put the reader's error in words
		// of its own.
		hooks.room = func(more int64) error {
			err := room(more)
			if err != nil {
				refused.Store(&err)
			} else {
				refused.Store(nil)
			}
			return err
		}
	}
	var began atomic.Bool
	report := hooks.OnBytes
	hooks.OnBytes = func(n int64) {
		began.Store(true)
		if report != nil {
			report(n)
		}
	}
	_, _, err = carryFile(ctx, srcDrv, dstDrv, wr, src, dst, stat, hooks, false)
	release()
	done()
	if err == nil {
		return nil
	}
	if began.Load() {
		// A half file under its real name reads as the whole one.
		dropPartial(ctx, dstDrv, dst)
	}
	if why := refused.Load(); why != nil {
		return *why
	}
	return err
}

// dropPartial removes what a failed write left at dst, also when it failed
// because ctx ended.
func dropPartial(ctx context.Context, drv storage.Driver, dst string) {
	del, ok := drv.(storage.Deleter)
	if !ok {
		return
	}
	if err := del.Delete(context.WithoutCancel(ctx), dst); err != nil && !errors.Is(err, storage.ErrNotFound) {
		slog.Debug("ops: remove a half-written transfer file", slog.String("path", dst), slog.String("err", err.Error()))
	}
}

// carryFile is transferFile returning what the destination says about the
// file it wrote. With restat it asks again once the file's timestamp is set,
// so the journal records what a later Stat will answer. sum is the SHA-256 of
// what it carried.
func carryFile(ctx context.Context, srcDrv, dstDrv storage.Driver, wr storage.Writer, src, dst string, stat storage.Object, hooks TransferHooks, restat bool) (got storage.Object, sum string, err error) {
	rc, err := srcDrv.Read(ctx, src)
	if err != nil {
		return storage.Object{}, "", fmt.Errorf("read %q: %w", src, err)
	}
	rc = CountBytes(boundSource(rc, stat.Size, hooks.room), hooks.OnBytes)
	wctx, werr := filesum.WriteWithMime(ctx, wr, dst, rc, stat.Size, stat.Mime)
	cerr := rc.Close()
	if werr != nil {
		return storage.Object{}, "", fmt.Errorf("write %q: %w", dst, werr)
	}
	if cerr != nil && !errors.Is(cerr, io.EOF) {
		return storage.Object{}, "", fmt.Errorf("read %q: %w", src, cerr)
	}

	// Verify before anyone deletes anything. A driver that accepted the write
	// and stored fewer bytes is exactly the failure a move must not turn into
	// data loss, and it is cheap to catch: one Stat.
	var serr error
	if got, serr = dstDrv.Stat(ctx, dst); serr != nil {
		return storage.Object{}, "", fmt.Errorf("wrote %q but could not verify it: %w", dst, serr)
	}
	// ⚠ Only a size the source declared. A source that does not know its
	// size says 0 (a WebDAV server that sends no getcontentlength), and the
	// bytes it then streams are what the file is.
	if stat.Size > 0 && got.Size != stat.Size {
		return storage.Object{}, "", fmt.Errorf("destination %q is %d bytes, source is %d - transfer incomplete", dst, got.Size, stat.Size)
	}

	sum = db.WrittenDigest(wctx, dst, got.Size)

	// Carry the file's own timestamp where the target can hold one. Best
	// effort by design: a driver without SetMtime is not a failed transfer.
	if t, ok := dstDrv.(storage.Toucher); ok && !stat.Mtime.IsZero() {
		if t.SetMtime(ctx, dst, stat.Mtime) == nil && restat {
			if again, err := dstDrv.Stat(ctx, dst); err == nil {
				got = again
			}
		}
	}

	hooks.Quota.landedOwn(ctx, src, got.Size)
	if hooks.OnFile != nil {
		hooks.OnFile(src, dst, got.Size, sum)
	}
	return got, sum, nil
}

func queueFile(ctx context.Context, a, b storage.Driver, w storage.Writer, src, dst string, st storage.Object, h TransferHooks) error {
	if h.journal != nil {
		return h.journal.file(ctx, a, b, w, src, dst, st, h)
	}
	return transferFile(ctx, a, b, w, src, dst, st, h)
}
