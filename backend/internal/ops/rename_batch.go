package ops

// Many items given new names at once, as ONE job of this queue.
//
// The door that queues it (handlers, the rename-batch verb) worked the names
// out, asked every question a single rename answers about each of them, and
// refused the whole request when one failed. What is left here is the order.
//
// ⚠⚠ The names may be each other's. "a becomes b, b becomes c" done in the
// order given finds b taken, and "a and b swap" has no order at all that
// works. So the job plans its steps (planRenames): an item whose new name
// another item holds waits for that one, and a ring of items waiting for each
// other is opened by parking one of them under a name of the job's own.
//
// ⚠ Each step is a rename as runRename does one: bytes and rows under the
// storage's row gate (or a fence), the name asked again once it is held, and
// nothing replaced. The gate is let go between two steps, so a scan is never
// held off for the length of the batch, and every step leaves the catalogue
// telling the truth, a parked item included.
//
// ⚠⚠ A ring is renamed as a whole or not at all. When one of its steps fails,
// the items it had already renamed hold each other's old names, so the ones
// after it have nowhere to go: they are all given their old names back, the
// parked one last (unwind). A name of the job's own never stays behind.
//
// The job is on the finishing lane and ends what it started. How far it got is
// on the row after every step (done, failed and, while it runs, the parkings
// in `skipped`), so a job a restart cut goes on at the step it was in.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/e2epolicy"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/writegate"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// OpRenameBatch gives several items of one storage new names, each in its own
// folder (SubmitRenameBatch). Sources lists the items as they were called
// when the job was queued; Renames answers the pairs.
const OpRenameBatch = "rename-batch"

const (
	// MaxRenameBatch is the most items one job renames.
	MaxRenameBatch = 1000
	// maxRenameBatchBytes is the most one row may take: MySQL's TEXT column
	// holds 65,535 bytes, and the limit is the same on every engine so that
	// what works on one works on all.
	maxRenameBatchBytes = 60_000
)

// ErrRenameBatchTooLarge is a batch over MaxRenameBatch items, or whose names
// do not fit one row.
var ErrRenameBatchTooLarge = errors.New("ops: too many items for one bulk rename")

// RenamePair is one item of an OpRenameBatch: its path and the path it gets,
// both storage-relative, in the same folder.
type RenamePair struct {
	From, To string
	// Node is the item's row in the catalogue, 0 when it has none. A path
	// that has another row by the time the job (or its undo) is there is
	// another item, and is left alone.
	Node int64 `json:",omitempty"`
}

// RenameBatchSync is what a DBSync adds to RenameSync to serve a batch: the
// rows and the announcement of a rename apart, because an item that is parked
// moves twice and is announced once, under the names a person knows.
type RenameBatchSync interface {
	SyncRenameRows(ctx context.Context, storageID int64, src, dst string)
	AnnounceRename(ctx context.Context, storageID int64, src, dst string)
	// NodeAt is the row of what is at rel, 0 for none.
	NodeAt(ctx context.Context, storageID int64, rel string) int64
}

// errOtherItem: the path a step is for has another item now.
var errOtherItem = apierr.New("rename_other_item", nil, errors.New("another item has the path now"))

// batchFolder is how a row stores its pairs: by folder, old and new name.
type batchFolder struct {
	Dir   string      `json:"d"`
	Names [][2]string `json:"n"`
	// Nodes are the pairs' rows, each as its distance from the one before:
	// files that came together have ids beside each other, and the row has to
	// hold a thousand of them. Absent when none is known.
	Nodes []int64 `json:"i,omitempty"`
}

func encodeRenameBatch(pairs []RenamePair) (string, error) {
	var (
		folders []batchFolder
		last    int64
	)
	for _, p := range pairs {
		dir := path.Dir(p.From)
		if n := len(folders); n == 0 || folders[n-1].Dir != dir {
			folders = append(folders, batchFolder{Dir: dir})
		}
		f := &folders[len(folders)-1]
		f.Names = append(f.Names, [2]string{path.Base(p.From), path.Base(p.To)})
		f.Nodes = append(f.Nodes, p.Node-last)
		last = p.Node
	}
	if !slices.ContainsFunc(pairs, func(p RenamePair) bool { return p.Node != 0 }) {
		for i := range folders {
			folders[i].Nodes = nil
		}
	}
	// The column is a JSON list of strings for every kind; this one's list
	// has one, the pairs.
	inner, err := compactJSON(folders)
	if err != nil {
		return "", err
	}
	return compactJSON([]string{inner})
}

