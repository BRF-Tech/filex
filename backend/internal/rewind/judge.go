package rewind

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/writegate"
)

// The turns of a run: a new file may hold the name of one that comes back, and
// an encrypted folder's key file is there before its files.
const (
	turnRemove  = 1
	turnKey     = 2
	turnUntrash = 3
	turnContent = 4
)

// maxNamed is how many accounts an item names.
const maxNamed = 8

// content is what a file held at a moment.
type content struct {
	size int64
	etag string
	at   int64 // when it was replaced
	from int64 // since when it held that for certain
}

// story is what happened to one file after the moment, read line by line: a
// file saved ten thousand times takes no more than one saved once.
type story struct {
	first, last *model.FileChange
	made        *model.FileChange // its create
	content     *model.FileChange // the first content change to undo
	before      int64             // the content change before that one
	replaced    int64             // the last content change so far
	moves       []move            // its own moves, through the trash too
	gone        *model.FileChange

	mine    bool // something the chosen accounts did
	unknown bool // something nobody is written down for
	others  bool // another account changed it too
	by      []int64
	lastMs  int64
}

func (t *story) add(p *planner, c *model.FileChange) {
	if t.first == nil {
		t.first = c
	}
	t.last = c
	t.lastMs = max(t.lastMs, c.AtMs)
	t.did(c.ActorID)
	mine, known := p.relevant(c.ActorID)
	switch c.Kind {
	case model.ChangeCreate:
		t.made = c
	case model.ChangeContent:
		// ⚠ The first change of the chosen accounts, and one nobody is known
		// for only until there is one: what those accounts found is the target.
		if mine && (t.content == nil || p.foreignOrUnknown(t.content.ActorID)) || !known && t.content == nil {
			t.content, t.before = c, t.replaced
		}
		t.replaced = c.AtMs
	case model.ChangeMove, model.ChangeTrash, model.ChangeUntrash:
		t.moves = append(t.moves, moveOf(c))
	case model.ChangeGone:
		t.gone = c
	}
	t.count(c.Kind, mine, known)
}

func (p *planner) foreignOrUnknown(actor *int64) bool {
	mine, _ := p.relevant(actor)
	return !mine
}

func (t *story) count(kind string, mine, known bool) {
	switch {
	case mine:
		t.mine = true
	case !known:
		t.unknown = true
	case kind != model.ChangeMove:
		t.others = true
	}
}

func (t *story) did(actor *int64) {
	if actor != nil && len(t.by) < maxNamed && !slices.Contains(t.by, *actor) {
		t.by = append(t.by, *actor)
	}
}

