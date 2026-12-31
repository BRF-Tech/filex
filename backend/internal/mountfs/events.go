package mountfs

import (
	"context"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

// What other people do while the mount is up.
//
// The server says at once which folders something changed in (cliclient's
// ChangeStream, which `filex sync` lives on too). Follow listens and does
// three things with it:
//
//   - what the mount remembers of such a folder is not trusted any more, and
//     what changed in it is told to the file managers here (OnChange);
//   - a file that is open here and was renamed or moved elsewhere goes on under
//     its new name, so that it is not saved as a second file of the old one;
//   - somebody whose open file has a newer version on the server is told
//     (Notice).
//
// ⚠⚠ None of it touches what an open file reads. That is one version from its
// open to its close (content.go), whatever arrives here.
//
// ⚠ An event is a reason to ask, never the answer. It may be late, merged with
// others, missing or made up; the server is asked what is there before anybody
// is told anything. Without events - an older server, a dropped connection, a
// file written to the storage past filex - the open files are asked about
// every lookEvery, and a listing is trusted for AttrTTL as before.

const (
	// lookEvery is how often the server is asked about files that stay open.
	lookEvery = 30 * time.Second
	// lookMax and listMax bound one round of questions: open files, folders.
	// Folders past it are asked about when somebody next opens them.
	lookMax = 64
	listMax = 32
	// eventGap is the pause between two rounds: a thousand files unpacked on
	// the server are not a thousand listings of their folder.
	eventGap = 500 * time.Millisecond
	// renameSettles is how long a name has to be gone before its file is looked
	// for under another one. Programs that keep a backup rename the document
	// away and write it anew.
	renameSettles = 2 * time.Second
	// renameTries is how often it is looked for: the folder it went to may be
	// announced later than the one it left.
	renameTries = 3
	// eventKept is how long a changed folder, or a name somebody announced, is
	// remembered to look for such a file with.
	eventKept = time.Minute
	// eventAsk bounds one question.
	eventAsk = 20 * time.Second
	// rootTrusted is how long the mounted folder is known to be there.
	rootTrusted = 2 * time.Second
	// rootEvery is every how many rounds of lookEvery it is asked about.
	rootEvery = 10
)

// NoticeKind is what a notice is about, for a program that shows it in a
// window of its own.
type NoticeKind string

const (
	// NoticeText is a sentence and nothing more.
	NoticeText NoticeKind = ""
	// NoticeNewer: the file is open here, unchanged, and the server has a newer
	// version of it.
	NoticeNewer NoticeKind = "newer"
	// NoticeNewerUnsaved: the same, and what was written here is not saved yet.
	// It will be saved beside the newer one.
	NoticeNewerUnsaved NoticeKind = "newer_unsaved"
	// NoticeRootGone: the folder that is mounted is not where it was.
	NoticeRootGone NoticeKind = "root_gone"
	// NoticeLocked: Path is an encrypted folder that is not unlocked here, and
	// something in it was to be opened or changed.
	NoticeLocked NoticeKind = "locked"
	// NoticeKeyChanged: Path is an encrypted folder whose password was changed
	// elsewhere since it was unlocked here.
	NoticeKeyChanged NoticeKind = "key_changed"
	// NoticeWaiting: the file at Path is saved once its folder is unlocked with
	// the new password. NoticeSaved: that has happened.
	NoticeWaiting NoticeKind = "waiting"
	NoticeSaved   NoticeKind = "saved"
	// NoticeInvite: Person asks to edit the file at Path together. A program
	// here has it open, which keeps everybody else from it.
	NoticeInvite NoticeKind = "invite"
	// NoticeLeft: an earlier mount did not live to upload the file at Path, or
	// several files when that is "" (recover.go).
	NoticeLeft NoticeKind = "left"
	// NoticeKept: the file at Path could not be saved, and is on this computer.
	NoticeKept NoticeKind = "kept"
	// NoticeKeptHere is NoticeKept with something the list of what is left does
	// not say: it lies here readable, or is in that list only after the mount.
	NoticeKeptHere NoticeKind = "kept_here"
)

// NoticeAction is something a notice can offer to do.
type NoticeAction string

const (
	// ActionOpenNew opens the server's version.
	ActionOpenNew NoticeAction = "open_new"
	// ActionEditTogether opens the document in filex's own editor, where
	// several people write in it at once.
	ActionEditTogether NoticeAction = "edit_together"
	// ActionUnlock asks for the password of the encrypted folder (Notice.Folder).
	ActionUnlock NoticeAction = "unlock"
	// ActionRecover lists what is on this computer and not on the server, for
	// the person to decide about.
	ActionRecover NoticeAction = "recover"
)

// Notice is something the person at this computer should know and no program
// will say.
type Notice struct {
	Kind NoticeKind
	// Path is the file in the mount, "" when it is about none.
	Path string
	// Folder is the encrypted folder it is about, by its path on the server.
	Folder string
	// Person is who did it, "" when that is not known.
	Person  string
	Actions []NoticeAction
	// Text says all of it in a sentence, in Config.Lang. ⚠ No command is in it:
	// a window has a button for Actions, and the terminal adds its line itself.
	Text string
	// Copy is where on this computer the file is, "" when Text says that.
	// Sealed: it is encrypted there.
	Copy   string
	Sealed bool
}

// ChangeKind is what happened to a file or folder on the server.
type ChangeKind int

const (
	Created ChangeKind = iota
	Modified
	Removed
	// Renamed is from Path to To, which may be in another folder.
	Renamed
)

// Change is one thing that is not as this mount last showed it.
type Change struct {
	Kind ChangeKind
	Path string
	To   string
	Dir  bool
}

// stale is a folder that changed, and what the mount last showed of it.
type stale struct {
	base map[string]*cliclient.Stat
	// whole: base is all of the folder, so what is not in it is new.
	whole bool
	at    time.Time
}

// events is what Follow works on. Its lock is a leaf: nothing is waited for,
// and no other lock is taken, while it is held.
type events struct {
	mu    sync.Mutex
	dirs  map[string]*stale
	tell  []Change
	subs  map[int]func(Change)
	next  int
	wake  chan struct{}
	ready chan struct{}

	// recent are the folders that changed a moment ago, names what was said to
	// be renamed to what, and people who is said to have saved a file.
	recent map[string]time.Time
	names  map[string]said
	people map[string]said
	// lost are the open files that are not under their name any more.
	lost map[string]*lostName
	// told is the version somebody was last told of, per file.
	told map[string]cliclient.FileVersion
	// invited is when the person was last shown an invitation, by file and by
	// who asks.
	invited map[string]time.Time

	// rootSeen is when the mounted folder was last there; rootGone, that it is
	// not and that was said; rootAsk, that something wants it asked.
	rootSeen          time.Time
	rootGone, rootAsk bool

	// every and settles are lookEvery and renameSettles, shorter in tests.
	every, settles time.Duration
}

type said struct {
	what string
	at   time.Time
}

type lostName struct {
	since time.Time
	tries int
}

func newEvents() *events {
	return &events{
		dirs: map[string]*stale{}, subs: map[int]func(Change){},
		wake: make(chan struct{}, 1), ready: make(chan struct{}, 1),
		recent: map[string]time.Time{}, names: map[string]said{}, people: map[string]said{},
		lost: map[string]*lostName{}, told: map[string]cliclient.FileVersion{}, invited: map[string]time.Time{},
		every: lookEvery, settles: renameSettles,
	}
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// OnChange has fn told what is not as the mount last showed it, until cancel.
// It is how a binding tells the operating system. fn is called by Follow, one
// change at a time, with no lock held; it may take its time.
func (f *FS) OnChange(fn func(Change)) (cancel func()) {
	e := f.events
	e.mu.Lock()
	defer e.mu.Unlock()
	id := e.next
	e.next++
	e.subs[id] = fn
	return func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.subs, id)
	}
}