// compactJSON is json.Marshal without the HTML escapes: `&` in a name would
// take six bytes of the row.
func compactJSON(v any) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func decodeRenameBatch(sources []string) ([]RenamePair, error) {
	if len(sources) != 1 {
		return nil, errors.New("ops: not a rename batch")
	}
	var folders []batchFolder
	if err := json.Unmarshal([]byte(sources[0]), &folders); err != nil {
		return nil, err
	}
	var (
		out  []RenamePair
		node int64
	)
	for _, f := range folders {
		for i, n := range f.Names {
			p := RenamePair{From: normOpPath(path.Join(f.Dir, n[0])), To: normOpPath(path.Join(f.Dir, n[1]))}
			if i < len(f.Nodes) {
				node += f.Nodes[i]
				p.Node = node
			}
			out = append(out, p)
		}
	}
	return out, nil
}

// shapeRenameBatch reads a scanned row's pairs into the private field, and
// says its sources the way the other kinds do. Its `skipped` is the job's own
// bookkeeping (the parkings so far), not items left alone.
func shapeRenameBatch(op *Op) {
	pairs, err := decodeRenameBatch(op.Sources)
	if err != nil {
		slog.Warn("ops: rename-batch row unreadable; it reaches nothing", slog.Int64("op", op.ID), slog.String("err", err.Error()))
	}
	op.renames, op.parked = pairs, op.Skipped
	op.Skipped = 0
	op.Sources = make([]string, len(pairs))
	for i, p := range pairs {
		op.Sources[i] = p.From
	}
}

// Renames is what an OpRenameBatch row renames; nil for any other kind.
func (op *Op) Renames() []RenamePair {
	if op == nil {
		return nil
	}
	return append([]RenamePair(nil), op.renames...)
}

// SubmitRenameBatch queues pairs as one job. The names were judged by the
// caller; what is refused here is what the queue refuses of everybody (filex's
// own names, app locks), a batch that could not run, and a new name that would
// be a new encryption: the worker has nobody to ask that rule about.
func (s *Service) SubmitRenameBatch(ctx context.Context, storageID int64, pairs []RenamePair) (*Op, error) {
	if storageID == 0 {
		return nil, errors.New("ops: missing storage_id")
	}
	if len(pairs) == 0 {
		return nil, errors.New("ops: no sources")
	}
	if len(pairs) > MaxRenameBatch {
		return nil, ErrRenameBatchTooLarge
	}
	clean := make([]RenamePair, len(pairs))
	from, to := map[string]bool{}, map[string]bool{}
	var targets []writegate.Target
	for i, p := range pairs {
		p = RenamePair{From: opRel(p.From), To: opRel(p.To), Node: p.Node}
		if p.From == "" || p.To == "" || p.From == p.To || path.Dir(p.From) != path.Dir(p.To) {
			return nil, errors.New("ops: a bulk rename gives each item a new name in its own folder")
		}
		if from[p.From] || to[p.To] {
			return nil, errors.New("ops: a bulk rename names an item or a new name twice")
		}
		if e2epolicy.RelocationEncrypts(ctx, nil, p.From, p.To, true) {
			return nil, ErrEncryptionUnasked
		}
		from[p.From], to[p.To] = true, true
		clean[i] = p
		targets = append(targets, writegate.Writes(p.From), writegate.Writes(p.To))
	}
	if err := writegate.Check(s.lockView(ctx, storageID), 0, targets...); err != nil {
		return nil, err
	}
	row, err := encodeRenameBatch(clean)
	if err != nil {
		return nil, err
	}
	if len(row) > maxRenameBatchBytes {
		return nil, ErrRenameBatchTooLarge
	}
	id, err := s.insertOp(ctx, "", OpRenameBatch, storageID, storageID, row, "", len(clean))
	if err != nil {
		return nil, fmt.Errorf("ops: insert: %w", err)
	}
	s.pokeFinishing()
	return s.Get(ctx, id)
}

// renameBatchTouches is the paths a rename-batch row changes, for path order.
func renameBatchTouches(storageID int64, sources []string) []pathTouch {
	pairs, err := decodeRenameBatch(sources)
	if err != nil {
		return nil
	}
	out := make([]pathTouch, 0, 2*len(pairs))
	for _, p := range pairs {
		out = append(out,
			pathTouch{storage: storageID, rel: p.From, changes: true},
			pathTouch{storage: storageID, rel: p.To, changes: true})
	}
	return out
}