// judgePage judges the next items, and answers how many it did.
func (p *planner) judgePage(ctx context.Context) (int, error) {
	items, err := p.Store.NextRewindUnjudged(ctx, p.w.ID, pageOf)
	if err != nil || len(items) == 0 {
		return 0, err
	}
	ids := make([]int64, len(items))
	for i, it := range items {
		ids[i] = it.NodeID
	}
	// ⚠ The rows before the journal: a change in between is one the run finds
	// (the file is not what the item says), never one that is undone unseen.
	read, err := p.Store.LastFileChange(ctx)
	if err != nil {
		return 0, err
	}
	nodes := map[int64]*model.Node{}
	rows, err := p.Store.NodesByID(ctx, ids)
	if err != nil {
		return 0, err
	}
	for _, n := range rows {
		nodes[n.ID] = n
	}
	stories := map[int64]*story{}
	if err := p.Store.EachChangeOf(ctx, ids, p.w.AtMs, math.MaxInt64, func(c *model.FileChange) error {
		if stories[c.NodeID] == nil {
			stories[c.NodeID] = &story{}
		}
		stories[c.NodeID].add(p, c)
		return nil
	}); err != nil {
		return 0, err
	}
	versions := map[int64][]*model.NodeVersion{}
	if err := p.Store.EachVersionOf(ctx, ids, func(v *model.NodeVersion) error {
		versions[v.NodeID] = append(versions[v.NodeID], v)
		return nil
	}); err != nil {
		return 0, err
	}
	var judged []*model.RewindItem
	var drop []int64
	keys := map[int64][]string{} // what an item needs on the storage
	var all []string
	for _, i := range items {
		t := stories[i.NodeID]
		if t == nil {
			t = &story{}
		}
		if i.SeenChange = read; t.last != nil {
			i.SeenChange = t.last.ID
		}
		if !p.judge(i, nodes[i.NodeID], t, versions[i.NodeID]) {
			drop = append(drop, i.ID)
			continue
		}
		judged = append(judged, i)
		if i.VersionID != nil {
			for _, v := range versions[i.NodeID] {
				if v.ID == *i.VersionID {
					keys[i.ID] = append(keys[i.ID], v.StorageKey)
				}
			}
		}
		if i.Action == model.RewindUntrash || i.Action == model.RewindUntrashContent {
			keys[i.ID] = append(keys[i.ID], nodes[i.NodeID].Path)
		}
		all = append(all, keys[i.ID]...)
	}
	there, err := p.thereAll(ctx, all)
	if err != nil {
		return 0, err
	}
	for _, i := range judged {
		for _, k := range keys[i.ID] {
			if !there[k] {
				i.Judge(model.RewindItemImpossible, "bytes_missing")
			}
		}
	}
	if err := p.guard(ctx, judged, nodes); err != nil {
		return 0, err
	}
	for _, i := range judged {
		switch i.Status {
		case model.RewindItemRestore, model.RewindItemFromTrash, model.RewindItemCreated:
			i.Selected = true
		case model.RewindItemImpossible, model.RewindItemSkipped:
			i.Action, i.NewFiles, i.Turn = "", "", 0
		}
	}
	return len(items), p.Store.SaveRewindItems(ctx, judged, drop)
}

// judge says what is to be done with one file; false for nothing at all.
func (p *planner) judge(i *model.RewindItem, n *model.Node, t *story, vs []*model.NodeVersion) bool {
	live := n != nil && n.DeletedAt == nil
	inTrash := n != nil && n.DeletedAt != nil && !trash.Vanished(n)
	at, before := "", int64(math.MaxInt64)
	switch {
	case n != nil:
		at = Clean(n.Path)
		i.SizeNow, i.SeenPath, i.SeenEtag, i.SeenSize = n.Size, n.Path, n.Etag, n.Size
	case t.last == nil:
		return false
	default:
		at, before = Clean(t.last.Path), t.last.ID+1
		if t.last.DestPath != "" {
			at = Clean(t.last.DestPath)
		}
	}
	was, crossed := p.folders.back(at, t.moves, before)
	var trashed *move // what put it where it is now
	for k := range crossed {
		m := &crossed[k]
		if m.node != i.NodeID && m.kind != model.ChangeMove { // its folder's; its own are counted
			t.lastMs = max(t.lastMs, m.at)
			t.did(m.actor)
			mine, known := p.relevant(m.actor)
			t.count(m.kind, mine, known)
		}
		if trashed == nil && m.kind == model.ChangeTrash {
			trashed = m
		}
	}
	i.Path, i.LastMs, i.ChangedBy = at, t.lastMs, t.by
	if inTrash {
		place, known := trash.OriginalPath(n)
		if i.Path = Clean(place); !known {
			i.Judge(model.RewindItemImpossible, "place_unknown")
			return t.mine || t.unknown
		}
	}
	if was != i.Path {
		i.MovedFrom = was
	}
	if i.LastMs == 0 && n != nil && n.DeletedAt != nil {
		i.LastMs = n.DeletedAt.UnixMilli()
	}

	if t.made != nil {
		return live && under(at, p.w.Path) && p.judgeMade(i, n, t, vs, crossed)
	}
	if syspath.InTrash(was) {
		if !live || !under(at, p.w.Path) || (!t.mine && !t.unknown) {
			return false
		}
		i.Action, i.NewFiles, i.Turn = model.RewindRemove, p.w.NewFiles, turnRemove
		i.MovedFrom = ""
		i.Judge(model.RewindItemUncertain, "was_in_trash")
		return true
	}
	if !under(was, p.w.Path) {
		if live && under(at, p.w.Path) && movedItself(i.NodeID, crossed) && (t.mine || t.unknown) {
			i.Judge(model.RewindItemSkipped, "moved_in")
			return true
		}
		return false
	}
	switch {
	case live:
		return p.judgeLive(i, n, t, vs, crossed)
	case inTrash:
		return p.judgeTrashed(i, n, t, vs, trashed)
	}
	return p.judgeGone(i, n, t, was)
}

