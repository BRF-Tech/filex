package ondemand

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/cloudfiles"
	"github.com/brf-tech/filex/backend/internal/homename"
	"github.com/brf-tech/filex/backend/internal/localname"
)

// DefaultBlock is how much one ReadRange asks the server for: the
// `filex mount` block size.
const DefaultBlock = 4 << 20

// inflightFor is how long a delete or rename Windows asked about counts as
// still happening when no completion arrives (it was cancelled, or failed).
const inflightFor = 30 * time.Second

// Provider serves one on-demand pair: the local Root shows the server
// folder Remote. It implements cloudfiles.Provider; the CLI connects it.
type Provider struct {
	Root string // absolute local folder (the sync root)
	// Remote is the server folder the root shows (adapter://path), or ""
	// for the account's storages: then the root holds one folder per
	// storage (the filex folder's own layout, <root>/<storage>/<path>), and
	// Storages, when set, says which.
	Remote   string
	Storages []string
	R        Remote
	P        Platform
	Queue    *Queue
	// Report receives every event; nil drops them.
	Report func(Event)
	// GOOS is the system whose name rules apply ("windows"; tests set it).
	GOOS string
	// Block is the ReadRange size (DefaultBlock when 0).
	Block int64
	// Skip, when set, names local paths inside the root that belong to
	// something else (a kept pair): they are never uploaded or touched.
	Skip func(path string) bool
	// HomeNames, when set, names the accounts' own folders the server told
	// of (wire path → owner's label): a placeholder made for one is named
	// after its owner instead of its uid (internal/homename, GitHub #163).
	// Called inside Windows' callbacks: it must answer without waiting.
	HomeNames func() homename.Names

	mu sync.Mutex
	// changed holds local folders that turned out stale; the next Refresh
	// looks at them.
	changed map[string]bool
	// inflight holds paths Windows asked to delete or rename whose
	// completion has not arrived: until it does, the disk and the queue
	// disagree, and a refresh would undo the change.
	inflight map[string]time.Time
	// self holds paths this process is deleting or renaming itself (a
	// server change carried here): their callbacks are not new changes.
	self map[string]time.Time
	// told holds items already reported as impossible to upload.
	told map[string]bool
	// unsettled: the last Scan left a file alone because it was written a
	// moment ago (Settle); see Unsettled.
	unsettled bool

	// fetching counts the FetchData calls running now. Its own lock: it is
	// held while the start or end of a busy span is reported, so the two
	// reports cannot pass each other on the way out.
	fetchMu  sync.Mutex
	fetching int

	// freeMu: FreeUnpinned runs from the change watcher and from Scan.
	freeMu sync.Mutex

	// fsRename and fsRemove are the file system's (os.Rename,
	// os.RemoveAll); tests swap them so a fake platform's state moves with
	// the files, as the real one's does (it lives in the file).
	fsRename func(from, to string) error
	fsRemove func(path string) error
}

func (p *Provider) osRename(from, to string) error {
	if p.fsRename != nil {
		return p.fsRename(from, to)
	}
	return os.Rename(from, to)
}

func (p *Provider) osRemove(path string) error {
	if p.fsRemove != nil {
		return p.fsRemove(path)
	}
	return p.removeTree(path)
}

// removeTree is os.RemoveAll that never reads a folder Windows has not
// listed: reading one from this process makes Windows ask this provider
// for its listing, so a removal would first list, from the server, a
// folder the server no longer has. Such a folder is empty on the disk and
// is removed as it is.
func (p *Provider) removeTree(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		if st, err := p.P.State(path); err != nil || !st.Placeholder || !st.Partial {
			entries, err := os.ReadDir(path)
			if err != nil {
				return err
			}
			for _, e := range entries {
				if err := p.removeTree(filepath.Join(path, e.Name())); err != nil {
					return err
				}
			}
		}
	}
	return os.Remove(path)
}

var _ cloudfiles.Provider = (*Provider)(nil)

func (p *Provider) report(e Event) {
	if p.Report != nil {
		p.Report(e)
	}
}

func (p *Provider) goos() string {
	if p.GOOS == "" {
		return "windows"
	}
	return p.GOOS
}

