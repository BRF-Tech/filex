package filesync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"

	"github.com/brf-tech/filex/backend/internal/localname"
)

// ── the moves go first ───────────────────────────────────────────────────
//
// A pass begins by asking the server for every move that was made in the
// window (opsfile.go), in order, and carries the pair's memory of the item
// along: its rows in the baseline, its name pairing. Only then are the two
// sides compared, and by then the item is in the same place on both: what else
// changed in it, on either side, is an ordinary change.
//
// A move the server cannot make right now is stepped over. Until it is made,
// the pass looks at neither its old place nor its new one (waiting): there the
// two sides differ on purpose.

// What Move answers a move it did not make with. Any other error is one with
// no answer of the server behind it, and ends the pass.
var (
	// ErrNameTaken: something has that name there.
	ErrNameTaken = errors.New("the name is taken on the server")
	// ErrBlocked: not now - the file is locked, the storage failed.
	ErrBlocked = errors.New("the server could not do it now")
)

// withWork runs a pass under the work lock (lockWork), with what waits read
// and settled.
func (e *Engine) withWork(ctx context.Context) (func(), error) {
	if err := e.takeWork(ctx); err != nil {
		return nil, err
	}
	return func() {
		if e.work != nil {
			e.work()
			e.work = nil
		}
	}, nil
}

func (e *Engine) takeWork(ctx context.Context) error {
	release, err := e.Store.lockWork(ctx, e.Pair.ID, passWait)
	if err != nil {
		return err
	}
	st, err := e.Store.loadOps(e.Pair)
	if err == nil && !e.Pair.File {
		err = e.Store.settleDisk(e.Pair, st)
	}
	if err != nil {
		release()
		return err
	}
	e.work, e.ops = release, st
	return nil
}

// awayFromDisk runs f, which waits for the server, with the pair's folder let
// go of. moved reports that something was moved in it meanwhile: a picture of
// it from before is no good any more.
func (e *Engine) awayFromDisk(ctx context.Context, f func() error) (moved bool, err error) {
	if e.work == nil {
		return false, f()
	}
	gen := e.ops.Gen
	e.work()
	e.work = nil
	ferr := f()
	// ⚠ Not ctx: the pass still has its ledger to write when it was stopped.
	if err := e.takeWork(context.WithoutCancel(ctx)); err != nil {
		return true, errors.Join(ferr, err)
	}
	if e.names != nil {
		e.loadNames()
	}
	return e.ops.Gen != gen, ferr
}

// noteAway remembers that the server was not there, or - full - that a pass
// has looked at everything since.
func (e *Engine) noteAway(away bool) {
	if e.ops == nil || e.ops.Away == away {
		return
	}
	e.ops.Away = away
	if err := e.Store.saveOps(e.Pair, e.ops); err != nil {
		e.logf("!! what waits to be sent was not written down: %v", err)
	}
}

// answered reports whether err is the server's own word, not a line that is
// down.
func answered(err error) bool {
	return errors.Is(err, ErrRefused) || errors.Is(err, ErrRemoteNotFound)
}

// noteListing writes down what a listing of the pair's own folder that failed
// says about this account.
func (e *Engine) noteListing(err error) {
	switch {
	case e.notes != nil && e.notes.refused:
		e.noteRefused()
	case err != nil && !answered(err) && !errors.Is(err, context.Canceled) && (e.StopOn == nil || !e.StopOn(err)):
		e.noteAway(true)
	}
}

// tellAway writes down how a change of the time without a server ended, when
// it did not end as the person left it.
func (e *Engine) tellAway(a Action, known bool, side string) {
	if e.ops == nil || !e.ops.Away || a.Mixed {
		return
	}
	p := OpProblem{Path: e.names.remoteRel(a.Rel), At: e.now().UTC()}
	switch {
	case a.Kind == ActionConflict && side != "":
		p.Code, p.Name = ProblemBothKept, path.Base(side)
	case a.Kind == ActionDownload && a.LocalSig == "" && known && !isKeyFile(a.Rel):
		p.Code = ProblemCameBack
	case a.Kind == ActionUpload && a.RemoteSig == "" && known:
		p.Code = ProblemKeptEdit
	default:
		return
	}
	e.ops.problem(p)
	if err := e.Store.saveOps(e.Pair, e.ops); err != nil {
		e.logf("!! what waits to be sent was not written down: %v", err)
	}
}