// renameStep is one move of a batch.
type renameStep struct {
	from, to string
	// item is the pair the step is for.
	item int
	// park moves the item out of the way, under a name of the job's own; the
	// item's own step then takes it from there (parked).
	park, parked bool
	// ring and last are the first and the last step (by index) of the ring the
	// step belongs to: its parking and the parked item's own step. -1 for a
	// step of no ring.
	ring, last int
}

// planRenames orders pairs so that every new name is free when its step runs
// (the file comment). Names are compared without regard to case: on a disk
// that ignores it, "A.txt" holds "a.txt". Every pair gets exactly one step
// that is not a parking.
func planRenames(pairs []RenamePair, park func(item int) string) []renameStep {
	exact, folded := map[string]int{}, map[string]int{}
	for i, p := range pairs {
		exact[p.From] = i
		if _, ok := folded[strings.ToLower(p.From)]; !ok {
			folded[strings.ToLower(p.From)] = i
		}
	}
	// holder is the item that has i's new name, -1 for none. An item that only
	// changes its case is not in its own way.
	holder := func(i int) int {
		if j, ok := exact[pairs[i].To]; ok {
			return j
		}
		if j, ok := folded[strings.ToLower(pairs[i].To)]; ok && j != i {
			return j
		}
		return -1
	}
	steps := make([]renameStep, 0, len(pairs))
	done := make([]bool, len(pairs))
	plain := func(i int) {
		steps = append(steps, renameStep{from: pairs[i].From, to: pairs[i].To, item: i, ring: -1, last: -1})
		done[i] = true
	}
	for i := range pairs {
		if done[i] {
			continue
		}
		at := map[int]int{}
		var chain []int
		k, ring := i, -1
		for k >= 0 && !done[k] {
			if p, seen := at[k]; seen {
				ring = p
				break
			}
			at[k] = len(chain)
			chain = append(chain, k)
			k = holder(k)
		}
		end := len(chain) - 1
		if ring >= 0 {
			first := chain[ring]
			tmp, start := park(first), len(steps)
			steps = append(steps, renameStep{from: pairs[first].From, to: tmp, item: first, park: true})
			for ; end > ring; end-- {
				plain(chain[end])
			}
			steps = append(steps, renameStep{from: tmp, to: pairs[first].To, item: first, parked: true})
			done[first] = true
			for j := start; j < len(steps); j++ {
				steps[j].ring, steps[j].last = start, len(steps)-1
			}
			end = ring - 1
		}
		for ; end >= 0; end-- {
			plain(chain[end])
		}
	}
	return steps
}