// Changed says that something changed in the folders dirs: what is remembered
// of them, and of everything under them, is asked for again when it is next
// wanted. What it was is found out by Follow.
func (f *FS) Changed(dirs ...string) {
	if len(dirs) == 0 {
		return
	}
	now := time.Now()
	set := make(map[string]*stale, len(dirs))
	for _, d := range dirs {
		set[normalize(d)] = &stale{base: map[string]*cliclient.Stat{}}
	}
	f.mu.Lock()
	f.outdate(func(p string) bool { return underAny(p, set) }, set)
	for p, s := range set {
		if dir, at := f.attrs[p].listing(); dir != nil {
			s.whole, s.at, s.base = true, at, byName(dir)
		}
	}
	for p, e := range f.attrs {
		if s := set[path.Dir(p)]; s != nil && p != "/" && !e.at.Before(s.at) {
			s.base[path.Base(p)] = e.stat
		}
	}
	f.mu.Unlock()

	e := f.events
	e.mu.Lock()
	for p, s := range set {
		e.recent[p] = now
		if had := e.dirs[p]; had != nil {
			continue // what was shown before the first of them
		}
		if s.at.IsZero() && len(s.base) > 0 {
			s.at = now
		}
		e.dirs[p] = s
	}
	e.mu.Unlock()
	signal(e.wake)
}