// tellNotDeleted writes down that the server refused a deletion made while it
// was away. false: it was made since, and is tried again like before. A folder
// refused for something in it is said by that alone.
func (e *Engine) tellNotDeleted(a Action) bool {
	if e.ops == nil || !e.ops.Away {
		return false
	}
	p := OpProblem{Path: e.names.remoteRel(a.Rel), Code: ProblemDeleteRefused, At: e.now().UTC()}
	for _, o := range e.ops.Problems {
		if o.Code == p.Code && at(o.Path, p.Path) {
			return true
		}
	}
	e.ops.problem(p)
	if err := e.saveOps(); err != nil {
		e.logf("!! what waits to be sent was not written down: %v", err)
	}
	return true
}

// touch reports whether two moves touch the same item, or one an item the
// other is in.
func touch(a, b Intent) bool {
	for _, x := range []string{a.From, a.To} {
		for _, y := range []string{b.From, b.To} {
			if at(x, y) || at(y, x) {
				return true
			}
		}
	}
	return false
}

// sendMoves has the server make the moves waiting, and base follow them. It
// returns the folders a targeted pass is to look at because of them. An error
// means that the pass cannot go on.
func (e *Engine) sendMoves(ctx context.Context, base Baseline) ([]string, error) {
	if len(e.ops.Intents) == 0 {
		return nil, nil
	}
	// Is anybody there? Asked with the folder let go of: this is where a pass
	// without a server ends, after as long as that takes.
	if _, err := e.awayFromDisk(ctx, func() error {
		_, err := e.listener().List(ctx, e.Pair.Remote)
		return err
	}); err != nil && !errors.Is(err, ErrRemoteNotFound) {
		e.noteListing(err)
		return nil, err
	}
	var dirs []string
	var stuck []Intent
	for i := 0; i < len(e.ops.Intents); {
		in := e.ops.Intents[i]
		waits := false
		for _, s := range stuck {
			waits = waits || touch(in, s)
		}
		if waits {
			i++
			continue
		}
		done, err := e.moveOne(ctx, i, base)
		if err != nil {
			return dirs, err
		}
		if !done {
			stuck = append(stuck, e.ops.Intents[i])
			i++
			continue
		}
		dirs = append(dirs, parentDir(in.From), parentDir(in.To))
		if in.Dir {
			dirs = append(dirs, in.To)
		}
	}
	return dirs, nil
}

func (e *Engine) saveOps() error { return e.Store.saveOps(e.Pair, e.ops) }

func (e *Engine) far(rel string) string { return joinRemote(e.Pair.Remote, rel) }

