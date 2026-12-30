package rewind

import (
	"context"
	"errors"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/trash"
)

// The preview.
//
// First every file something happened to after the moment becomes an item
// nobody has judged (the journal's own lines, a range of ids at a time; the
// files below a folder that is in the trash, which the journal tells as one
// line; the time before the journal, from the versions and the trash). Then
// the items are judged a page at a time (judge.go), and what cannot be told
// from one file alone is looked at last (pair).
//
// It costs what CHANGED, not what the storage holds, and none of it is held in
// memory but one page and the folders that were moved or deleted. A server
// that goes away leaves the step and the judged items: the next goes on there.

const (
	journalStep = 20000 // the journal's ids one statement looks at
	seedStep    = 1000  // the files below a trashed folder added at a time
	pageOf      = 500   // the items judged at a time
	statsAtOnce = 16    // the versions looked for on the storage at a time
)

// The steps, in order. "" is the first.
const (
	stepFolders = "folders"
	stepBefore  = "before"
	stepJudge   = "judge"
	stepPair    = "pair"
)

type planner struct {
	*Service
	w     *model.Rewind
	run   *ops.RewindRun
	st    *model.Storage
	drv   storage.Driver
	who   map[int64]bool // the accounts chosen; empty: everybody
	gaps  [][2]int64
	early bool // the moment is before the journal's record

	folders folders
	sealed  map[string]bool // folders whose key file came or changed after the moment
	coedit  map[string]bool
}

func (s *Service) plan(ctx context.Context, w *model.Rewind, run *ops.RewindRun) (ops.RewindCounts, error) {
	p := &planner{Service: s, w: w, run: run, who: map[int64]bool{}, sealed: map[string]bool{}, coedit: map[string]bool{}}
	for _, id := range w.AccountIDs {
		p.who[id] = true
	}
	p.early = w.RecordSince == nil || w.AtMs < *w.RecordSince
	var c ops.RewindCounts
	var err error
	if p.st, err = s.Store.GetStorage(ctx, w.StorageID); err != nil {
		return c, err
	}
	if p.drv, err = s.Resolve(w.StorageID); err != nil {
		return c, err
	}
	for w.Step != stepJudge && w.Step != stepPair {
		if err := p.seed(ctx); err != nil {
			return c, err
		}
	}
	if err := p.read(ctx); err != nil {
		return c, err
	}
	left, err := s.Store.CountRewindUnjudged(ctx, w.ID)
	if err != nil {
		return c, err
	}
	c.Total = int(left)
	for w.Step == stepJudge {
		n, err := p.judgePage(ctx)
		if err != nil {
			return c, err
		}
		if n == 0 {
			if err := p.to(ctx, stepPair, 0); err != nil {
				return c, err
			}
		}
		c.Done += n
		run.Step(ctx, c)
	}
	return c, p.pair(ctx)
}

func (p *planner) to(ctx context.Context, step string, at int64) error {
	p.w.Step, p.w.StepAt = step, at
	return p.Store.SetRewindStep(ctx, p.w.ID, step, at)
}

// seed is the step the preview stands at, up to the next one.
func (p *planner) seed(ctx context.Context) error {
	w := p.w
	switch w.Step {
	case "":
		from, to, err := p.Store.JournalSpan(ctx, w.StorageID, w.AtMs)
		if err != nil {
			return err
		}
		if from > 0 {
			for at := max(from, w.StepAt); at <= to; at += journalStep {
				if err := p.Store.AddRewindChanged(ctx, w, at, min(to, at+journalStep-1)); err != nil {
					return err
				}
				if err := p.to(ctx, "", at+journalStep); err != nil {
					return err
				}
			}
		}
		return p.to(ctx, stepFolders, 0)
	case stepFolders:
		if err := p.readFolders(ctx); err != nil {
			return err
		}
		if err := p.seedFolders(ctx); err != nil {
			return err
		}
		return p.to(ctx, stepBefore, 0)
	case stepBefore:
		if p.early {
			from, to := time.UnixMilli(w.AtMs), time.Now()
			if w.RecordSince != nil {
				to = time.UnixMilli(*w.RecordSince)
			}
			if err := p.Store.AddRewindVersioned(ctx, w, from, to); err != nil {
				return err
			}
			if err := p.Store.AddRewindTrashed(ctx, w, from, to); err != nil {
				return err
			}
		}
		return p.to(ctx, stepJudge, 0)
	}
	return errors.New("rewind: unknown step " + w.Step)
}

// read is what judging needs that is not about one file.
func (p *planner) read(ctx context.Context) error {
	if p.folders.byDest == nil {
		if err := p.readFolders(ctx); err != nil {
			return err
		}
	}
	var err error
	if p.gaps, err = p.Store.RewindGaps(ctx, p.w.StorageID, p.w.AtMs); err != nil {
		return err
	}
	if err := p.Store.EachChangeNamed(ctx, p.w.StorageID, p.w.AtMs, math.MaxInt64, syspath.E2EKeyFile, func(c *model.FileChange) error {
		if c.Kind == model.ChangeCreate || c.Kind == model.ChangeContent {
			p.sealed[Clean(dirOf(Clean(c.Path)))] = true
		}
		return nil
	}); err != nil {
		return err
	}
	open, err := p.Store.CoEditPathsOpen(ctx, p.w.StorageID)
	for _, o := range open {
		p.coedit[Clean(o)] = true
	}
	return err
}