func movedItself(node int64, crossed []move) bool {
	return slices.ContainsFunc(crossed, func(m move) bool { return m.node == node && m.kind == model.ChangeMove })
}

// judgeMade: a file that was not there at the moment.
func (p *planner) judgeMade(i *model.RewindItem, n *model.Node, t *story, vs []*model.NodeVersion, crossed []move) bool {
	mine, known := p.relevant(t.made.ActorID)
	if known && !mine {
		// Another account made it; the chosen ones may have written over it.
		return t.content != nil && p.judgeLive(i, n, t, vs, crossed)
	}
	i.MovedFrom = ""
	i.Action, i.NewFiles, i.Turn = model.RewindRemove, p.w.NewFiles, turnRemove
	switch {
	case t.others:
		i.Judge(model.RewindItemConflict, "other_account")
	case t.made.Source == model.ChangeByScan && n.BackendMtime != nil && n.BackendMtime.UnixMilli() <= p.w.AtMs:
		// Found on the storage after the moment, written before it.
		i.Judge(model.RewindItemUncertain, "found_by_scan")
	case !known:
		i.Judge(model.RewindItemUncertain, "unknown_account")
	default:
		i.Judge(model.RewindItemCreated, "")
	}
	return true
}

// judgeLive: a file that was there and is.
func (p *planner) judgeLive(i *model.RewindItem, n *model.Node, t *story, vs []*model.NodeVersion, crossed []move) bool {
	target, changed := p.target(n, t, vs)
	if !changed {
		if movedItself(i.NodeID, crossed) && i.MovedFrom != "" && (t.mine || t.unknown) {
			i.Judge(model.RewindItemSkipped, "move_not_undone")
			return true
		}
		return false
	}
	i.Action, i.Turn = model.RewindContent, turnContent
	v, exact := pick(vs, target, p.w.AtMs)
	if v == nil {
		size := target.size
		i.SizeThen = &size
		i.Judge(model.RewindItemImpossible, p.lost(t))
		return true
	}
	i.GoesBackTo(v)
	p.settle(i, t, model.RewindItemRestore, exact, v)
	return true
}

// target is what the file held at the moment, or before the first change of
// the chosen accounts; false when that is what it holds.
func (p *planner) target(n *model.Node, t *story, vs []*model.NodeVersion) (content, bool) {
	var c content
	if t.content != nil {
		c = content{size: t.content.Size, etag: t.content.Etag, at: t.content.AtMs, from: max(t.before, p.w.AtMs)}
	}
	// Before the journal the versions tell, but not whose they are: the first
	// one after the moment is what the file held at it. ⚠ One made in the very
	// millisecond the journal began counts too: whether its change was written
	// down is not known, and it holds the older content either way.
	if v := firstAfter(vs, p.w.AtMs); p.early && v != nil {
		at := v.CreatedAt.UnixMilli()
		if (p.w.RecordSince == nil || at <= *p.w.RecordSince) && (t.content == nil || at <= c.at) {
			c = content{size: v.Size, etag: v.Etag, at: at, from: at}
			t.unknown = true
		}
	}
	if c.at == 0 {
		return c, false
	}
	return c, c.size != n.Size || c.etag != n.Etag || c.etag == ""
}

func firstAfter(vs []*model.NodeVersion, atMs int64) *model.NodeVersion {
	for _, v := range vs {
		if v.CreatedAt.UnixMilli() > atMs {
			return v
		}
	}
	return nil
}