// look finds the server's item rel in its folder's listing; nil when it, or
// the folder, is not there.
func (e *Engine) look(ctx context.Context, rel string) (*ListedFile, *Listing, error) {
	l, err := e.listener().List(ctx, e.far(parentDir(rel)))
	if errors.Is(err, ErrRemoteNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for i := range l.Files {
		if l.Files[i].Basename == path.Base(rel) {
			return &l.Files[i], l, nil
		}
	}
	return nil, l, nil
}

func sigOfListed(f *ListedFile) string {
	if f == nil {
		return ""
	}
	return Node{IsDir: f.IsDir, Size: f.Size, ModMillis: f.LastModified}.Signature()
}

// sigsAt are the signatures of the server's item rel ("") and of everything in
// it, by its path there.
func (e *Engine) sigsAt(ctx context.Context, rel string, f *ListedFile) (map[string]string, error) {
	out := map[string]string{"": sigOfListed(f)}
	if !f.IsDir {
		return out, nil
	}
	in, err := WalkRemote(ctx, e.API, e.far(rel), nil)
	if err != nil {
		return nil, err
	}
	for r, n := range in {
		if n.Err == nil {
			out[r] = n.Signature()
		}
	}
	return out, nil
}

// moveOne has the server make the move at i. done: it is off the list. An
// error ends the pass; the list then says how far this one came.
func (e *Engine) moveOne(ctx context.Context, i int, base Baseline) (done bool, err error) {
	in := &e.ops.Intents[i]
	if in.State == intentThere {
		return e.finishMove(i) // only the name here was left
	}
	wait := func(code string, why error) (bool, error) {
		in.Tries++
		in.Code, in.LastErr = code, why.Error()
		e.logf("~~ %s -> %s waits: %v", in.From, in.To, why)
		return false, e.saveOps()
	}
	// The answer the server gave instead of doing something.
	turned := func(err error) (bool, error) {
		switch {
		case errors.Is(err, ErrRefused):
			return e.undoMove(i)
		case errors.Is(err, ErrBlocked) || errors.Is(err, ErrNameTaken) || errors.Is(err, ErrRemoteNotFound):
			return wait(ProblemBusy, err)
		}
		return false, err
	}

	for try := 0; ; try++ {
		src, _, err := e.look(ctx, in.From)
		if err != nil {
			return turned(err)
		}
		if src != nil && in.ID != 0 && src.ID != 0 && src.ID != in.ID {
			src = nil // another item has the name now
		}
		dst, dstDir, err := e.look(ctx, in.To)
		if err != nil {
			return turned(err)
		}
		if src == nil {
			// ⚠ Asked before, and stopped before the answer was written down.
			mine := dst != nil && in.State == intentSending && (in.ID == 0 || in.ID == dst.ID)
			if mine {
				return e.moved(ctx, i, base, dst, map[string]string{"": in.Sig})
			}
			// Deleted or moved there. What is here follows by its content: an
			// unchanged one goes, an edited one is sent again (Plan).
			e.logf("~~ %s is not on the server any more", in.From)
			moveRows(base, in.FromHere, in.ToHere, in.Inner, nil, nil)
			e.ops.problem(OpProblem{Path: in.To, From: in.From, Code: ProblemGone, At: e.now().UTC()})
			return e.moveOver(i, base)
		}
		if src.Err != nil {
			return wait(ProblemBusy, src.Err)
		}

		if dst != nil && (dst.ID == 0 || dst.ID != src.ID) {
			free := false
			if in.Replaces {
				if free, err = e.untouched(ctx, in, dst, base); err != nil {
					return turned(err)
				}
			}
			if free {
				e.logf("x> %s  (replaced here)", in.To)
				if err := e.API.Remove(ctx, e.far(in.To)); err != nil {
					return turned(err)
				}
			} else if err := e.anotherName(i, dstDir); err != nil {
				return false, err
			}
		}
		if dstDir == nil {
			again, err := e.makeFolders(ctx, parentDir(in.To))
			if err != nil {
				return turned(err)
			}
			if _, had := base[parentDir(in.ToHere)]; had && again {
				e.ops.problem(OpProblem{Path: in.To, From: in.From, Name: parentDir(in.To), Code: ProblemFolderBack, At: e.now().UTC()})
			}
		}

		pre, err := e.sigsAt(ctx, in.From, src)
		if err != nil {
			return turned(err)
		}
		in.State, in.ID, in.Sig = intentSending, src.ID, sigOfListed(src)
		if err := e.saveOps(); err != nil {
			return false, err
		}
		opStep("before send")
		e.logf("m> %s -> %s", in.From, in.To)
		err = e.API.Move(ctx, e.far(in.From), e.far(in.To))
		opStep("after send")
		if err == nil {
			now, _, err := e.look(ctx, in.To)
			if err != nil {
				return turned(err)
			}
			if now == nil || in.ID != 0 && now.ID != 0 && now.ID != in.ID {
				return wait(ProblemBusy, fmt.Errorf("the server did not put it at %s", in.To))
			}
			return e.moved(ctx, i, base, now, pre)
		}
		// Taken, or gone, since it was looked at: look again.
		if try < 2 && (errors.Is(err, ErrNameTaken) || errors.Is(err, ErrRemoteNotFound)) {
			continue
		}
		return turned(err)
	}
}

// moved carries the pair's memory along with a move the server has made.
func (e *Engine) moved(ctx context.Context, i int, base Baseline, now *ListedFile, pre map[string]string) (bool, error) {
	in := e.ops.Intents[i]
	post, err := e.sigsAt(ctx, in.To, now)
	if err != nil {
		return false, err
	}
	moveRows(base, in.FromHere, in.ToHere, in.Inner, pre, post)
	return e.moveOver(i, base)
}

// moveOver ends the move at i on the server's side. ⚠ The baseline is written
// first: a stop between the two asks the server again, which finds it done.
func (e *Engine) moveOver(i int, base Baseline) (bool, error) {
	if err := e.Store.SaveBaseline(e.Pair.ID, base); err != nil {
		return false, err
	}
	opStep("before forget")
	e.ops.Intents[i].State = intentThere
	return e.finishMove(i)
}

// finishMove makes the rename here that the server's answer asked for, if any,
// and takes the move off the list.
func (e *Engine) finishMove(i int) (bool, error) {
	in := &e.ops.Intents[i]
	if in.Here != nil {
		if err := e.Store.moveHere(e.Pair, *in.Here); err != nil {
			in.Tries++
			in.Code, in.LastErr = ProblemInUse, err.Error()
			e.logf("~~ %s keeps its name here for now: %v", in.Here.FromHere, err)
			return false, e.saveOps()
		}
		if in.Here.Problem != nil {
			e.ops.problem(*in.Here.Problem)
		}
		e.loadNames()
	}
	e.ops.Intents = append(e.ops.Intents[:i:i], e.ops.Intents[i+1:]...)
	return true, e.saveOps()
}

// moveHere makes one rename on this disk and pairs the names anew. Told twice,
// it does it once.
func (s *Store) moveHere(p Pair, h hereMove) error {
	there, err := exactly(p.Local, h.FromHere)
	if err != nil {
		return err
	}
	if there && h.FromHere != h.ToHere {
		from, err := localPathOf(p.Local, h.FromHere)
		if err != nil {
			return err
		}
		to, err := localPathOf(p.Local, h.ToHere)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if other, err := os.Lstat(to); err == nil {
			mine, merr := os.Lstat(from)
			if merr != nil || !os.SameFile(other, mine) {
				if h.Undo {
					// Something new has the old name. Both stay as they are
					// here, and are sent as what they are.
					return nil
				}
				return fmt.Errorf("%s is taken here", h.ToHere)
			}
		}
		if err := os.Rename(from, to); err != nil {
			return err
		}
	}
	return s.moveNames(p.ID, Intent{From: h.From, To: h.To, FromHere: h.FromHere, ToHere: h.ToHere})
}

// undoMove puts a move the server refused back as it was.
func (e *Engine) undoMove(i int) (bool, error) {
	in := &e.ops.Intents[i]
	e.logf("!! the server refused %s -> %s: undone here", in.From, in.To)
	h, still := renameLater(e.ops.Intents[i+1:], hereMove{From: in.To, To: in.From, FromHere: in.ToHere, ToHere: in.FromHere, Undo: true})
	pr := OpProblem{Path: h.To, Name: path.Base(in.To), Code: ProblemRefused, At: e.now().UTC()}
	if parentDir(in.From) != parentDir(in.To) {
		pr.Name = in.To
	}
	h.Problem = &pr
	if still {
		in.Here = &h
	} else {
		e.ops.problem(pr)
	}
	in.State = intentThere
	if err := e.saveOps(); err != nil {
		return false, err
	}
	return e.finishMove(i)
}

// anotherName gives the move at i the next name that is free on both sides,
// and has the item here follow once the server has made it.
func (e *Engine) anotherName(i int, dir *Listing) error {
	in := &e.ops.Intents[i]
	goos := e.goos()
	taken := map[string]bool{}
	for _, f := range dir.Files {
		taken[localname.Key(f.Basename, goos)] = true
	}
	name := path.Base(in.To)
	first := in.Here // the name chosen before this one was taken as well
	if first != nil {
		name = path.Base(first.From)
	}
	for n := 2; n <= maxSideNames; n++ {
		next := localname.Numbered(name, n, goos)
		if taken[localname.Key(next, goos)] {
			continue
		}
		mv := hereMove{From: in.To, To: joinRel(parentDir(in.To), next),
			FromHere: in.ToHere, ToHere: joinRel(parentDir(in.ToHere), next)}
		// Where the item is by now: a later move may have taken its folder on.
		probe := append([]Intent(nil), e.ops.Intents[i+1:]...)
		h, still := renameLater(probe, mv)
		if still {
			got, err := nameHere(e.Pair.Local, parentDir(h.ToHere), path.Base(h.ToHere), goos)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if got != "" {
				continue
			}
		}
		copy(e.ops.Intents[i+1:], probe)
		if still && first != nil {
			h.From, h.FromHere = first.From, first.FromHere
		}
		if still {
			h.Problem = &OpProblem{Path: h.To, From: in.From, Name: name, Code: ProblemNameTaken, At: e.now().UTC()}
			in.Here = &h
		}
		in.To, in.ToHere, in.Replaces = mv.To, mv.ToHere, false
		return nil // saved with the next step, before the server is asked
	}
	return fmt.Errorf("no free name for %s on the server", in.To)
}

// renameLater has the later moves know an item by another name, and h say
// where that item is after them. still is false when one of them moves the
// item itself: it has its name from there.
func renameLater(later []Intent, h hereMove) (hereMove, bool) {
	for j := range later {
		l := &later[j]
		if l.From == h.From {
			l.From, l.FromHere = h.To, h.ToHere
			return h, false
		}
		from, fromHere, to, toHere := l.From, l.FromHere, l.To, l.ToHere
		l.From, l.FromHere = rebase(from, h.From, h.To), rebase(fromHere, h.FromHere, h.ToHere)
		l.To, l.ToHere = rebase(to, h.From, h.To), rebase(toHere, h.FromHere, h.ToHere)
		h.From, h.FromHere = rebase(h.From, from, to), rebase(h.FromHere, fromHere, toHere)
		h.To, h.ToHere = rebase(h.To, from, to), rebase(h.ToHere, fromHere, toHere)
	}
	return h, true
}

// untouched reports whether the server's dst is still what was synced here
// before it was deleted to make room.
func (e *Engine) untouched(ctx context.Context, in *Intent, dst *ListedFile, base Baseline) (bool, error) {
	if dst.Err != nil {
		return false, nil
	}
	sigs, err := e.sigsAt(ctx, in.To, dst)
	if err != nil {
		return false, err
	}
	for rel, sig := range sigs {
		here := in.ToHere
		if rel != "" {
			here = joinRel(here, rel)
		}
		row, ok := base[here]
		if !ok || row.Remote != sig || isKeyFile(here) {
			return false, nil
		}
	}
	return true, nil
}

// makeFolders makes the server's folder dir and those above it that are not
// there. made: at least one was missing.
func (e *Engine) makeFolders(ctx context.Context, dir string) (made bool, err error) {
	if dir == "" {
		return false, e.API.Mkdir(ctx, e.Pair.Remote)
	}
	f, _, err := e.look(ctx, dir)
	if err != nil || f != nil {
		return false, err
	}
	if _, err := e.makeFolders(ctx, parentDir(dir)); err != nil {
		return false, err
	}
	return true, e.API.Mkdir(ctx, e.far(dir))
}

// ── what a pass does not look at ──────────────────────────────────────────

// waiting are the places of the moves the server has not made: on the server,
// and here.
type waiting struct{ there, here []string }

func (e *Engine) waiting() waiting {
	var w waiting
	if e.ops == nil {
		return w
	}
	for _, in := range e.ops.Intents {
		w.there = append(w.there, in.From, in.To)
		w.here = append(w.here, in.FromHere, in.ToHere)
		if in.Here != nil {
			w.there = append(w.there, in.Here.From, in.Here.To)
			w.here = append(w.here, in.Here.FromHere, in.Here.ToHere)
		}
	}
	return w
}

func (w waiting) none() bool { return len(w.here) == 0 }

func inAny(rel string, roots []string) bool {
	for _, r := range roots {
		if at(rel, r) {
			return true
		}
	}
	return false
}

func leaveOut[V any](m map[string]V, roots []string) map[string]V {
	out := make(map[string]V, len(m))
	for rel, v := range m {
		if !inAny(rel, roots) {
			out[rel] = v
		}
	}
	return out
}

// mapWaiting is mapNames without the places of moves still waiting.
func (e *Engine) mapWaiting(local, remote Snapshot, base Baseline, full bool) (Snapshot, Snapshot, Baseline, []NameReport) {
	w := e.waiting()
	if w.none() {
		return e.mapNames(local, remote, base, full)
	}
	local, remote, base = leaveOut(local, w.here), leaveOut(remote, w.there), leaveOut(base, w.here)
	kept := map[string]string{}
	if e.names != nil {
		for r, l := range e.names.toLocal {
			if inAny(r, w.there) || inAny(l, w.here) {
				kept[r] = l
			}
		}
	}
	local, remote, base, named := e.mapNames(local, remote, base, full)
	for r, l := range kept {
		e.names.set(r, l) // not in the listing is not gone here
	}
	return local, remote, base, named
}

// keepAround drops the deletions of folders that a move still waiting starts
// from or ends in.
func (e *Engine) keepAround(actions []Action) []Action {
	w := e.waiting()
	if w.none() {
		return actions
	}
	out := actions[:0]
	for _, a := range actions {
		around := false
		if isDelete(a.Kind) {
			for i := range w.here {
				around = around || at(w.here[i], a.Rel) || at(w.there[i], e.names.remoteRel(a.Rel))
			}
		}
		if !around {
			out = append(out, a)
		}
	}
	return out
}
