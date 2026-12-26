package ondemand

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/cloudfiles"
)

// memRemote is a server in memory, keyed "<storage>/<path>" ("" is the
// list of storages). The test helpers (put, get, has, del, setRO) take
// paths under prefix, the storage the rig shows.
type memRemote struct {
	prefix string
	mu     sync.Mutex
	nodes  map[string]*memNode
	ro     map[string]bool // read-only folders
	clock  int64
	trash  []string
	calls  map[string]int
	kept   []string // every ConflictKept
	// keptHook, when set, runs at every ConflictKept, outside the lock.
	keptHook func()
	failAll  error // every call fails with it when set
	// readHook, when set, runs at the start of every ReadRange, outside
	// the lock (a test holds reads open with it).
	readHook func()
}

type memNode struct {
	dir   bool
	data  []byte
	mtime int64
	id    string
}

const adapter = "mem://"

func newMemRemote() *memRemote {
	r := &memRemote{prefix: "mem/", nodes: map[string]*memNode{"": {dir: true}, "mem": {dir: true}}, ro: map[string]bool{"": true}, clock: 1_700_000_000_000, calls: map[string]int{}}
	return r
}

// relOfRemote is the key of a remote path: "a://b/c" -> "a/b/c".
func relOfRemote(remote string) string {
	i := strings.Index(remote, "://")
	if i < 0 {
		return ""
	}
	return strings.Trim(remote[:i]+"/"+remote[i+3:], "/")
}

func (r *memRemote) setRO(rel string) {
	r.mu.Lock()
	r.ro[r.prefix+rel] = true
	r.mu.Unlock()
}

func parentRel(rel string) string {
	if i := strings.LastIndex(rel, "/"); i >= 0 {
		return rel[:i]
	}
	return ""
}

func (r *memRemote) tick() int64 { r.clock += 1000; return r.clock }

// put writes a file (and its folders) on the server.
func (r *memRemote) put(rel, data string) { r.putKey(r.prefix+rel, data) }

// putKey writes a file under any storage ("docs/a.txt").
func (r *memRemote) putKey(rel, data string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mkdirs(parentRel(rel))
	r.nodes[rel] = &memNode{data: []byte(data), mtime: r.tick(), id: strconv.FormatInt(r.clock, 10)}
}

func (r *memRemote) mkdirs(rel string) {
	if rel == "" {
		return
	}
	r.mkdirs(parentRel(rel))
	if _, ok := r.nodes[rel]; !ok {
		r.nodes[rel] = &memNode{dir: true, mtime: r.tick()}
	}
}

func (r *memRemote) get(rel string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rel = r.prefix + rel
	n, ok := r.nodes[rel]
	if !ok || n.dir {
		return "", ok
	}
	return string(n.data), true
}

func (r *memRemote) has(rel string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	rel = r.prefix + rel
	_, ok := r.nodes[rel]
	return ok
}

func (r *memRemote) del(rel string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rel = r.prefix + rel
	for k := range r.nodes {
		if k == rel || strings.HasPrefix(k, rel+"/") {
			delete(r.nodes, k)
		}
	}
}

func (r *memRemote) entry(rel string, n *memNode) Entry {
	name := rel[strings.LastIndex(rel, "/")+1:]
	return Entry{Name: name, ID: n.id, Dir: n.dir, Size: int64(len(n.data)), MTime: n.mtime, E2E: strings.HasSuffix(name, ".e2e")}
}

func (r *memRemote) count(op string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[op]
}

func (r *memRemote) enter(op string) error {
	r.calls[op]++
	return r.failAll
}