// Renamed says that from is called to now. Like an event, it is looked into
// and not believed.
func (f *FS) Renamed(from, to string) {
	from, to = normalize(from), normalize(to)
	f.hint(f.events.names, from, to)
	f.Changed(path.Dir(from), path.Dir(to))
}

// SavedBy says that person has saved the file at p.
func (f *FS) SavedBy(p, person string) {
	p = normalize(p)
	f.hint(f.events.people, p, person)
	f.Changed(path.Dir(p))
}

func (f *FS) hint(m map[string]said, p, what string) {
	e := f.events
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(m) >= 1024 {
		clear(m)
	}
	m[p] = said{what, time.Now()}
}

func (f *FS) hinted(m map[string]said, p string) string {
	e := f.events
	e.mu.Lock()
	defer e.mu.Unlock()
	if s, ok := m[p]; ok && time.Since(s.at) < eventKept {
		return s.what
	}
	return ""
}

func underAny[V any](p string, set map[string]V) bool {
	for {
		if _, ok := set[p]; ok {
			return true
		}
		if p == "/" {
			return false
		}
		p = path.Dir(p)
	}
}

// ─────────────────────────── the stream ───────────────────────────

// Follow keeps the mount up with the server until ctx ends.
func (f *FS) Follow(ctx context.Context) {
	e := f.events
	again := make(chan struct{}, 1)
	stream := f.cfg.Client.Watch(f.heard, func() { signal(again) })
	roots := f.streamRoots(ctx)
	stream.SetRoots(roots)
	var running sync.WaitGroup
	running.Add(1)
	go func() {
		defer running.Done()
		stream.Run(ctx)
	}()
	defer running.Wait()

	// since is what each root is asked with after the connection was down: the
	// server's own mark, and the one before it. The newer one may stand for
	// events that were still on their way here.
	since := map[string][2]string{}
	round := 0
	look := time.NewTicker(e.every)
	defer look.Stop()
	for {
		due := false
		var settled <-chan time.Time
		if wait, any := f.nextLost(); any {
			settled = time.After(wait)
		}
		select {
		case <-ctx.Done():
			return
		case <-e.wake:
		case <-settled:
		case <-again:
			if now := f.streamRoots(ctx); now != nil {
				roots = now
				stream.SetRoots(roots)
			}
			for _, r := range roots {
				f.missed(ctx, r, since)
			}
			f.askRoot(ctx, true)
			signal(e.ready)
		case <-look.C:
			due = true
			round++
			for _, r := range roots {
				if stream.State() == cliclient.StreamLive && since[r][1] != "" && f.isRecent(f.mountPath(r, "")) {
					if mark, _, err := f.changes(ctx, r, since[r][1]); err == nil {
						since[r] = [2]string{since[r][1], mark}
					}
				}
			}
			if round%rootEvery == 0 {
				f.askRoot(ctx, true)
			}
		}
		f.askRoot(ctx, false)
		f.catchUp(ctx, due)
		select {
		case <-ctx.Done():
			return
		case <-time.After(eventGap):
		}
	}
}

// streamRoots are the remote folders that make up the mount, nil when that
// cannot be said now.
func (f *FS) streamRoots(ctx context.Context) []string {
	if f.rootAdapter != "" {
		return []string{f.rootAdapter + "://" + f.rootRel}
	}
	ctx, cancel := context.WithTimeout(ctx, eventAsk)
	defer cancel()
	list, err := f.cfg.Client.List(ctx, "")
	if err != nil {
		return nil
	}
	roots := make([]string, 0, len(list.Storages))
	for _, s := range list.Storages {
		roots = append(roots, s+"://")
	}
	return roots
}

// mountPath is where the folder rel of the stream's root is in the mount.
func (f *FS) mountPath(root, rel string) string {
	if f.rootAdapter != "" {
		return normalize(rel)
	}
	adapter, _, _ := strings.Cut(root, "://")
	return normalize(path.Join(adapter, rel))
}