// runRenameBatch carries out an OpRenameBatch row and writes how it ended.
func (s *Service) runRenameBatch(ctx context.Context, drv storage.Driver, op *Op) {
	work := context.WithoutCancel(ctx)
	mv, movable := drv.(storage.Mover)
	names, named := s.dbsync.(RenameSync)
	rows, rowed := s.dbsync.(RenameBatchSync)
	if !movable || !named || !rowed {
		s.fail(work, op, "driver not movable")
		return
	}
	if len(op.renames) == 0 {
		s.fail(work, op, "ops: the rename batch could not be read")
		return
	}
	steps := planRenames(op.renames, func(i int) string {
		return normOpPath(path.Join(path.Dir(op.renames[i].From), fmt.Sprintf(".filex-rename-%d-%d", op.ID, i)))
	})
	b := &renameBatch{s: s, work: work, drv: drv, mv: mv, names: names, rows: rows, op: op}
	var (
		firstErr error
		missed   []string
		left     []renameLeft
	)
	begun := op.Done + op.Failed + op.parked
	if op.resumed && begun > 0 && begun <= len(steps) {
		left = b.finishUnwind(steps, begun-1)
	}
	for i := begun; i < len(steps); {
		if ctx.Err() != nil && i == 0 {
			// Nothing began: the row waits as it did before the claim.
			op.putBack = s.putBack(ctx, op)
			return
		}
		if ctx.Err() != nil {
			// The server is stopping between two steps: the row stays
			// `running`, and the next start carries it on (execute says the
			// same of the other kinds of this lane).
			return
		}
		st := steps[i]
		halfway, err := b.step(st, op.resumed && i == begun)
		if err != nil {
			slog.Warn("ops: step failed",
				slog.Int64("op", op.ID), slog.String("kind", op.Kind),
				slog.String("src", st.from), slog.String("err", err.Error()))
			if firstErr == nil {
				firstErr = err
			}
		}
		switch {
		case err != nil && st.ring >= 0:
			// The ring as a whole. ⚠ Counted before a name goes back: a server
			// that stops in the middle finds the ring behind it on its next
			// start, and finishes this (finishUnwind) instead of going on with
			// names that are half way home.
			ring := steps[st.ring : st.last+1]
			if st.park {
				op.parked++
			} else {
				op.Done -= i - st.ring - 1
			}
			op.Failed += len(ring) - 1
			b.count()
			for _, m := range ring[1:] {
				missed = append(missed, op.renames[m.item].From)
			}
			left = append(left, b.unwind(ring, i-st.ring, halfway, false)...)
			i = st.last + 1
			continue
		case st.park:
			op.parked++
		case err != nil:
			op.Failed++
			missed = append(missed, op.renames[st.item].From)
		default:
			op.Done++
			// A ring is announced when it is whole.
			said := steps[i : i+1]
			if st.ring >= 0 {
				said = nil
				if i == st.last {
					said = steps[st.ring+1 : st.last+1]
				}
			}
			for _, d := range said {
				p := op.renames[d.item]
				rows.AnnounceRename(work, op.StorageID, p.From, p.To)
			}
		}
		b.count()
		i++
	}
	status, errMsg := StatusOK, ""
	if op.Failed > 0 {
		status = StatusPartial
		if op.Done == 0 {
			status = StatusFailed
		}
		if firstErr == nil {
			// The failures were before the restart this run follows.
			firstErr = errors.New("some items kept their name")
		}
		tail := missedText(missed)
		for _, l := range left {
			// The one thing about it a person must be told: an item has a name
			// they did not give it.
			rows.AnnounceRename(work, op.StorageID, l.was, l.is)
			tail += fmt.Sprintf("; %q is called %q now", l.was, path.Base(l.is))
		}
		for _, x := range b.extra {
			tail += fmt.Sprintf("; a copy of %q is at %q", x.was, path.Base(x.is))
		}
		for _, x := range b.halves {
			tail += fmt.Sprintf("; part of %q is at %q", x.was, path.Base(x.is))
		}
		switch {
		case len(b.halves) > 0:
			// The rest of the item is where the undoing of its ring put it.
			half, name := b.halves[0], b.halves[0].was
			for _, l := range left {
				if l.was == half.was {
					name = l.is
				}
			}
			code, params := namesNow("rename_half_left", left)
			params["name"], params["new"] = path.Base(name), path.Base(half.is)
			firstErr = apierr.New(code, params, firstErr)
		case len(left) == 0 && len(b.extra) > 0:
			firstErr = apierr.New("rename_copy_left",
				apierr.Params{"name": path.Base(b.extra[0].was), "new": path.Base(b.extra[0].is)}, firstErr)
		case len(left) > 1:
			// Every one of them: only an administrator is shown the detail.
			code, params := namesNow("rename_left", left)
			firstErr = apierr.New(code, params, firstErr)
		case len(left) > 0:
			firstErr = apierr.New("rename_left_name",
				apierr.Params{"name": path.Base(left[0].was), "new": path.Base(left[0].is)}, firstErr)
		}
		errMsg = encodeFailure(firstErr, strings.TrimPrefix(tail, "; "))
	}
	s.settle(op, `status=?, error=?, done=?, failed=?, skipped=0, finished_at=CURRENT_TIMESTAMP`,
		status, errMsg, op.Done, op.Failed)
}

// namesNow is the code, from base, that says what left is called now, and its
// params: `_names`, `_names_more` when there are more than skipsShown of them,
// base itself for none.
func namesNow(base string, left []renameLeft) (code string, params apierr.Params) {
	if len(left) == 0 {
		return base, apierr.Params{}
	}
	shown := left[:min(len(left), skipsShown)]
	pairs := make([]string, len(shown))
	for i, l := range shown {
		pairs[i] = fmt.Sprintf("“%s” → “%s”", path.Base(l.was), path.Base(l.is))
	}
	params = apierr.Params{"names": strings.Join(pairs, ", ")}
	if more := len(left) - len(shown); more > 0 {
		params["more"] = strconv.Itoa(more)
		return base + "_names_more", params
	}
	return base + "_names", params
}