func dirOf(p string) string {
	if i := strings.LastIndexByte(p, '/'); i > 0 {
		return p[:i]
	}
	return ""
}

// ─── Folders ───

// move is an item that changed its place: moved, put in the trash, taken out.
type move struct {
	id       int64
	at       int64
	node     int64
	from, to string
	kind     string
	actor    *int64
	scan     bool
}

// folders is every folder that changed its place after the moment, by where it
// went.
type folders struct {
	byDest map[string][]move // by id
	all    map[int64][]move  // by folder
}

func moveOf(c *model.FileChange) move {
	return move{id: c.ID, at: c.AtMs, node: c.NodeID, from: Clean(c.Path), to: Clean(c.DestPath), kind: c.Kind,
		actor: c.ActorID, scan: c.Source == model.ChangeByScan}
}

func (p *planner) readFolders(ctx context.Context) error {
	p.folders = folders{byDest: map[string][]move{}, all: map[int64][]move{}}
	return p.Store.EachFolderChange(ctx, p.w.StorageID, p.w.AtMs, math.MaxInt64, func(c *model.FileChange) error {
		m := moveOf(c)
		p.folders.byDest[m.to] = append(p.folders.byDest[m.to], m)
		p.folders.all[m.node] = append(p.folders.all[m.node], m)
		return nil
	})
}

// last is the last move, before line `before`, of a folder at or above `at`.
func (f *folders) last(at string, before int64) (move, bool) {
	var found move
	ok := false
	for dir := at; dir != ""; dir = dirOf(dir) {
		ms := f.byDest[dir]
		i := sort.Search(len(ms), func(i int) bool { return ms[i].id >= before })
		if i > 0 && (!ok || ms[i-1].id > found.id) {
			found, ok = ms[i-1], true
		}
	}
	return found, ok
}

// back walks from where an item is (at) to where it was at the moment, through
// its own moves and those of the folders it was in; crossed is the moves on
// the way, the last first.
func (f *folders) back(at string, own []move, before int64) (was string, crossed []move) {
	for {
		m, ok := f.last(at, before)
		for i := len(own) - 1; i >= 0; i-- {
			if own[i].id < before && own[i].to == at {
				if !ok || own[i].id > m.id {
					m, ok = own[i], true
				}
				break
			}
		}
		if !ok {
			return at, crossed
		}
		at = m.from + strings.TrimPrefix(at, m.to)
		before = m.id
		crossed = append(crossed, m)
	}
}

// relevant: what this account did is to be undone. known is false for a change
// nobody is written down for.
func (p *planner) relevant(actor *int64) (mine, known bool) {
	if len(p.who) == 0 {
		return true, true
	}
	return actor != nil && p.who[*actor], actor != nil
}

// foreign: it was done by an account that was not chosen.
func (p *planner) foreign(actor *int64) bool {
	mine, known := p.relevant(actor)
	return known && !mine
}