func (r *memRemote) List(ctx context.Context, remote string) (*Listing, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.enter("list"); err != nil {
		return nil, err
	}
	rel := relOfRemote(remote)
	n, ok := r.nodes[rel]
	if !ok || !n.dir {
		return nil, fmt.Errorf("%s: %w", remote, ErrNotFound)
	}
	l := &Listing{ReadOnly: r.ro[rel]}
	var keys []string
	for k := range r.nodes {
		if k != "" && parentRel(k) == rel {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		l.Entries = append(l.Entries, r.entry(k, r.nodes[k]))
	}
	return l, nil
}

func (r *memRemote) Stat(ctx context.Context, remote string) (*Entry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.enter("stat"); err != nil {
		return nil, err
	}
	rel := relOfRemote(remote)
	n, ok := r.nodes[rel]
	if !ok {
		return nil, fmt.Errorf("%s: %w", remote, ErrNotFound)
	}
	e := r.entry(rel, n)
	return &e, nil
}

func (r *memRemote) ReadRange(ctx context.Context, remote string, off, length int64) ([]byte, error) {
	r.mu.Lock()
	hook := r.readHook
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.enter("read"); err != nil {
		return nil, err
	}
	n, ok := r.nodes[relOfRemote(remote)]
	if !ok || n.dir {
		return nil, fmt.Errorf("%s: %w", remote, ErrNotFound)
	}
	if off >= int64(len(n.data)) {
		return nil, nil
	}
	end := off + length
	if end > int64(len(n.data)) {
		end = int64(len(n.data))
	}
	return append([]byte(nil), n.data[off:end]...), nil
}

func (r *memRemote) Upload(ctx context.Context, localPath, remote, expect string) (*Entry, error) {
	data, err := os.ReadFile(localPath)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.enter("upload"); err != nil {
		return nil, err
	}
	rel := relOfRemote(remote)
	if p, ok := r.nodes[parentRel(rel)]; !ok || !p.dir {
		return nil, fmt.Errorf("parent of %s: %w", remote, ErrNotFound)
	}
	if r.ro[parentRel(rel)] {
		return nil, fmt.Errorf("%s: %w", remote, ErrRefused)
	}
	cur, exists := r.nodes[rel]
	switch {
	case expect == "none" && exists:
		return nil, ErrChanged
	case expect != "" && expect != "none":
		if !exists || fmt.Sprintf("%d:%d", len(cur.data), cur.mtime) != expect {
			return nil, ErrChanged
		}
	}
	n := &memNode{data: data, mtime: r.tick(), id: strconv.FormatInt(r.clock, 10)}
	r.nodes[rel] = n
	e := r.entry(rel, n)
	return &e, nil
}

func (r *memRemote) Mkdir(ctx context.Context, remote string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.enter("mkdir"); err != nil {
		return err
	}
	rel := relOfRemote(remote)
	if n, ok := r.nodes[rel]; ok {
		if n.dir {
			return nil
		}
		return fmt.Errorf("%s: %w", remote, ErrRefused)
	}
	if _, ok := r.nodes[parentRel(rel)]; !ok {
		return fmt.Errorf("parent of %s: %w", remote, ErrNotFound)
	}
	r.nodes[rel] = &memNode{dir: true, mtime: r.tick()}
	return nil
}

func (r *memRemote) ConflictKept(_ context.Context, remote, name string, theirsIsCopy bool) {
	if r.keptHook != nil {
		r.keptHook()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.kept = append(r.kept, fmt.Sprintf("%s|%s|%t", remote, name, theirsIsCopy))
}

func (r *memRemote) Move(ctx context.Context, from, to string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.enter("move"); err != nil {
		return err
	}
	f, t := relOfRemote(from), relOfRemote(to)
	if _, ok := r.nodes[f]; !ok {
		return fmt.Errorf("%s: %w", from, ErrNotFound)
	}
	if _, ok := r.nodes[t]; ok && !strings.EqualFold(f, t) {
		return fmt.Errorf("%s: name taken: %w", to, ErrRefused)
	}
	if _, ok := r.nodes[parentRel(t)]; !ok {
		return fmt.Errorf("parent of %s: %w", to, ErrNotFound)
	}
	moved := map[string]*memNode{}
	for k, n := range r.nodes {
		if k == f || strings.HasPrefix(k, f+"/") {
			moved[t+strings.TrimPrefix(k, f)] = n
			delete(r.nodes, k)
		}
	}
	for k, n := range moved {
		r.nodes[k] = n
	}
	return nil
}

func (r *memRemote) Remove(ctx context.Context, remote string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.enter("remove"); err != nil {
		return err
	}
	rel := relOfRemote(remote)
	if _, ok := r.nodes[rel]; !ok {
		return fmt.Errorf("%s: %w", remote, ErrNotFound)
	}
	for k := range r.nodes {
		if k == rel || strings.HasPrefix(k, rel+"/") {
			delete(r.nodes, k)
		}
	}
	r.trash = append(r.trash, strings.TrimPrefix(rel, r.prefix))
	return nil
}

// fakePlatform keeps the Cloud Files state of real files in a temp folder.
type fakePlatform struct {
	mu    sync.Mutex
	st    map[string]*cloudfiles.State
	prov  *Provider
	calls map[string]int
}

func newFakePlatform() *fakePlatform {
	return &fakePlatform{st: map[string]*cloudfiles.State{}, calls: map[string]int{}}
}

var errFakeExists = errors.New("fake: already exists")

func (f *fakePlatform) CreatePlaceholder(dir string, ph cloudfiles.Placeholder) error {
	path := filepath.Join(dir, ph.Name)
	f.mu.Lock()
	f.calls["create"]++
	f.mu.Unlock()
	if _, err := os.Lstat(path); err == nil {
		return errFakeExists
	}
	if ph.Dir {
		if err := os.Mkdir(path, 0o755); err != nil {
			return err
		}
	} else {
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			return err
		}
		if err := os.Truncate(path, ph.Size); err != nil {
			return err
		}
	}
	if !ph.Modified.IsZero() {
		_ = os.Chtimes(path, ph.Modified, ph.Modified)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.st[path] = &cloudfiles.State{Placeholder: true, InSync: true, Partial: !ph.Dir && ph.Size > 0 || ph.Dir && !ph.Populated, Identity: ph.Identity}
	return nil
}

func (f *fakePlatform) get(path string) (*cloudfiles.State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.st[path]
	if !ok {
		return nil, fmt.Errorf("fake: %s is not a placeholder", path)
	}
	return s, nil
}

func (f *fakePlatform) UpdatePlaceholder(path string, ph cloudfiles.Placeholder, opt cloudfiles.UpdateOptions) error {
	s, err := f.get(path)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["update"]++
	s.Identity = ph.Identity
	if !opt.KeepMetadata && !ph.Dir {
		if opt.Dehydrate {
			if err := os.Truncate(path, 0); err != nil {
				return err
			}
			s.OnDisk, s.Partial = 0, ph.Size > 0
		}
		if err := os.Truncate(path, ph.Size); err != nil {
			return err
		}
		if !ph.Modified.IsZero() {
			_ = os.Chtimes(path, ph.Modified, ph.Modified)
		}
	}
	if opt.MarkInSync {
		s.InSync = true
	}
	if opt.ClearInSync {
		s.InSync = false
	}
	if opt.Populated {
		s.Partial = false
	}
	return nil
}

func (f *fakePlatform) SetInSync(path string, inSync bool) error {
	s, err := f.get(path)
	if err != nil {
		return err
	}
	f.mu.Lock()
	s.InSync = inSync
	f.mu.Unlock()
	return nil
}

// Hydrate asks the provider for the bytes, as Windows does.
func (f *fakePlatform) Hydrate(path string) error {
	s, err := f.get(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.calls["hydrate"]++
	id := append([]byte(nil), s.Identity...)
	f.mu.Unlock()
	data, err := f.fetch(path, id, info.Size())
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return err
	}
	f.mu.Lock()
	s.OnDisk, s.Partial = int64(len(data)), false
	f.mu.Unlock()
	return nil
}

// fetch runs the provider's FetchData for the whole file.
func (f *fakePlatform) fetch(path string, id []byte, size int64) ([]byte, error) {
	buf := make([]byte, size)
	w, err := cloudfiles.NewDataWriter(0, size, size, cloudfiles.Alignment*2, func(off int64, b []byte) error {
		copy(buf[off:], b)
		return nil
	})
	if err != nil {
		return nil, err
	}
	req := &cloudfiles.Request{Path: path, Identity: id, FileSize: size}
	if err := f.prov.FetchData(context.Background(), req, 0, size, w); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf, nil
}

func (f *fakePlatform) Dehydrate(path string) error {
	s, err := f.get(path)
	if err != nil {
		return err
	}
	if !s.InSync {
		return errors.New("fake: not in sync")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if err := os.Truncate(path, 0); err != nil {
		return err
	}
	if err := os.Truncate(path, info.Size()); err != nil {
		return err
	}
	f.mu.Lock()
	s.OnDisk, s.Partial = 0, info.Size() > 0
	f.calls["dehydrate"]++
	f.mu.Unlock()
	return nil
}

func (f *fakePlatform) State(path string) (cloudfiles.State, error) {
	f.mu.Lock()
	s, ok := f.st[path]
	f.mu.Unlock()
	if ok {
		if _, err := os.Lstat(path); err != nil {
			return cloudfiles.State{}, err
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		c := *s
		c.Identity = append([]byte(nil), s.Identity...)
		return c, nil
	}
	if _, err := os.Lstat(path); err != nil {
		return cloudfiles.State{}, err
	}
	return cloudfiles.State{}, nil
}

func (f *fakePlatform) Convert(path string, identity []byte, markInSync, dehydrate bool) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["convert"]++
	s := &cloudfiles.State{Placeholder: true, InSync: markInSync, Identity: identity}
	if !info.IsDir() {
		s.OnDisk = info.Size()
	}
	f.st[path] = s
	return nil
}

func (f *fakePlatform) SetPin(path string, pin cloudfiles.Pin, recurse bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.st[path]
	if !ok {
		s = &cloudfiles.State{}
		f.st[path] = s
	}
	s.Pinned = pin == cloudfiles.PinPinned
	s.Unpinned = pin == cloudfiles.PinUnpinned
	return nil
}

// edit writes content to a hydrated placeholder as a program would: the
// platform clears its in-sync state.
func (f *fakePlatform) edit(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(path, old, old)
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.st[path]; ok {
		s.InSync, s.OnDisk, s.Partial = false, int64(len(content)), false
	}
}

// move moves the state of path (and below) to a new path.
func (f *fakePlatform) move(from, to string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	moved := map[string]*cloudfiles.State{}
	for k, s := range f.st {
		if k == from || strings.HasPrefix(k, from+string(filepath.Separator)) {
			moved[to+strings.TrimPrefix(k, from)] = s
			delete(f.st, k)
		}
	}
	for k, s := range moved {
		f.st[k] = s
	}
}

func (f *fakePlatform) forget(path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k := range f.st {
		if k == path || strings.HasPrefix(k, path+string(filepath.Separator)) {
			delete(f.st, k)
		}
	}
}

// rig is one on-demand pair over a memRemote and a fakePlatform.
type rig struct {
	t      *testing.T
	root   string
	r      *memRemote
	f      *fakePlatform
	p      *Provider
	events []Event
	mu     sync.Mutex
}

func newRig(t *testing.T) *rig {
	t.Helper()
	g := &rig{t: t, root: filepath.Join(t.TempDir(), "filex"), r: newMemRemote(), f: newFakePlatform()}
	if err := os.Mkdir(g.root, 0o755); err != nil {
		t.Fatal(err)
	}
	q, err := OpenQueue(filepath.Join(t.TempDir(), "queue.json"))
	if err != nil {
		t.Fatal(err)
	}
	g.p = &Provider{Root: g.root, Remote: adapter, R: g.r, P: g.f, Queue: q, GOOS: "windows", Block: 8192,
		Report: func(e Event) { g.mu.Lock(); g.events = append(g.events, e); g.mu.Unlock() }}
	g.f.prov = g.p
	g.p.fsRename = func(from, to string) error {
		if err := os.Rename(from, to); err != nil {
			return err
		}
		g.f.move(from, to)
		return nil
	}
	g.p.fsRemove = func(path string) error {
		err := os.RemoveAll(path)
		g.f.forget(path)
		return err
	}
	// The root is a placeholder folder whose listing Windows has not asked
	// for yet.
	g.f.st[g.root] = &cloudfiles.State{Placeholder: true, SyncRoot: true, InSync: true, Partial: true}
	return g
}

func (g *rig) path(rel string) string { return filepath.Join(g.root, filepath.FromSlash(rel)) }

// open lists a folder the way Explorer does: FETCH_PLACEHOLDERS, then the
// platform creates what came back and marks the folder listed.
func (g *rig) open(rel string) {
	g.t.Helper()
	dir := g.path(rel)
	list, err := g.p.FetchPlaceholders(context.Background(), &cloudfiles.Request{Path: dir})
	if err != nil {
		g.t.Fatalf("FetchPlaceholders(%s): %v", rel, err)
	}
	for _, ph := range list {
		if err := g.f.CreatePlaceholder(dir, ph); err != nil && !errors.Is(err, errFakeExists) {
			g.t.Fatalf("create %s: %v", ph.Name, err)
		}
	}
	g.f.mu.Lock()
	g.f.st[dir].Partial = false
	g.f.mu.Unlock()
}

func (g *rig) read(rel string) string {
	g.t.Helper()
	if err := g.f.Hydrate(g.path(rel)); err != nil {
		g.t.Fatalf("hydrate %s: %v", rel, err)
	}
	b, err := os.ReadFile(g.path(rel))
	if err != nil {
		g.t.Fatal(err)
	}
	return string(b)
}

func (g *rig) state(rel string) cloudfiles.State {
	g.t.Helper()
	s, err := g.f.State(g.path(rel))
	if err != nil {
		g.t.Fatalf("state %s: %v", rel, err)
	}
	return s
}

func (g *rig) identity(rel string) Identity {
	g.t.Helper()
	id, err := DecodeIdentity(g.state(rel).Identity)
	if err != nil {
		g.t.Fatalf("identity %s: %v", rel, err)
	}
	return id
}

// rename does what Windows does for a rename or move inside the root.
func (g *rig) rename(from, to string) {
	g.t.Helper()
	src, dst := g.path(from), g.path(to)
	req := &cloudfiles.Request{Path: src, Identity: g.state(from).Identity}
	if err := g.p.Rename(context.Background(), req, cloudfiles.RenameInfo{Target: dst, SourceInScope: true, TargetInScope: true}); err != nil {
		g.t.Fatalf("Rename refused: %v", err)
	}
	if err := os.Rename(src, dst); err != nil {
		g.t.Fatal(err)
	}
	g.f.move(src, dst)
	g.p.Renamed(&cloudfiles.Request{Path: dst, Identity: req.Identity}, src, false)
}

// remove does what Windows does for a permanent delete.
func (g *rig) remove(rel string) error {
	g.t.Helper()
	path := g.path(rel)
	req := &cloudfiles.Request{Path: path, Identity: g.state(rel).Identity}
	if err := g.p.Delete(context.Background(), req, cloudfiles.DeleteInfo{}); err != nil {
		return err
	}
	if err := os.RemoveAll(path); err != nil {
		g.t.Fatal(err)
	}
	g.f.forget(path)
	g.p.Deleted(req, cloudfiles.DeleteInfo{})
	return nil
}

func (g *rig) tick(full bool) {
	g.t.Helper()
	if err := g.p.Tick(context.Background(), nil, full); err != nil {
		g.t.Fatalf("Tick: %v", err)
	}
}

func (g *rig) exists(rel string) bool {
	_, err := os.Lstat(g.path(rel))
	return err == nil
}

// codes is the codes of the events so far that are one of want, in order.
func (g *rig) codes(want ...string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := []string{}
	for _, e := range g.events {
		for _, w := range want {
			if e.Code == w {
				out = append(out, e.Code)
			}
		}
	}
	return out
}

// fetch is one FETCH_DATA for the whole of rel, as Windows sends it when a
// program opens the file; the bytes are dropped.
func (g *rig) fetch(rel string, size int64) error {
	st := g.state(rel)
	w, err := cloudfiles.NewDataWriter(0, size, size, cloudfiles.Alignment, func(int64, []byte) error { return nil })
	if err != nil {
		return err
	}
	req := &cloudfiles.Request{Path: g.path(rel), Identity: st.Identity, FileSize: size}
	if err := g.p.FetchData(context.Background(), req, 0, size, w); err != nil {
		return err
	}
	return w.Close()
}

func (g *rig) has(code string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, e := range g.events {
		if e.Code == code {
			return true
		}
	}
	return false
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%s: got %v, want %v", what, got, want)
	}
}

var _ = bytes.Equal

// newStorageRig is a rig whose root shows the server's storages (mem and
// docs; storages narrows them).
func newStorageRig(t *testing.T, storages ...string) *rig {
	g := newRig(t)
	g.r.mu.Lock()
	g.r.nodes["docs"] = &memNode{dir: true}
	g.r.mu.Unlock()
	g.p.Remote = ""
	g.p.Storages = storages
	return g
}