// renameBatch is one run of an OpRenameBatch row.
type renameBatch struct {
	s     *Service
	work  context.Context
	drv   storage.Driver
	mv    storage.Mover
	names RenameSync
	rows  RenameBatchSync
	op    *Op
	// extra are copies an object store made of an item and could not finish
	// moving: the item is at both names.
	extra []renameLeft
	// halves are folders an object store stopped moving in the middle, whose
	// moved half could not go back: part of the item is at each name. was is
	// the item's own name, also when it was moved from the job's name for it.
	halves []renameLeft
	// aside is where the failed step of a ring left such a copy, for unwind.
	aside string
}

// renameLeft is an item that has neither its old name nor its new one.
type renameLeft struct{ was, is string }

// count writes how far the job got. A step that is behind it is not taken
// again, so it is always further than before.
func (b *renameBatch) count() {
	b.s.note(b.work, b.op, `done=?, failed=?, skipped=?`+progressed, b.op.Done, b.op.Failed, b.op.parked)
}

// step is one step. resumed: it was begun by a process that stopped, and what
// it left is its own. halfway: the storage was asked to move and failed, so
// part of a folder may be at the new name.
func (b *renameBatch) step(st renameStep, resumed bool) (halfway bool, err error) {
	op, pair := b.op, b.op.renames[st.item]
	// One rename at a time per name, with the explorer's own and the queue's
	// (writehook.Onto), the name a parked item came from included, and nobody
	// writing a file at the new one. Before the row gate, as they take it.
	done, err := writehook.Onto(b.work, writehook.TurnWait, op.StorageID, st.to, st.from, pair.From)
	if err != nil {
		return false, err
	}
	defer done()
	release, _ := b.s.holdFor(b.work, b.drv, op, st.from, st.to)
	defer release()
	taken, err := b.names.NameTaken(b.work, op.StorageID, st.from, st.to)
	if err != nil {
		return false, fmt.Errorf("could not tell whether the name is free: %w", err)
	}
	if taken && resumed && !storage.Exists(b.work, b.drv, st.from) {
		// Every byte had moved; the rows had not, or their end was not written.
		b.rows.SyncRenameRows(b.work, op.StorageID, st.from, st.to)
		return false, nil
	}
	// ⚠ A FILE is refused after a restart too: the server may have stopped
	// between two steps, this one not begun, and the name be somebody else's.
	// Every driver's Move replaces what holds it. Resumed with a FOLDER's name
	// taken: an object store moves one an object at a time, and the rest joins
	// what had arrived (runRename).
	if taken && !(resumed && isFolder(b.work, b.drv, st.from)) {
		return false, ErrNameTaken
	}
	// The account's permissions, as the item leaves the name it had. Not when
	// an earlier run had begun this step (Service.refuseChange).
	if op.mayChange != nil && st.from == pair.From && !taken {
		if err := op.mayChange(pair.From, pair.To); err != nil {
			return false, err
		}
	}
	if now := b.rows.NodeAt(b.work, op.StorageID, st.from); pair.Node != 0 && now != 0 && now != pair.Node {
		return false, errOtherItem
	}
	copied, err := b.move(st.from, st.to)
	switch {
	case copied && st.ring >= 0:
		b.aside = st.to
		return false, err
	case copied:
		b.extra = append(b.extra, renameLeft{was: st.from, is: st.to})
		return false, err
	case err != nil:
		return true, err
	}
	b.rows.SyncRenameRows(b.work, op.StorageID, st.from, st.to)
	return false, nil
}

// move is Move, told apart after an error. An object store moves a file by
// copying it and deleting the old one, and can fail between the two, or do both
// and lose the answer. nil: the file is at its new name only. copied: it is at
// both, and the new one is the copy (its name was free a moment before,
// NameTaken).
//
// ⚠⚠ copied is no leave to delete either of them. A delete that timed out may
// still be carried out, on the old name, any time later; the copy is then the
// only one there is.
func (b *renameBatch) move(from, to string) (copied bool, err error) {
	was, serr := b.drv.Stat(b.work, from)
	err = b.mv.Move(b.work, from, to)
	// ⚠ `a.txt` and `A.txt` are one file on a disk that does not tell case
	// apart, two spellings of `é` on one that does not tell those apart: found
	// at both names, and no copy.
	if err == nil || serr != nil || was.Kind == storage.KindDirectory ||
		strings.EqualFold(norm.NFC.String(from), norm.NFC.String(to)) {
		return false, err
	}
	at, terr := b.drv.Stat(b.work, to)
	if terr != nil || at.Kind == storage.KindDirectory || at.Size != was.Size {
		return false, err
	}
	switch _, ferr := b.drv.Stat(b.work, from); {
	case errors.Is(ferr, storage.ErrNotFound):
		return false, nil
	case ferr == nil:
		return true, err
	}
	return false, err
}