func (p *Provider) block() int64 {
	if p.Block <= 0 {
		return DefaultBlock
	}
	return p.Block
}

// rel is path relative to the root with forward slashes; "" for the root.
func (p *Provider) rel(path string) (string, error) {
	r, err := filepath.Rel(p.Root, path)
	if err != nil {
		return "", err
	}
	if r == "." {
		return "", nil
	}
	r = filepath.ToSlash(r)
	if r == ".." || strings.HasPrefix(r, "../") {
		return "", fmt.Errorf("ondemand: %s is outside %s", path, p.Root)
	}
	return r, nil
}

// joinRemote appends a server name to a remote path; under "" (the list
// of storages) the name is a storage.
func joinRemote(dir, name string) string {
	if dir == "" {
		return name + "://"
	}
	if strings.HasSuffix(dir, "://") || strings.HasSuffix(dir, "/") {
		return dir + name
	}
	return dir + "/" + name
}

// parentRemote is the folder holding remote ("adapter://" for a top item,
// "" for a storage itself).
func parentRemote(remote string) string {
	i := strings.Index(remote, "://")
	if i < 0 {
		return remote
	}
	rel := strings.TrimSuffix(remote[i+3:], "/")
	if rel == "" {
		return ""
	}
	j := strings.LastIndex(rel, "/")
	if j < 0 {
		return remote[:i+3]
	}
	return remote[:i+3] + rel[:j]
}

// baseRemote is the last name of remote: the item's name, or the storage's
// for "adapter://".
func baseRemote(remote string) string {
	rel := remote
	if i := strings.Index(rel, "://"); i >= 0 {
		// The scheme's own slashes first: trimming the trailing one of
		// "s3://" before looking for "://" lost the storage's name.
		if strings.Trim(rel[i+3:], "/") == "" {
			return rel[:i] // a storage
		}
		rel = rel[i+3:]
	}
	rel = strings.TrimSuffix(rel, "/")
	if j := strings.LastIndex(rel, "/"); j >= 0 {
		return rel[j+1:]
	}
	return rel
}

// serverName is what the item called local is called on the server: the
// name in its identity, which differs from the local one when Windows
// cannot hold the server's name (a safe or numbered form here) and is kept
// in step when the item is renamed here (Renamed); the local name for an
// item without one.
func (p *Provider) serverName(local string, id *Identity) string {
	if id != nil && id.Name != "" {
		return id.Name
	}
	return local
}

// identityAt is the identity of the placeholder at path (nil when it is not
// one, or carries none this package wrote).
func (p *Provider) identityAt(path string) *Identity {
	st, err := p.P.State(path)
	if err != nil || !st.Placeholder {
		return nil
	}
	id, err := DecodeIdentity(st.Identity)
	if err != nil {
		return nil
	}
	return &id
}

// remoteOf rebuilds the remote path of a local path from the local tree:
// each level's server name comes from its own identity. leaf, when given, is
// the item's identity (for an item that is already gone from the disk).
func (p *Provider) remoteOf(path string, leaf []byte) (string, error) {
	r, err := p.rel(path)
	if err != nil {
		return "", err
	}
	if r == "" {
		return p.Remote, nil
	}
	parts := strings.Split(r, "/")
	remote := p.Remote
	cur := p.Root
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		var id *Identity
		if i == len(parts)-1 && leaf != nil {
			if v, err := DecodeIdentity(leaf); err == nil {
				id = &v
			}
		} else {
			id = p.identityAt(cur)
		}
		remote = joinRemote(remote, p.serverName(part, id))
	}
	return remote, nil
}

// FetchPlaceholders lists the server folder behind req.Path.
//
// ⚠ It never reads the folder itself: a listing from this process of a
// folder Windows is still filling may wait for this very callback. What is
// there already is skipped by the platform (ERROR_ALREADY_EXISTS per entry).
func (p *Provider) FetchPlaceholders(ctx context.Context, req *cloudfiles.Request) ([]cloudfiles.Placeholder, error) {
	remote, err := p.remoteOf(req.Path, nil)
	if err != nil {
		return nil, err
	}
	l, err := p.list(ctx, remote)
	if err != nil {
		p.report(Event{Code: "ondemand.list_failed", Path: req.Path, Params: map[string]any{"error": err.Error()}})
		return nil, err
	}
	return p.placeholders(req.Path, remote, l, map[string]bool{}), nil
}