// seedFolders adds the files below the folders that went to the trash or came
// out of it, which the journal tells as one line, and the
// folders there is only something to say about.
func (p *planner) seedFolders(ctx context.Context) error {
	ids := make([]int64, 0, len(p.folders.all))
	for id := range p.folders.all {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for page := range slices.Chunk(ids, pageOf) {
		nodes, err := p.Store.NodesByID(ctx, page)
		if err != nil {
			return err
		}
		byID := map[int64]*model.Node{}
		for _, n := range nodes {
			byID[n.ID] = n
		}
		var told []*model.RewindItem
		for _, id := range page {
			n := byID[id]
			if i := p.folderItem(id, n); i != nil {
				told = append(told, i)
			}
			if n != nil && !trash.Vanished(n) && p.trashChanged(n) {
				if err := p.seedBelow(ctx, n); err != nil {
					return err
				}
			}
		}
		if err := p.Store.AddRewindFolders(ctx, told); err != nil {
			return err
		}
	}
	return nil
}

// trashChanged: the folder was put in the trash after the moment, or taken out
// of it, by somebody whose work is undone or nobody knows whom.
func (p *planner) trashChanged(n *model.Node) bool {
	at := Clean(n.Path)
	was, crossed := p.folders.back(at, nil, math.MaxInt64)
	return len(crossed) > 0 && syspath.InTrash(was) != syspath.InTrash(at) &&
		slices.ContainsFunc(crossed, func(m move) bool { return m.kind != model.ChangeMove && !p.foreign(m.actor) })
}

func (p *planner) seedBelow(ctx context.Context, n *model.Node) error {
	for after := int64(0); ; {
		ids, err := p.Store.FileIDsUnder(ctx, p.w.StorageID, n.Path, n.DeletedAt != nil, after, seedStep)
		if err != nil || len(ids) == 0 {
			return err
		}
		if err := p.Store.AddRewindNodes(ctx, p.w.ID, ids); err != nil {
			return err
		}
		after = ids[len(ids)-1]
	}
}

// folderItem is what is said about a folder that was moved, or deleted for
// good; nil for one with nothing to say.
func (p *planner) folderItem(id int64, n *model.Node) *model.RewindItem {
	moves := p.folders.all[id]
	last := moves[len(moves)-1]
	at, before := last.to, last.id+1
	if n != nil {
		at, before = Clean(n.Path), math.MaxInt64
	}
	was, crossed := p.folders.back(at, nil, before)
	if syspath.InTrash(was) || !under(was, p.w.Path) || (n != nil && n.CreatedAt.UnixMilli() > p.w.AtMs) {
		return nil
	}
	// The last thing that happened to the folder itself.
	var own *move
	for i := range crossed {
		if crossed[i].node == id && !p.foreign(crossed[i].actor) {
			own = &crossed[i]
			break
		}
	}
	if own == nil {
		return nil
	}
	i := &model.RewindItem{RewindID: p.w.ID, NodeID: id, Path: at, MovedFrom: was, LastMs: own.at}
	if own.actor != nil {
		i.ChangedBy = []int64{*own.actor}
	}
	switch {
	case n == nil && syspath.InTrash(at):
		i.Path, i.MovedFrom, i.Status, i.Reason = was, "", model.RewindItemImpossible, "purged"
	case n != nil && n.DeletedAt == nil && at != was && own.kind == model.ChangeMove:
		i.Status, i.Reason = model.RewindItemSkipped, "move_not_undone"
	default:
		return nil
	}
	return i
}

// ─── What one file does not tell ───

// pair looks at the files that are gone for good and have another file at
// their place: one that was replaced on the storage itself, or by a program
// that writes a new file and deletes the old. filex takes it for a file that
// is new, and removing it would leave neither.
func (p *planner) pair(ctx context.Context) error {
	for after := p.w.StepAt; ; {
		gone, err := p.Store.ListRewindItems(ctx, p.w.ID, model.RewindItemQuery{Status: model.RewindItemImpossible, After: after, Limit: pageOf})
		if err != nil || len(gone) == 0 {
			return err
		}
		for _, g := range gone {
			after = g.ID
			if g.Kind != "file" || (g.Reason != "purged" && g.Reason != "deleted_outside") {
				continue
			}
			n, err := p.Store.GetNodeByPath(ctx, p.w.StorageID, pathkey.Hash(p.w.StorageID, g.Path))
			if err != nil || n == nil {
				continue
			}
			i, err := p.Store.RewindItemOf(ctx, p.w.ID, n.ID)
			if err != nil {
				return err
			}
			if i == nil || i.Action != model.RewindRemove {
				continue
			}
			if err := p.replaced(ctx, g, i, n); err != nil {
				return err
			}
		}
		if err := p.to(ctx, stepPair, after); err != nil {
			return err
		}
	}
}

// replaced judges i, the file n at the place g had: its versions are g's now
// (history.Store.CreateNode), so g's content can come back into it.
func (p *planner) replaced(ctx context.Context, g, i *model.RewindItem, n *model.Node) error {
	var vs []*model.NodeVersion
	if err := p.Store.EachVersionOf(ctx, []int64{n.ID}, func(v *model.NodeVersion) error { vs = append(vs, v); return nil }); err != nil {
		return err
	}
	v, exact := pick(vs, content{size: g.SeenSize, etag: g.SeenEtag, at: g.LastMs, from: g.LastMs}, p.w.AtMs)
	if v != nil {
		if ok, err := p.there(ctx, v.StorageKey); err != nil {
			return err
		} else if !ok {
			v = nil
		}
	}
	i.Selected, i.Status, i.Reason = false, model.RewindItemUncertain, "replaced_outside"
	var drop []int64
	if v != nil {
		i.Action, i.NewFiles, i.Turn = model.RewindContent, "", turnContent
		i.GoesBackTo(v)
		if exact && len(p.who) == 0 && !p.early {
			i.Status, i.Reason, i.Selected = model.RewindItemRestore, "", true
		}
		drop = append(drop, g.ID)
	}
	return p.Store.SaveRewindItems(ctx, []*model.RewindItem{i}, drop)
}

// there: the storage has an object at key.
func (p *planner) there(ctx context.Context, key string) (bool, error) {
	if key == "" {
		return false, nil
	}
	_, err := p.drv.Stat(ctx, strings.TrimPrefix(key, "/"))
	if errors.Is(err, storage.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// thereAll is there for many keys at a time.
func (p *planner) thereAll(ctx context.Context, keys []string) (map[string]bool, error) {
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		out   = make(map[string]bool, len(keys))
		first error
		slots = make(chan struct{}, statsAtOnce)
	)
	for _, k := range keys {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			ok, err := p.there(ctx, k)
			mu.Lock()
			defer mu.Unlock()
			out[k] = ok
			if err != nil && first == nil {
				first = err
			}
		}()
	}
	wg.Wait()
	return out, first
}