// putAside gives the copy at `at` a name beside the item's own, was, where a
// person finds it, and answers where, for the job to say so. `.filex-rename-…` is shown by no
// listing, and the name of another item of the ring is wanted by that one.
func (b *renameBatch) putAside(at, was string) renameLeft {
	is := at
	busy := map[string]bool{}
	for range 3 {
		free, err := uniqueDest(b.work, b.drv, at, was, numberedName, func(rel string) bool {
			// ⚠ Never the item's own name, free or not: its delete may still
			// be on the way.
			return rel == was || busy[rel] || b.rows.NodeAt(b.work, b.op.StorageID, rel) != 0
		})
		if err != nil {
			break
		}
		if err = b.back(at, free, false); err == nil {
			is = free
			break
		}
		busy[free] = errors.Is(err, writehook.ErrBusy)
		b.stuck(at, free, err)
	}
	return renameLeft{was: was, is: is}
}

// unwind gives the items of a ring their old names back after ring[n] failed:
// the ones already renamed, last first, so that each finds its name free, and
// the parked one at the end. What has its old name already is passed over, so
// it can be run again after a stop (again). It answers the items that ended
// up with a name that is not theirs.
func (b *renameBatch) unwind(ring []renameStep, n int, halfway, again bool) (left []renameLeft) {
	if b.aside != "" {
		b.extra = append(b.extra, b.putAside(b.aside, b.op.renames[ring[n].item].From))
		b.aside = ""
		if n == 0 {
			return nil // nothing else of the ring had moved
		}
	}
	if halfway {
		// The half of a folder that had moved joins the rest.
		if err := b.back(ring[n].to, ring[n].from, true); err != nil {
			b.stuck(ring[n].to, ring[n].from, err)
			if n > 0 && isFolder(b.work, b.drv, ring[n].to) {
				b.halves = append(b.halves, renameLeft{was: b.op.renames[ring[n].item].From, is: ring[n].to})
			}
		}
	}
	for k := n - 1; k > 0; k-- {
		st, node := ring[k], b.op.renames[ring[k].item].Node
		if again && node != 0 {
			// ⚠ Which of the steps had run is not on the row. What is at the
			// new name may be another of the ring, home already, and the old
			// name free because this item was deleted: that other one would
			// be given it.
			if b.rows.NodeAt(b.work, b.op.StorageID, st.to) != node {
				continue
			}
			if !storage.Exists(b.work, b.drv, st.to) {
				// Its bytes are home, its row had not followed.
				b.rows.SyncRenameRows(b.work, b.op.StorageID, st.to, st.from)
				continue
			}
		}
		err := b.back(st.to, st.from, false)
		if err == nil || (again && node == 0 && !errors.Is(err, writehook.ErrBusy)) {
			// No row to tell them apart by: a taken name is taken by the item
			// itself, home since before the stop.
			continue
		}
		b.stuck(st.to, st.from, err)
		left = append(left, renameLeft{was: st.from, is: st.to})
	}
	home, tmp := ring[0].from, ring[0].to
	if !storage.Exists(b.work, b.drv, tmp) {
		if b.rows.NodeAt(b.work, b.op.StorageID, tmp) != 0 {
			b.rows.SyncRenameRows(b.work, b.op.StorageID, tmp, home)
		}
		return left
	}
	node := b.op.renames[ring[0].item].Node
	never := node != 0 && b.rows.NodeAt(b.work, b.op.StorageID, home) == node
	if (never || (n == 0 && storage.Exists(b.work, b.drv, home))) && isFolder(b.work, b.drv, tmp) {
		// ⚠⚠ The parking of a folder stopped in the middle: what is here is not
		// a copy of what is at home but the rest of it, and neither may be
		// deleted.
		b.halves = append(b.halves, b.putAside(tmp, home))
		return left
	}
	if never {
		// A stop cut the parking off: the item never left, this is a copy.
		b.extra = append(b.extra, b.putAside(tmp, home))
		return left
	}
	err := b.back(tmp, home, false)
	if err == nil {
		return left
	}
	b.stuck(tmp, home, err)
	// ⚠ Its name is somebody else's by now. `.filex-rename-…` means nothing to
	// a person and no listing shows it: a name they can find it under. A name
	// that stayed in use for the whole wait (writehook.ErrBusy) is free to look
	// at, and is not asked for again.
	busy := map[string]bool{home: errors.Is(err, writehook.ErrBusy)}
	for range 3 {
		free, ferr := uniqueDest(b.work, b.drv, tmp, home, numberedName, func(rel string) bool {
			return busy[rel] || b.rows.NodeAt(b.work, b.op.StorageID, rel) != 0
		})
		if ferr != nil {
			err = ferr
			break
		}
		if err = b.back(tmp, free, false); err == nil {
			if free == home {
				return left
			}
			return append(left, renameLeft{was: home, is: free})
		}
		busy[free] = errors.Is(err, writehook.ErrBusy)
	}
	b.stuck(tmp, home, err)
	return append(left, renameLeft{was: home, is: tmp})
}