// heard is one frame of the stream. It is called by the stream's reader.
func (f *FS) heard(t cliclient.TreeChange) {
	if t.Overflow {
		f.changedUnder(f.mountPath(t.Root, ""))
		return
	}
	dirs := make([]string, len(t.Dirs))
	for i, d := range t.Dirs {
		dirs[i] = f.mountPath(t.Root, d)
	}
	if len(dirs) == 1 && t.Name != "" && t.NewName != "" {
		f.Renamed(path.Join(dirs[0], t.Name), path.Join(dirs[0], t.NewName))
		return
	}
	f.Changed(dirs...)
}

// changedUnder is Changed when nobody says which folders under root it was.
func (f *FS) changedUnder(root string) {
	f.outdateUnder(root)
	f.Changed(f.shown(root)...)
}

func (f *FS) outdateUnder(root string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	set := map[string]*stale{root: nil}
	f.outdate(func(p string) bool { return within(p, root) }, set)
}

// shown are the folders under root somebody may be looking at: those with an
// open file in them, and the ones listed last.
func (f *FS) shown(root string) []string {
	var dirs []string
	add := func(d string) {
		if len(dirs) < listMax && within(d, root) && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	for _, c := range f.opened() {
		for p := c.at(); p != "/"; p = path.Dir(p) {
			add(path.Dir(p))
		}
	}
	type listed struct {
		p  string
		at time.Time
	}
	var all []listed
	f.mu.Lock()
	for p, e := range f.attrs {
		if dir, at := e.listing(); dir != nil {
			all = append(all, listed{p, at})
		}
	}
	f.mu.Unlock()
	sort.Slice(all, func(i, j int) bool { return all[i].at.After(all[j].at) })
	for _, l := range all {
		add(l.p)
	}
	return dirs
}

func (f *FS) isRecent(root string) bool {
	e := f.events
	e.mu.Lock()
	defer e.mu.Unlock()
	for p, at := range e.recent {
		if within(p, root) && time.Since(at) < 2*e.every {
			return true
		}
	}
	return false
}

func (f *FS) changes(ctx context.Context, remote, since string) (string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, eventAsk)
	defer cancel()
	return f.cfg.Client.Changes(ctx, remote, since)
}

// missed finds out what happened under root while nobody could say: the server
// is asked whether anything did, then which of the folders shown here it was.
func (f *FS) missed(ctx context.Context, root string, since map[string][2]string) {
	last := since[root][0]
	if last == "" {
		last = since[root][1]
	}
	mark, changed, err := f.changes(ctx, root, last)
	if err == nil {
		since[root] = [2]string{last, mark}
		if last == "" {
			since[root] = [2]string{mark, mark}
		}
	}
	if err == nil && !changed {
		return
	}
	at := f.mountPath(root, "")
	f.outdateUnder(at)
	if err == nil && last == "" {
		// The first time there is no mark to ask with, and a folder may have been
		// shown before the stream was up: what changed in between is said now.
		f.Changed(f.shown(at)...)
		return
	}
	if err == nil {
		since[root] = [2]string{mark, mark}
	}
	var dirs []string
	for _, d := range f.shown(at) {
		remote, _ := f.remoteOf(d)
		if err == nil && remote != "" {
			if _, changed, err := f.changes(ctx, remote, last); err == nil && !changed {
				continue
			}
		}
		dirs = append(dirs, d)
	}
	f.Changed(dirs...)
}

// ─────────────────────────── finding out ───────────────────────────

// listing is a folder as it was just listed; nil names: it is not there.
type listing struct {
	names map[string]*cliclient.Stat
}