// placeholders turns a listing of the server folder remote into the
// placeholders to create in dir, leaving out what is there already (taken
// holds the keys of the local names) and what the MVP does not show. Two
// server names that are one name here (case, or the same safe form) get
// numbered local names. An account's own folder gets its owner's name
// (homeNamed).
func (p *Provider) placeholders(dir, remote string, l *Listing, taken map[string]bool) []cloudfiles.Placeholder {
	goos := p.goos()
	added := map[string]bool{}
	homes := p.homesIn(remote, l, taken)
	var out []cloudfiles.Placeholder
	for _, e := range l.Entries {
		if e.E2E {
			continue
		}
		if name := homes.name(e, added, taken); name != "" {
			if ph, err := placeholderFor(name, e, l.ReadOnly); err == nil {
				added[localname.Key(name, goos)] = true
				out = append(out, ph)
				continue
			}
		}
		safe := localname.Safe(e.Name, goos)
		name, key, skip := safe, "", false
		for n := 2; ; n++ {
			key = localname.Key(name, goos)
			if !added[key] && !taken[key] {
				break
			}
			if !added[key] && p.shows(filepath.Join(dir, name), e) {
				skip = true
				break
			}
			if n > 99 {
				skip = true
				p.report(Event{Code: "ondemand.name_skipped", Path: filepath.Join(dir, safe), Params: map[string]any{"error": "too many names that are one name here"}})
				break
			}
			name = localname.Numbered(safe, n, goos)
		}
		if skip {
			continue
		}
		ph, err := placeholderFor(name, e, l.ReadOnly)
		if err != nil {
			p.report(Event{Code: "ondemand.name_skipped", Path: filepath.Join(dir, name), Params: map[string]any{"error": err.Error()}})
			continue
		}
		added[key] = true
		out = append(out, ph)
	}
	return out
}

// homeNamed holds, for one listing, the accounts' own folders it holds and
// the names the rest of it takes (the rules: internal/homename).
type homeNamed struct {
	goos   string
	labels map[string]string // server name → owner's label
	wants  map[string]int    // key of a label's name → own folders wanting it
	listed map[string]bool   // keys of the other entries' own names
}

// homesIn reads which entries of l (the server folder remote) are accounts'
// own folders new to dir: one whose uid is a name here already (a placeholder
// made before 0.68.2) keeps it.
func (p *Provider) homesIn(remote string, l *Listing, taken map[string]bool) *homeNamed {
	if p.HomeNames == nil {
		return nil
	}
	names := p.HomeNames()
	if len(names) == 0 {
		return nil
	}
	goos := p.goos()
	h := &homeNamed{goos: goos, labels: map[string]string{}, wants: map[string]int{}, listed: map[string]bool{}}
	for _, e := range l.Entries {
		label := ""
		if e.Dir && !e.E2E && homename.IsUID(e.Name) && !taken[localname.Key(localname.Safe(e.Name, goos), goos)] {
			label = names.Label(joinRemote(remote, e.Name))
		}
		if label == "" {
			h.listed[localname.Key(localname.Safe(e.Name, goos), goos)] = true
			continue
		}
		h.labels[e.Name] = label
		if n := homename.Local(label, goos); n != "" {
			h.wants[localname.Key(n, goos)]++
		}
	}
	if len(h.labels) == 0 {
		return nil
	}
	return h
}

// name is the local name of the own folder e, "" when e is not one or no
// name of its owner is free: its owner's name, or that name marked with the
// uid when two own folders want it or anything here or in the listing has
// it.
func (h *homeNamed) name(e Entry, added, taken map[string]bool) string {
	if h == nil {
		return ""
	}
	label, ok := h.labels[e.Name]
	if !ok {
		return ""
	}
	free := func(n string) bool {
		k := localname.Key(n, h.goos)
		return n != "" && !added[k] && !taken[k] && !h.listed[k]
	}
	if n := homename.Local(label, h.goos); h.wants[localname.Key(n, h.goos)] < 2 && free(n) {
		return n
	}
	if n := homename.Marked(label, e.Name, h.goos); free(n) {
		return n
	}
	return ""
}