// finishUnwind is unwind for a job a restart cut in the middle of one: done
// is the last step the row counts. A ring that went through leaves nothing
// under its own name; one that was being undone does, until the end.
func (b *renameBatch) finishUnwind(steps []renameStep, done int) []renameLeft {
	st := steps[done]
	if st.ring < 0 || done != st.last {
		return nil
	}
	ring := steps[st.ring : st.last+1]
	// ⚠ Seen to be there, not merely "not known to be gone": a storage that
	// does not answer must not turn a finished ring back.
	if _, err := b.drv.Stat(b.work, ring[0].to); err != nil &&
		b.rows.NodeAt(b.work, b.op.StorageID, ring[0].to) == 0 {
		return nil
	}
	return b.unwind(ring, len(ring)-1, false, true)
}

// back moves an item of a ring to a name it had (or gets instead). Nothing at
// from is nothing to do. join: from and to are two halves of one folder.
func (b *renameBatch) back(from, to string, join bool) error {
	done, err := writehook.Onto(b.work, writehook.TurnWait, b.op.StorageID, to, from)
	if err != nil {
		return err
	}
	defer done()
	if !storage.Exists(b.work, b.drv, from) {
		return nil
	}
	release, _ := b.s.holdFor(b.work, b.drv, b.op, from, to)
	defer release()
	taken, err := b.names.NameTaken(b.work, b.op.StorageID, from, to)
	if err != nil {
		return err
	}
	if taken && !(join && isFolder(b.work, b.drv, from) && isFolder(b.work, b.drv, to)) {
		return ErrNameTaken
	}
	copied, err := b.move(from, to)
	switch {
	case copied:
		// It has its name, and what is left behind is what the storage was
		// asked to delete. Under a name of the job's own nobody would ever
		// find it: asked once more. (No delete of `to` is on the way: a file
		// whose own delete failed is never moved back to its name, putAside.)
		own := strings.HasPrefix(path.Base(from), fmt.Sprintf(".filex-rename-%d-", b.op.ID))
		del, can := b.drv.(storage.Deleter)
		if !own || !can || del.Delete(b.work, from) != nil {
			b.extra = append(b.extra, renameLeft{was: to, is: from})
		}
	case err != nil:
		return err
	}
	b.rows.SyncRenameRows(b.work, b.op.StorageID, from, to)
	return nil
}

func (b *renameBatch) stuck(at, home string, err error) {
	slog.Error("ops: an item of a bulk rename could not be given its old name back",
		slog.Int64("op", b.op.ID), slog.String("path", at), slog.String("name", home), slog.String("err", err.Error()))
}

func isFolder(ctx context.Context, drv storage.Driver, rel string) bool {
	obj, err := drv.Stat(ctx, rel)
	return err == nil && obj.Kind == storage.KindDirectory
}

// missedText names the items a batch did not rename.
func missedText(missed []string) string {
	if len(missed) == 0 {
		return ""
	}
	shown := missed[:min(len(missed), skipsShown)]
	quoted := make([]string, len(shown))
	for i, m := range shown {
		quoted[i] = fmt.Sprintf("%q", m)
	}
	text := "not renamed: " + strings.Join(quoted, ", ")
	if more := len(missed) - len(shown); more > 0 {
		text += fmt.Sprintf(", and %d more", more)
	}
	return text
}