// catchUp asks about what changed, and tells. due: the files that stay open
// are asked about too, whatever was said.
func (f *FS) catchUp(ctx context.Context, due bool) {
	e := f.events
	e.mu.Lock()
	dirs := e.dirs
	e.dirs = map[string]*stale{}
	for p, at := range e.recent {
		if time.Since(at) > eventKept {
			delete(e.recent, p)
		}
	}
	e.mu.Unlock()

	open := f.opened()
	wanted := map[string]bool{} // folders an open file's path goes through
	for _, c := range open {
		for p := c.at(); p != "/"; p = path.Dir(p) {
			wanted[path.Dir(p)] = true
		}
	}
	ask := make([]string, 0, len(dirs))
	for d, s := range dirs {
		if wanted[d] || !s.at.IsZero() {
			ask = append(ask, d)
		}
	}
	sort.Slice(ask, func(i, j int) bool {
		if a, b := wanted[ask[i]], wanted[ask[j]]; a != b {
			return a
		}
		return dirs[ask[i]].at.After(dirs[ask[j]].at)
	})
	listed := map[string]listing{}
	for _, d := range ask[:min(len(ask), listMax)] {
		l, err := f.relist(ctx, d)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			continue
		}
		listed[d] = l
		if l.names != nil {
			f.tell(f.differences(d, dirs[d], l.names)...)
		}
	}
	f.told()

	for _, c := range open {
		if ctx.Err() != nil {
			return
		}
		f.check(ctx, c, listed)
	}
	if due {
		for _, c := range f.longOpen() {
			f.look(ctx, c)
		}
	}
	f.checkOwned(ctx, listed)
	f.findLost(ctx)
	f.told()
}

// relist lists the folder d and remembers it.
func (f *FS) relist(ctx context.Context, d string) (listing, error) {
	ctx, cancel := context.WithTimeout(ctx, eventAsk)
	defer cancel()
	var (
		all []*cliclient.Stat
		err error
	)
	for range 3 {
		rev := f.revision()
		all, err = f.list(ctx, d)
		f.mu.Lock()
		_, inside := f.ownSince(rev, d)
		f.mu.Unlock()
		if err != nil || !inside {
			break
		}
		// Something was done here meanwhile: which of the two this shows,
		// nobody knows.
	}
	if Classify(err) == ErrNotFound {
		return listing{}, nil
	}
	if err != nil {
		return listing{}, err
	}
	return listing{names: byName(all)}, nil
}

func byName(all []*cliclient.Stat) map[string]*cliclient.Stat {
	m := make(map[string]*cliclient.Stat, len(all))
	for _, st := range all {
		m[st.Name] = st
	}
	return m
}

// outdatedListing is what was shown of the folder p before it changed, nil when
// Follow has that already or nobody wants to know.
func (f *FS) outdatedListing(p string) *stale {
	e := f.events
	e.mu.Lock()
	skip := len(e.subs) == 0 || e.dirs[p] != nil
	e.mu.Unlock()
	if skip {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	a := f.attrs[p]
	dir, at := a.listing()
	if dir == nil || (!a.stale && a.dir != nil) {
		return nil
	}
	return &stale{base: byName(dir), whole: true, at: at}
}

// differences is what is not as it was shown in the folder d.
func (f *FS) differences(d string, was *stale, now map[string]*cliclient.Stat) []Change {
	var out []Change
	ids := map[int64]string{}
	for name, st := range now {
		if _, had := was.base[name]; !had && st.ID != 0 {
			ids[st.ID] = name
		}
	}
	renamed := map[string]bool{}
	for name, st := range was.base {
		p := path.Join(d, name)
		new, there := now[name]
		switch {
		case !there && ids[st.ID] != "" && st.ID != 0:
			to := ids[st.ID]
			renamed[to] = true
			out = append(out, Change{Kind: Renamed, Path: p, To: path.Join(d, to), Dir: st.IsDir})
		case !there:
			if f.unsaved(p) == nil {
				out = append(out, Change{Kind: Removed, Path: p, Dir: st.IsDir})
			}
		case new.IsDir != st.IsDir:
			out = append(out, Change{Kind: Removed, Path: p, Dir: st.IsDir}, Change{Kind: Created, Path: p, Dir: new.IsDir})
		case !new.IsDir && (new.Size != st.Size || !new.ModTime.Equal(st.ModTime)):
			out = append(out, Change{Kind: Modified, Path: p})
		}
	}
	if was.whole {
		for name, st := range now {
			if _, had := was.base[name]; !had && !renamed[name] {
				out = append(out, Change{Kind: Created, Path: path.Join(d, name), Dir: st.IsDir})
			}
		}
	}
	return out
}

func (f *FS) tell(all ...Change) {
	e := f.events
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.subs) > 0 {
		e.tell = append(e.tell, all...)
	}
}

// told hands on what was found out. ⚠ Only Follow calls it, holding nothing: a
// kernel that is told of a change may first want an answer from this process.
func (f *FS) told() {
	e := f.events
	e.mu.Lock()
	all, subs := e.tell, make([]func(Change), 0, len(e.subs))
	e.tell = nil
	for _, fn := range e.subs {
		subs = append(subs, fn)
	}
	e.mu.Unlock()
	for _, c := range all {
		for _, fn := range subs {
			fn(c)
		}
	}
}