// shows reports whether the local item at path already stands for e: a
// placeholder made from it, or an ordinary file or folder (a kept pair, or
// something new that Scan uploads), which is left alone.
func (p *Provider) shows(path string, e Entry) bool {
	id := p.identityAt(path)
	return id == nil || id.Name == e.Name
}

// FetchData reads [offset, offset+length) of the file from the server.
func (p *Provider) FetchData(ctx context.Context, req *cloudfiles.Request, offset, length int64, w *cloudfiles.DataWriter) error {
	p.fetchStarted(req.Path)
	defer p.fetchEnded()
	id, err := DecodeIdentity(req.Identity)
	if err != nil {
		return err
	}
	if id.Dir {
		return errors.New("ondemand: data asked for a folder")
	}
	remote, err := p.remoteOf(req.Path, req.Identity)
	if err != nil {
		return err
	}
	// The server's file must still be the one this placeholder shows:
	// bytes of a newer version under the old size would be a corrupt file.
	cur, err := p.R.Stat(ctx, remote)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			p.markChanged(filepath.Dir(req.Path))
		}
		return err
	}
	if !id.sameSignature(*cur) {
		p.markChanged(filepath.Dir(req.Path))
		p.report(Event{Code: "ondemand.changed_on_server", Path: req.Path})
		return fmt.Errorf("ondemand: %s changed on the server; it is refreshed and can be opened again", remote)
	}
	for end := offset + length; offset < end; {
		n := p.block()
		if n > end-offset {
			n = end - offset
		}
		b, err := p.R.ReadRange(ctx, remote, offset, n)
		if err != nil {
			return err
		}
		if len(b) == 0 {
			return fmt.Errorf("ondemand: %s ended at %d of %d", remote, offset, end)
		}
		if _, err := w.Write(b); err != nil {
			return err
		}
		offset += int64(len(b))
	}
	return nil
}

// fetchStarted and fetchEnded bracket one FetchData. The first download of a
// busy span reports ondemand.fetching, the last one's end ondemand.fetched:
// the desktop app neither installs an update (which stops this process) nor
// lets the computer sleep while a program waits for a file.
func (p *Provider) fetchStarted(path string) {
	p.fetchMu.Lock()
	defer p.fetchMu.Unlock()
	p.fetching++
	if p.fetching == 1 {
		p.report(Event{Code: "ondemand.fetching", Path: path})
	}
}

func (p *Provider) fetchEnded() {
	p.fetchMu.Lock()
	defer p.fetchMu.Unlock()
	p.fetching--
	if p.fetching == 0 {
		p.report(Event{Code: "ondemand.fetched"})
	}
}

func (p *Provider) markChanged(dir string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.changed == nil {
		p.changed = map[string]bool{}
	}
	p.changed[dir] = true
}

// takeChanged returns and forgets the folders markChanged collected.
func (p *Provider) takeChanged() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for d := range p.changed {
		out = append(out, d)
	}
	p.changed = nil
	return out
}

func mark(m *map[string]time.Time, path string) {
	if *m == nil {
		*m = map[string]time.Time{}
	}
	(*m)[path] = now()
}