// lost is why the content of then is nowhere.
func (p *planner) lost(t *story) string {
	if t.content != nil && t.content.Source == model.ChangeByScan {
		return "changed_outside"
	}
	return "not_kept"
}

// judgeTrashed: a file that was there and is in the trash.
func (p *planner) judgeTrashed(i *model.RewindItem, n *model.Node, t *story, vs []*model.NodeVersion, trashed *move) bool {
	if trashed != nil && p.foreign(trashed.actor) && !t.mine {
		return false
	}
	if trashed == nil && len(p.who) > 0 && n.DeletedBy != nil && !p.who[*n.DeletedBy] {
		return false
	}
	i.Action, i.Turn = model.RewindUntrash, turnUntrash
	if syspath.IsKeyFile(i.Path) {
		i.Turn = turnKey
	}
	size := n.Size
	i.SizeThen = &size
	if target, changed := p.target(n, t, vs); changed {
		v, exact := pick(vs, target, p.w.AtMs)
		if v == nil {
			i.Judge(model.RewindItemUncertain, "trash_content_changed")
			return true
		}
		i.Action = model.RewindUntrashContent
		i.GoesBackTo(v)
		p.settle(i, t, model.RewindItemFromTrash, exact, v)
		return true
	}
	p.settle(i, t, model.RewindItemFromTrash, true, nil)
	return true
}

// judgeGone: a file that was there and is nowhere.
func (p *planner) judgeGone(i *model.RewindItem, n *model.Node, t *story, was string) bool {
	if !t.mine && !t.unknown {
		return false
	}
	i.Path, i.MovedFrom = was, ""
	reason := "purged"
	if t.gone != nil && t.gone.Source == model.ChangeByScan || t.gone == nil && n != nil {
		reason = "deleted_outside"
	}
	// What it held, for the file that may be at its place now (pair).
	from := t.content
	if from == nil {
		from = t.last
	}
	if from != nil {
		i.SeenSize, i.SeenEtag = from.Size, from.Etag
		size := from.Size
		i.SizeThen = &size
	}
	i.Judge(model.RewindItemImpossible, reason)
	return true
}

// settle gives i its status: good, unless something about it is not certain.
func (p *planner) settle(i *model.RewindItem, t *story, good string, exact bool, v *model.NodeVersion) {
	switch {
	case t.others:
		i.Judge(model.RewindItemConflict, "other_account")
	case t.unknown && len(p.who) > 0:
		i.Judge(model.RewindItemUncertain, "unknown_account")
	case p.early:
		i.Judge(model.RewindItemUncertain, "before_record")
	case p.inGap(t):
		i.Judge(model.RewindItemUncertain, "record_gap")
	case !exact && v.CreatedAt.UnixMilli() <= p.w.AtMs:
		i.Judge(model.RewindItemUncertain, "older_version")
	case !exact:
		i.Judge(model.RewindItemUncertain, "later_version")
	default:
		i.Judge(good, "")
	}
}

// inGap: a change that is not in the journal may have come before the first
// one that is, and what the file held then is not what it held at the moment.
func (p *planner) inGap(t *story) bool {
	first := int64(math.MaxInt64)
	if t.first != nil {
		first = t.first.AtMs
	}
	return slices.ContainsFunc(p.gaps, func(g [2]int64) bool { return g[1] >= p.w.AtMs && g[0] <= first })
}

// pick is the version that holds c, and whether it is certainly that; else the
// nearest: the newest from before the moment, or the first after it.
//
// Without an ETag the time tells: a version is made right before the content
// is replaced, so it is one of that size made while the file held c. ⚠ The
// clock counts milliseconds, and quick saves share one: of those made in the
// very one of the change, the first is c and the next already what replaced it.
func pick(vs []*model.NodeVersion, c content, atMs int64) (*model.NodeVersion, bool) {
	var best *model.NodeVersion
	var off int64
	sure := 0
	for _, v := range vs {
		if v.Size != c.size || v.Etag != c.etag || v.StorageKey == "" {
			continue
		}
		made := v.CreatedAt.UnixMilli()
		d := max(made-c.at, c.at-made)
		if c.etag == "" {
			how := 1
			switch {
			case made > c.at || (made < c.from && d > 5000):
				continue
			case made > c.from && made < c.at:
				how = 4
			case made == c.at:
				how = 3
			case made == c.from:
				how = 2
			}
			if how > sure || (how == sure && how != 3) {
				best, sure = v, how
			}
			continue
		}
		if best == nil || d <= off {
			best, off = v, d
		}
	}
	if best != nil {
		return best, true
	}
	for _, v := range vs { // the oldest first
		if v.StorageKey == "" {
			continue
		}
		if v.CreatedAt.UnixMilli() <= atMs {
			best = v
		} else if best == nil {
			return v, false
		}
	}
	return best, false
}