func (f *FS) opened() []*content {
	f.openMu.Lock()
	defer f.openMu.Unlock()
	all := make([]*content, 0, len(f.open))
	for c := range f.open {
		all = append(all, c)
	}
	return all
}

func (c *content) at() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.path
}

// check looks at one open file after the folders listed were listed anew.
func (f *FS) check(ctx context.Context, c *content, listed map[string]listing) {
	c.mu.Lock()
	p, skip, ver := c.path, !c.there || c.gone, c.ver
	c.mu.Unlock()
	if skip {
		return
	}
	for q := p; q != "/"; q = path.Dir(q) {
		if l, ok := listed[path.Dir(q)]; ok && l.names[path.Base(q)] == nil {
			f.lose(p)
			return
		}
	}
	// A listing may be behind the storage, so it only says when to ask.
	if l, ok := listed[path.Dir(p)]; ok && !ver.Same(listedAs(l.names[path.Base(p)])) {
		f.look(ctx, c)
	}
}

// longOpen are the files to ask about although nothing was said, the ones that
// were asked about longest ago first.
func (f *FS) longOpen() []*content {
	type entry struct {
		c  *content
		at time.Time
	}
	var all []entry
	for _, c := range f.opened() {
		c.mu.Lock()
		if c.there && !c.gone && time.Since(c.looked) >= f.events.every {
			all = append(all, entry{c, c.looked})
		}
		c.mu.Unlock()
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at.Before(all[j].at) })
	out := make([]*content, 0, lookMax)
	for _, e := range all[:min(len(all), lookMax)] {
		out = append(out, e.c)
	}
	return out
}

func listedAs(st *cliclient.Stat) cliclient.FileVersion {
	return st.Version()
}

// look asks which version the server has of the open file c, and tells the
// person when it is a newer one.
func (f *FS) look(ctx context.Context, c *content) {
	c.mu.Lock()
	p, now := c.path, c.now
	c.looked = time.Now()
	c.mu.Unlock()
	ver, ok := f.asks(ctx, p)
	if !ok {
		return
	}
	// ⚠ A save from here that is under way has put its version there already
	// and not said so yet.
	if !f.moving.TryLock() {
		f.Changed(path.Dir(p))
		return
	}
	defer f.moving.Unlock()
	if !c.wr.TryLock() {
		f.Changed(path.Dir(p))
		return
	}
	defer c.wr.Unlock()
	c.mu.Lock()
	kind := NoticeNewer
	if c.dirty {
		kind = NoticeNewerUnsaved
	}
	newer := c.path == p && c.now == now && !c.gone && !c.ver.Same(ver)
	if newer && c.ver.SameBytes(ver) {
		// An object store dates a file anew when it is renamed. What is open
		// here is that file, and it is read on under its new date.
		c.ver, newer = ver, false
	}
	c.mu.Unlock()
	if newer && f.tellNewer(p, kind, ver) {
		f.Changed(path.Dir(p)) // nobody may have said so: it was written past filex
	}
}

// asks is the version the server has at p. A file that is not there is looked
// for.
func (f *FS) asks(ctx context.Context, p string) (cliclient.FileVersion, bool) {
	ctx, cancel := context.WithTimeout(ctx, eventAsk)
	defer cancel()
	remote, _ := f.remoteOf(p)
	ver, _, err := f.version(ctx, remote)
	if Classify(err) == ErrNotFound {
		f.lose(p)
	}
	return ver, err == nil
}

// checkOwned is check for the documents Office has loaded and closed: only the
// `~$` file beside them is open.
func (f *FS) checkOwned(ctx context.Context, listed map[string]listing) {
	owners := f.usage()
	if len(owners.owners) == 0 {
		return
	}
	for d, l := range listed {
		for p, had := range f.ledger.documentsIn(d) {
			st := l.names[path.Base(p)]
			if st == nil || !owners.owned(p) || f.isOpen(p) || slices.ContainsFunc(had, listedAs(st).Same) {
				continue
			}
			ver, ok := f.asks(ctx, p)
			if !ok || slices.ContainsFunc(had, func(v cliclient.FileVersion) bool { return v.Same(ver) || v.SameBytes(ver) }) {
				continue
			}
			if !f.moving.TryLock() {
				f.Changed(d)
				continue
			}
			f.moving.Unlock()
			f.tellNewer(p, NoticeNewer, ver)
		}
	}
}