// isSelf reports whether path is (under) something this process is
// changing itself.
func (p *Provider) isSelf(path string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for s, t := range p.self {
		if now().Sub(t) > inflightFor {
			delete(p.self, s)
			continue
		}
		if path == s || strings.HasPrefix(path, s+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// markSelf says the next callbacks for path (and below) come from this
// process. The entry goes when the completion for path itself arrives, or
// after inflightFor.
func (p *Provider) markSelf(path string) {
	p.mu.Lock()
	mark(&p.self, path)
	p.mu.Unlock()
}

func (p *Provider) clearSelf(paths ...string) {
	p.mu.Lock()
	for _, s := range paths {
		delete(p.self, s)
	}
	p.mu.Unlock()
}

// selfDo runs fn (a delete or rename of path) with its callbacks ignored.
func (p *Provider) selfDo(path string, fn func() error) error {
	p.markSelf(path)
	return fn()
}

func (p *Provider) startInflight(path string) {
	p.mu.Lock()
	mark(&p.inflight, path)
	p.mu.Unlock()
}

func (p *Provider) endInflight(path string) {
	p.mu.Lock()
	delete(p.inflight, path)
	p.mu.Unlock()
}

// busy reports whether a change made here may not be in the queue yet.
func (p *Provider) busy() bool {
	if p.Queue != nil && p.Queue.Len() > 0 {
		return true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for s, t := range p.inflight {
		if now().Sub(t) > inflightFor {
			delete(p.inflight, s)
			continue
		}
		return true
	}
	return false
}

// errReadOnly is the refusal for an item the account may not change.
var errReadOnly = errors.New("ondemand: read-only on the server")

// errStorageLevel is the refusal for a change to the list of storages (the
// root, when it shows storages): a storage is not made, renamed or removed
// from a file manager window.
var errStorageLevel = errors.New("ondemand: the storages themselves cannot be changed here")

// storageLevel reports whether path is a storage folder or something put
// beside them (the root shows storages, and path is directly in it).
func (p *Provider) storageLevel(path string) bool {
	return p.Remote == "" && filepath.Dir(path) == filepath.Clean(p.Root)
}

// Delete allows every delete but the root's and a read-only item's; the
// server side happens on Deleted, when Windows has really deleted.
func (p *Provider) Delete(ctx context.Context, req *cloudfiles.Request, info cloudfiles.DeleteInfo) error {
	if r, err := p.rel(req.Path); err != nil || r == "" {
		return errors.New("ondemand: the folder itself cannot be deleted here")
	}
	if p.isSelf(req.Path) {
		return nil
	}
	if p.storageLevel(req.Path) {
		return errStorageLevel
	}
	if id, err := DecodeIdentity(req.Identity); err == nil && id.RO {
		return errReadOnly
	}
	p.startInflight(req.Path)
	return nil
}

// Deleted queues the server delete (to the server's trash).
func (p *Provider) Deleted(req *cloudfiles.Request, info cloudfiles.DeleteInfo) {
	defer p.endInflight(req.Path)
	if p.isSelf(req.Path) {
		p.clearSelf(req.Path)
		return
	}
	if info.Undelete {
		return
	}
	remote, err := p.remoteOf(req.Path, req.Identity)
	if err != nil {
		p.report(Event{Code: "ondemand.op_failed", Path: req.Path, Params: map[string]any{"kind": "remove", "error": err.Error()}})
		return
	}
	p.enqueue(Op{Kind: "remove", From: remote, Local: req.Path})
}

// Rename allows renames and moves of what the account may change; one out
// of the root becomes a server delete once the item is really gone from it.
func (p *Provider) Rename(ctx context.Context, req *cloudfiles.Request, info cloudfiles.RenameInfo) error {
	if r, err := p.rel(req.Path); err != nil || r == "" {
		return errors.New("ondemand: the folder itself cannot be renamed here")
	}
	if p.isSelf(req.Path) {
		return nil
	}
	if p.storageLevel(req.Path) || (info.TargetInScope && p.storageLevel(info.Target)) {
		return errStorageLevel
	}
	if id, err := DecodeIdentity(req.Identity); err == nil && id.RO {
		return errReadOnly
	}
	if !info.TargetInScope {
		remote, err := p.remoteOf(req.Path, req.Identity)
		if err != nil {
			return err
		}
		p.enqueue(Op{Kind: "remove", From: remote, Local: req.Path, IfGone: true})
		return nil
	}
	p.startInflight(req.Path)
	return nil
}

// Renamed queues the server move: from the old path (the item's own
// identity, under the old local name) to the new one (rebuilt from where it
// is now). When the item's server name changes, its identity follows, so
// every later path built from the tree agrees with the queue.
func (p *Provider) Renamed(req *cloudfiles.Request, source string, dir bool) {
	defer p.endInflight(source)
	if p.isSelf(source) || p.isSelf(req.Path) {
		p.clearSelf(source, req.Path)
		return
	}
	if _, err := p.rel(req.Path); err != nil {
		return // moved out: Rename queued the delete
	}
	if _, err := p.rel(source); err != nil {
		return // moved in from outside: a new local item, Scan uploads it
	}
	from, err := p.remoteOf(source, req.Identity)
	if err != nil {
		p.report(Event{Code: "ondemand.op_failed", Path: req.Path, Params: map[string]any{"kind": "move", "error": err.Error()}})
		return
	}
	id, idErr := DecodeIdentity(req.Identity)
	var cur *Identity
	if idErr == nil {
		cur = &id
	}
	to, err := p.remoteOf(filepath.Dir(req.Path), nil)
	if err != nil {
		p.report(Event{Code: "ondemand.op_failed", Path: req.Path, Params: map[string]any{"kind": "move", "error": err.Error()}})
		return
	}
	// Moved without a new name, the item keeps its server name (one
	// Windows may not hold); renamed, the new local name is its server name.
	name := filepath.Base(req.Path)
	if cur != nil && name == filepath.Base(source) {
		name = cur.Name
	}
	to = joinRemote(to, name)
	p.enqueue(Op{Kind: "move", From: from, To: to, Local: req.Path})
	if cur != nil && cur.Name != baseRemote(to) {
		cur.Name = baseRemote(to)
		if b, err := cur.Encode(); err == nil {
			if err := p.P.UpdatePlaceholder(req.Path, cloudfiles.Placeholder{Name: filepath.Base(req.Path), Dir: cur.Dir, Identity: b}, cloudfiles.UpdateOptions{KeepMetadata: true}); err != nil {
				p.report(Event{Code: "ondemand.update_failed", Path: req.Path, Params: map[string]any{"error": err.Error()}})
			}
		}
	}
}

// Dehydrate allows Windows to free a file's space.
func (p *Provider) Dehydrate(ctx context.Context, req *cloudfiles.Request) error { return nil }

func (p *Provider) enqueue(op Op) {
	if err := p.Queue.Add(op); err != nil {
		p.report(Event{Code: "ondemand.op_failed", Path: op.Local, Params: map[string]any{"kind": op.Kind, "error": err.Error()}})
		return
	}
	p.report(Event{Code: "ondemand.op_queued", Path: op.Local, Params: map[string]any{"kind": op.Kind, "from": op.From, "to": op.To}})
}

// Tick is one pass of the pair: the waiting server operations, then what
// changed here (Scan), then what changed on the server: the folders in
// remoteDirs (server paths, as a change announcement names them; those not
// shown here are skipped), the folders a failed read marked, or every
// listed folder when full. It returns the first error that stops it; the
// next tick tries again.
func (p *Provider) Tick(ctx context.Context, remoteDirs []string, full bool) error {
	_, dropped, err := p.Queue.Drain(ctx, p.R, p.report)
	if err != nil {
		return err
	}
	if p.busy() {
		return nil
	}
	if err := p.Scan(ctx); err != nil {
		return err
	}
	if dropped > 0 {
		full = true // a refused change here is undone by the server's view
	}
	if full {
		return p.Refresh(ctx, nil)
	}
	dirs := p.takeChanged()
	for _, r := range remoteDirs {
		if d, ok := p.localOf(r); ok {
			dirs = append(dirs, d)
		}
	}
	if len(dirs) == 0 {
		return nil
	}
	return p.Refresh(ctx, dirs)
}

// Unsettled reports (and forgets) whether the last pass left a file alone
// because a program may still be writing it: the caller runs another pass
// after Settle, since no further event may come.
func (p *Provider) Unsettled() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.unsettled
	p.unsettled = false
	return u
}

func (p *Provider) markUnsettled() {
	p.mu.Lock()
	p.unsettled = true
	p.mu.Unlock()
}

// list is the server's listing of remote, the root's list of storages
// narrowed to Storages.
func (p *Provider) list(ctx context.Context, remote string) (*Listing, error) {
	l, err := p.R.List(ctx, remote)
	if err != nil || remote != "" || len(p.Storages) == 0 {
		return l, err
	}
	keep := map[string]bool{}
	for _, s := range p.Storages {
		keep[s] = true
	}
	out := &Listing{ReadOnly: true}
	for _, e := range l.Entries {
		if keep[e.Name] {
			out.Entries = append(out.Entries, e)
		}
	}
	return out, nil
}