// ─── What is left alone ───

// guard turns the items a run would leave alone into that, with the reason.
func (p *planner) guard(ctx context.Context, items []*model.RewindItem, nodes map[int64]*model.Node) error {
	var at []*model.RewindItem
	var ids []int64
	var rels []string
	for _, i := range items {
		if i.Status == model.RewindItemImpossible || i.Status == model.RewindItemSkipped {
			continue
		}
		at, ids, rels = append(at, i), append(ids, i.NodeID), append(rels, i.Path)
	}
	if len(at) == 0 {
		return nil
	}
	g, err := p.asks(ctx, p.w.StorageID, ids, rels)
	if err != nil {
		return err
	}
	for _, i := range at {
		if why := p.inSealed(i.Path); why != "" {
			i.Judge(model.RewindItemSkipped, why)
			continue
		}
		why, err := g.refuses(i, nodes[i.NodeID], p.coedit[i.Path])
		if err != nil {
			return err
		}
		if why != "" {
			i.Judge(model.RewindItemSkipped, why)
		}
	}
	return nil
}

// inSealed: the file is below a folder that was encrypted, or whose key was
// changed, after the moment. What it held then would be readable in there, or
// sealed with a key nobody has any more.
func (p *planner) inSealed(rel string) string {
	for dir := dirOf(rel); ; dir = dirOf(dir) {
		if p.sealed[dir] {
			return "encrypted_since"
		}
		if dir == "" {
			return ""
		}
	}
}

// gates is who has a hand on some files, asked for all of them at once.
type gates struct {
	locks  writegate.Locks
	held   map[string]*model.FileLock
	office map[int64]bool
}

func (s *Service) asks(ctx context.Context, storageID int64, nodes []int64, rels []string) (*gates, error) {
	g := &gates{}
	if s.ACL != nil {
		g.locks = s.ACL.Locks(ctx, storageID)
	}
	var err error
	if s.Locks != nil {
		if g.held, err = s.Locks.OnMany(ctx, time.Now(), storageID, rels); err != nil {
			return nil, err
		}
	}
	g.office, err = s.Store.OfficeNodesOpen(ctx, nodes, time.Now().Unix())
	return g, err
}

// refuses is why a run leaves i alone, "" when it does not. The error is one
// of not knowing.
func (g *gates) refuses(i *model.RewindItem, n *model.Node, edited bool) (string, error) {
	live := n != nil && n.DeletedAt == nil
	switch {
	case live && syspath.IsKeyFile(i.Path):
		return "key_file", nil
	case live && n.TransferState == model.TransferStateStaged:
		return "upload_pending", nil
	case live && (g.office[i.NodeID] || edited):
		return "open_in_editor", nil
	}
	if g.held[i.Path] != nil {
		return "locked_file", nil
	}
	target := writegate.Writes(i.Path)
	if syspath.IsKeyFile(i.Path) {
		target = target.RewritesKeyFile()
	}
	var (
		app      *writegate.LockedError
		vault    *writegate.VaultPathError
		reserved *syspath.ReservedError
	)
	switch err := writegate.Check(g.locks, 0, target); {
	case err == nil:
		return "", nil
	case errors.As(err, &app):
		return "locked_app", nil
	case errors.As(err, &vault):
		return "vault", nil
	case errors.As(err, &reserved):
		return "reserved", nil
	default:
		return "", err
	}
}