func (f *FS) isOpen(p string) bool {
	return slices.ContainsFunc(f.opened(), func(c *content) bool { return c.at() == p })
}

// tellNewer tells the person, once for each version, that the server has ver of
// a file that is open here. Not when that was saved here, by another program.
func (f *FS) tellNewer(p string, kind NoticeKind, ver cliclient.FileVersion) (told bool) {
	if f.ledger.isOurs(p, ver) {
		return false
	}
	e := f.events
	e.mu.Lock()
	had, known := e.told[p]
	if len(e.told) >= 1024 {
		clear(e.told)
	}
	e.told[p] = ver
	e.mu.Unlock()
	if known && had.Same(ver) {
		return false
	}
	n := Notice{Kind: kind, Path: p, Person: printable(f.hinted(e.people, p)), Actions: []NoticeAction{ActionOpenNew}}
	if documentExts[strings.ToLower(path.Ext(p))] {
		n.Actions = append(n.Actions, ActionEditTogether)
	}
	code := "server.mount." + string(kind)
	if n.Person != "" {
		code += "_by"
	}
	n.Text = srvtext.Text(f.cfg.Lang, code, srvtext.Vars{"path": p, "person": n.Person})
	f.tellPerson(n)
	return true
}

// ─────────────────────────── a file renamed elsewhere ───────────────────────────

// lose notes that the open file at p is not under its name.
func (f *FS) lose(p string) {
	e := f.events
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.lost[p] == nil {
		e.lost[p] = &lostName{since: time.Now()}
	}
	e.rootAsk = true
}

// nextLost is how long until a lost file is to be looked for.
func (f *FS) nextLost() (time.Duration, bool) {
	e := f.events
	e.mu.Lock()
	defer e.mu.Unlock()
	next, any := time.Duration(0), false
	for _, l := range e.lost {
		if wait := time.Until(l.since.Add(e.settles)); !any || wait < next {
			next, any = max(wait, 0), true
		}
	}
	return next, any
}

func (f *FS) findLost(ctx context.Context) {
	e := f.events
	var due []string
	e.mu.Lock()
	for p, l := range e.lost {
		if time.Since(l.since) >= e.settles {
			due = append(due, p)
		}
	}
	e.mu.Unlock()
	for _, p := range due {
		done := !f.isOpen(p)
		if !done {
			if !f.moving.TryLock() {
				continue // the next round
			}
			done = f.movedTo(ctx, p) != ""
			f.moving.Unlock()
		}
		e.mu.Lock()
		if l := e.lost[p]; l != nil {
			l.since = time.Now()
			if l.tries++; done || l.tries >= renameTries {
				delete(e.lost, p)
			}
		}
		e.mu.Unlock()
	}
}

// movedTo looks for the open file at p, which the server does not have under
// that name, and goes on with it under the name it has now, which it answers. p
// itself is a file that is back; "" one that was deleted, or is where this
// account does not see it.
func (f *FS) movedTo(ctx context.Context, p string) string {
	ctx, cancel := context.WithTimeout(ctx, 2*eventAsk)
	defer cancel()
	missing, here := "", listing{} // the highest name that is not there, and its folder
	for q := p; q != "/" && !f.isRoot(path.Dir(q)); q = path.Dir(q) {
		l, err := f.relist(ctx, path.Dir(q))
		if err != nil {
			return ""
		}
		if l.names[path.Base(q)] != nil {
			if q == p {
				return p
			}
			break
		}
		if l.names != nil && (len(l.names) > 0 || missing == "") {
			missing, here = q, l
		}
		if len(l.names) > 0 {
			break
		}
		// Nothing in it, or no such folder - an object store does not tell the
		// two apart: the folder may be what was renamed.
	}
	if missing == "" {
		return ""
	}
	to := f.nameNow(ctx, missing, here)
	if to == "" {
		return ""
	}
	f.moveOpen(missing, to)
	f.ledger.moved(missing, to)
	f.Forget(missing)
	f.Forget(to)
	f.tell(Change{Kind: Renamed, Path: missing, To: to, Dir: missing != p})
	signal(f.events.wake)
	return normalize(to + strings.TrimPrefix(p, missing))
}

// nameNow is what the file or folder that was at p is called now, "" when that
// cannot be said. The server's record of it is the same one under any name;
// where it has none, a rename that was announced has to fit what is there.
func (f *FS) nameNow(ctx context.Context, p string, here listing) string {
	f.mu.Lock()
	id := f.ids[p]
	f.mu.Unlock()
	find := func(d string, l listing) string {
		for name, st := range l.names {
			if id != 0 && st.ID == id && !temporary(name, path.Base(p)) {
				return path.Join(d, name)
			}
		}
		return ""
	}
	if to := find(path.Dir(p), here); to != "" {
		return to
	}
	if to := f.hinted(f.events.names, p); to != "" && !temporary(path.Base(to), path.Base(p)) {
		l := here
		if path.Dir(to) != path.Dir(p) {
			l, _ = f.relist(ctx, path.Dir(to))
		}
		if st := l.names[path.Base(to)]; st != nil && (id == 0 || st.ID == 0) {
			return to
		}
	}
	if id == 0 {
		return ""
	}
	e := f.events
	var others []string
	e.mu.Lock()
	for d := range e.recent {
		if d != path.Dir(p) && !within(d, p) {
			others = append(others, d)
		}
	}
	sort.Slice(others, func(i, j int) bool { return e.recent[others[i]].After(e.recent[others[j]]) })
	e.mu.Unlock()
	for _, d := range others[:min(len(others), listMax/2)] {
		if l, err := f.relist(ctx, d); err == nil {
			if to := find(d, l); to != "" {
				return to
			}
		}
	}
	return ""
}

// temporary reports whether name is one a program gives a document for a
// moment, or its backup for good, when was was not such a name already.
func temporary(name, was string) bool {
	is := func(n string) bool {
		if strings.HasPrefix(n, "~") || strings.HasPrefix(n, ".") || strings.HasSuffix(n, "~") {
			return true
		}
		switch strings.ToLower(path.Ext(n)) {
		case ".tmp", ".bak", ".old", ".swp":
			return true
		}
		return false
	}
	return is(name) && !is(was)
}

// ─────────────────────────── the mounted folder itself ───────────────────────────

// errRootGone is a save into a mounted folder that is not there any more. It
// is a stale file to the program.
type errRootGone struct{}

func (errRootGone) Error() string {
	return "the mounted folder is no longer in its place on the server"
}
func (errRootGone) Is(target error) bool { return target == errStale }

// askRoot asks whether the mounted folder is there still, and says so when it
// is not. now: whether or not something wants to know.
func (f *FS) askRoot(ctx context.Context, now bool) {
	e := f.events
	e.mu.Lock()
	ask := (now || e.rootAsk) && f.rootRel != "" && time.Since(e.rootSeen) > rootTrusted
	e.rootAsk = false
	e.mu.Unlock()
	if ask {
		_ = f.rooted(ctx, false)
	}
}

// rooted is errRootGone when the mounted folder is not on the server.
//
// ⚠ A save asks before it makes a file that is not there: the server makes the
// folders a file is uploaded into, and the folder somebody has renamed would be
// there twice. sure: whatever was known a moment ago.
func (f *FS) rooted(ctx context.Context, sure bool) error {
	e := f.events
	e.mu.Lock()
	trusted := f.rootRel == "" || (!sure && time.Since(e.rootSeen) <= rootTrusted)
	e.mu.Unlock()
	if trusted {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, eventAsk)
	defer cancel()
	remote, _ := f.remoteOf("/")
	st, err := f.cfg.Client.StatPath(ctx, remote)
	if Classify(err) == ErrDenied {
		// An account that was given this folder and not the one it is in.
		_, err = f.cfg.Client.ListStats(ctx, remote)
	} else if err == nil && !st.IsDir {
		err = &cliclient.APIError{Status: 404}
	}
	gone := Classify(err) == ErrNotFound
	if err != nil && !gone {
		return nil // nobody knows; the save will say what is wrong
	}
	e.mu.Lock()
	first := gone && !e.rootGone
	e.rootGone, e.rootSeen = gone, time.Time{}
	if !gone {
		e.rootSeen = time.Now()
	}
	e.mu.Unlock()
	if first {
		f.tellPerson(Notice{Kind: NoticeRootGone, Path: "/",
			Text: srvtext.Text(f.cfg.Lang, "server.mount.root_gone", srvtext.Vars{"path": remote})})
	}
	if gone {
		return errRootGone{}
	}
	return nil
}
