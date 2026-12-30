package filesync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/syspath"
)

// fakeServer is an in-memory filex. It is deliberately a real implementation
// rather than a stub returning canned answers: the engine's job is to make two
// trees agree, and only a server that actually stores what it is told can prove
// that happened.
type fakeServer struct {
	mu    sync.Mutex
	root  string // adapter://root prefix this fake answers for
	files map[string][]byte
	dirs  map[string]bool
	mod   map[string]int64
	clock int64
	fail  map[string]error // path → error to return once
	// listErr makes List fail for a folder, every time, until cleared — a
	// proxy that cannot reach the server for one subtree.
	listErr map[string]error
	// untold makes List name a file without being able to describe it.
	untold map[string]error
	// afterTransfer runs at the end of every successful Download/Upload —
	// the place a test pulls the plug mid-run.
	afterTransfer func()
	// beforeUpload runs inside Upload before the precondition is checked —
	// where a test lands a browser save "in the same second".
	beforeUpload func(rel string)
	// uploadErr, when set, refuses an upload of rel for as long as it returns
	// an error — a lock (423), a size limit, a full quota.
	uploadErr func(rel string) error
	// ignoreExpect plays a server older than the upload precondition.
	ignoreExpect bool
	// noUploadEcho plays a server whose upload answer carries no listing.
	noUploadEcho bool
	// kept is every ConflictKept, with what the document held by then.
	kept []string
	// Counters for assertions about traffic.
	uploads, refused, lists, downloads, mkdirs int
	// served, when it has an entry, is what Download sends INSTEAD of the file
	// it lists — a server answering with something other than the file, the
	// way v0.20–v0.42 answered a big file on a slow storage with a JSON
	// status report.
	served map[string][]byte
	// ids are the server's records of its items: a move takes them along.
	ids map[string]int64
	// moves is every move made, moveErr what it answers one with instead, and
	// moveCut makes the answer of one that was made get lost on the way.
	moves   []string
	moveErr func(from, to string) error
	// removeErr is what a deletion is answered with instead of being made.
	removeErr func(rel string) error
	moveCut   error
	// restamp plays a storage that dates what it moves anew.
	restamp bool
	// readOnly are the folders this account may only read.
	readOnly map[string]bool
	// takesTrees: a folder is deleted with what is in it, as the server does.
	takesTrees bool
}

// id is the server's record of rel, made the first time it is asked for.
func (f *fakeServer) id(rel string) int64 {
	if f.ids == nil {
		f.ids = map[string]int64{}
	}
	if f.ids[rel] == 0 {
		f.clock++
		f.ids[rel] = f.clock
	}
	return f.ids[rel]
}

func (f *fakeServer) Move(_ context.Context, from, to string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, err := f.rel(from)
	if err != nil {
		return err
	}
	b, err := f.rel(to)
	if err != nil {
		return err
	}
	if f.moveErr != nil {
		if err := f.moveErr(a, b); err != nil {
			return err
		}
	}
	_, isFile := f.files[a]
	if !isFile && !f.dirs[a] {
		return ErrRemoteNotFound
	}
	if _, taken := f.files[b]; taken || f.dirs[b] {
		return ErrNameTaken
	}
	if up := path.Dir(b); up != "." && !f.dirs[up] {
		return ErrRemoteNotFound
	}
	f.id(a)
	for _, m := range []map[string]int64{f.mod, f.ids} {
		for p, v := range m {
			if at(p, a) {
				delete(m, p)
				m[rebase(p, a, b)] = v
			}
		}
	}
	for p, v := range f.files {
		if at(p, a) {
			delete(f.files, p)
			f.files[rebase(p, a, b)] = v
			if f.restamp {
				f.clock += 1000
				f.mod[rebase(p, a, b)] = f.clock
			}
		}
	}
	for p := range f.dirs {
		if at(p, a) {
			delete(f.dirs, p)
			f.dirs[rebase(p, a, b)] = true
		}
	}
	f.moves = append(f.moves, a+" -> "+b)
	return f.moveCut
}

func newFake(root string) *fakeServer {
	return &fakeServer{
		root:  root,
		files: map[string][]byte{},
		dirs:  map[string]bool{"": true},
		mod:   map[string]int64{},
		clock: 1_700_000_000_000,
		fail:  map[string]error{},
	}
}

// rel strips the adapter://root prefix the engine sends.
func (f *fakeServer) rel(remote string) (string, error) {
	if remote == f.root {
		return "", nil
	}
	if !strings.HasPrefix(remote, f.root+"/") {
		return "", fmt.Errorf("path outside the pair root: %q", remote)
	}
	return strings.TrimPrefix(remote, f.root+"/"), nil
}

func (f *fakeServer) List(_ context.Context, remote string) (*Listing, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists++
	rel, err := f.rel(remote)
	if err != nil {
		return nil, err
	}
	if err := f.listErr[rel]; err != nil {
		return nil, err
	}
	if rel != "" && !f.dirs[rel] {
		// What the real adapter does with the server's 404.
		return nil, fmt.Errorf("%w: not a directory: %s", ErrRemoteNotFound, rel)
	}
	var out Listing
	seen := map[string]bool{}
	add := func(name string, isDir bool, size, mod int64) {
		if seen[name] {
			return
		}
		seen[name] = true
		out.Files = append(out.Files, ListedFile{Basename: name, IsDir: isDir, Size: size, LastModified: mod, ID: f.id(joinRel(rel, name))})
	}
	out.ReadOnly = f.readOnly[rel]
	for p := range f.dirs {
		if p != "" && path.Dir(p) == dirOf(rel) {
			add(path.Base(p), true, 0, 0)
		}
	}
	for p, b := range f.files {
		if path.Dir(p) == dirOf(rel) {
			add(path.Base(p), false, int64(len(b)), f.mod[p])
			if err := f.untold[p]; err != nil {
				out.Files[len(out.Files)-1] = ListedFile{Basename: path.Base(p), Err: err}
			}
		}
	}
	sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Basename < out.Files[j].Basename })
	return &out, nil
}

// dirOf normalises "" (the root) to the "." that path.Dir returns for a
// top-level entry.
func dirOf(rel string) string {
	if rel == "" {
		return "."
	}
	return rel
}

// Download ignores size on purpose: the engine must protect itself even from a
// RemoteFS that does not check (the real adapter does).
func (f *fakeServer) Download(_ context.Context, remote string, _ int64, w io.Writer) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rel, err := f.rel(remote)
	if err != nil {
		return 0, err
	}
	if err := f.fail[rel]; err != nil {
		delete(f.fail, rel)
		return 0, err
	}
	b, ok := f.files[rel]
	if !ok {
		return 0, fmt.Errorf("no such file: %s", rel)
	}
	f.downloads++
	if alt, ok := f.served[rel]; ok {
		b = alt
	}
	n, err := w.Write(b)
	if err == nil && f.afterTransfer != nil {
		f.afterTransfer()
	}
	return int64(n), err
}

// Upload behaves like the real server's conditional upload: `expect` is
// checked against what a listing would report right now, and the answer
// carries the written file as the listing shows it (unless the fake plays an
// older server with noUploadEcho).
func (f *fakeServer) Upload(_ context.Context, localPath, remote, expect string) (*ListedFile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rel, err := f.rel(remote)
	if err != nil {
		return nil, err
	}
	if err := f.fail[rel]; err != nil {
		delete(f.fail, rel)
		return nil, err
	}
	if f.uploadErr != nil {
		if err := f.uploadErr(rel); err != nil {
			return nil, err
		}
	}
	if f.beforeUpload != nil {
		f.beforeUpload(rel)
	}
	if expect != "" && !f.ignoreExpect {
		cur, exists := f.files[rel]
		switch {
		case expect == "none" && exists,
			expect != "none" && (!exists || fmt.Sprintf("%d:%d", len(cur), f.mod[rel]) != expect):
			f.refused++
			return nil, fmt.Errorf("%w: HTTP 412", ErrRemoteChanged)
		}
	}
	b, err := os.ReadFile(localPath)
	if err != nil {
		return nil, err
	}
	if f.dirs[rel] {
		return nil, fmt.Errorf("refusing to write a file onto the folder %s", rel)
	}
	f.files[rel] = b
	f.clock += 1000
	f.mod[rel] = f.clock
	f.uploads++
	if f.afterTransfer != nil {
		f.afterTransfer()
	}
	if f.noUploadEcho {
		return nil, nil
	}
	return &ListedFile{Basename: path.Base(rel), Size: int64(len(b)), LastModified: f.mod[rel]}, nil
}

func (f *fakeServer) Mkdir(_ context.Context, remote string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mkdirs++
	rel, err := f.rel(remote)
	if err != nil {
		return err
	}
	if rel == "" || rel == "." {
		return nil
	}
	if _, isFile := f.files[rel]; isFile {
		return fmt.Errorf("refusing to write a folder onto the file %s", rel)
	}
	f.dirs[rel] = true
	return nil
}

func (f *fakeServer) ConflictKept(_ context.Context, remote, name string, theirsIsCopy bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rel, err := f.rel(remote)
	f.kept = append(f.kept, fmt.Sprintf("%s|%s|%t|%s|%v", rel, name, theirsIsCopy, f.files[rel], err))
}

func (f *fakeServer) Remove(_ context.Context, remote string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	rel, err := f.rel(remote)
	if err != nil {
		return err
	}
	if err := f.fail[rel]; err != nil {
		delete(f.fail, rel)
		return err
	}
	if f.removeErr != nil {
		if err := f.removeErr(rel); err != nil {
			return err
		}
	}
	if _, ok := f.files[rel]; ok {
		delete(f.files, rel)
		delete(f.mod, rel)
		delete(f.ids, rel)
		return nil
	}
	if f.dirs[rel] {
		// The server's delete takes a folder whole; the one thing this engine
		// leaves in it for that is the folder's key file.
		delete(f.files, rel+"/"+syspath.E2EKeyFile)
		for p := range f.files {
			if strings.HasPrefix(p, rel+"/") && f.takesTrees {
				delete(f.files, p)
			} else if strings.HasPrefix(p, rel+"/") {
				return fmt.Errorf("directory not empty: %s", rel)
			}
		}
		delete(f.dirs, rel)
		delete(f.ids, rel)
		return nil
	}
	return fmt.Errorf("no such path: %s", rel)
}

// ─────────────────────────── harness ───────────────────────────

type rig struct {
	t      *testing.T
	dir    string
	srv    *fakeServer
	engine *Engine
	clock  time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	base := t.TempDir()
	localDir := filepath.Join(base, "folder")
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srv := newFake("docs://work")
	r := &rig{t: t, dir: localDir, srv: srv, clock: time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC)}
	r.engine = &Engine{
		Pair:  Pair{ID: "p1", Local: localDir, Remote: "docs://work"},
		API:   srv,
		Store: &Store{Dir: filepath.Join(base, "state")},
		Now:   func() time.Time { return r.clock },
	}
	return r
}

func (r *rig) run() Result {
	r.t.Helper()
	res, err := r.engine.Run(context.Background())
	if err != nil {
		r.t.Fatalf("run: %v", err)
	}
	if len(res.Errors) > 0 {
		r.t.Logf("run reported errors: %v", res.Errors)
	}
	return res
}

func (r *rig) writeLocal(rel, body string) {
	r.t.Helper()
	p := filepath.Join(r.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		r.t.Fatal(err)
	}
	// Local mtimes come from the filesystem, whose resolution is coarse enough
	// that two writes in the same test tick can look identical. Step them.
	r.clock = r.clock.Add(time.Minute)
	_ = os.Chtimes(p, r.clock, r.clock)
}

func (r *rig) readLocal(rel string) string {
	r.t.Helper()
	b, err := os.ReadFile(filepath.Join(r.dir, filepath.FromSlash(rel)))
	if err != nil {
		r.t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

func (r *rig) localExists(rel string) bool {
	_, err := os.Lstat(filepath.Join(r.dir, filepath.FromSlash(rel)))
	return err == nil
}

func (r *rig) writeRemote(rel, body string) {
	r.srv.files[rel] = []byte(body)
	r.srv.clock += 1000
	r.srv.mod[rel] = r.srv.clock
	// A real server has every ancestor, not just the immediate parent.
	for d := path.Dir(rel); d != "." && d != "/"; d = path.Dir(d) {
		r.srv.dirs[d] = true
	}
}

// ─────────────────────────── tests ───────────────────────────

func TestEngineMirrorsBothDirections(t *testing.T) {
	r := newRig(t)
	r.writeLocal("notes.txt", "from the laptop")
	r.writeRemote("shared/plan.md", "from the server")

	r.run()

	if got := string(r.srv.files["notes.txt"]); got != "from the laptop" {
		t.Errorf("local file did not reach the server: %q", got)
	}
	if got := r.readLocal("shared/plan.md"); got != "from the server" {
		t.Errorf("remote file did not reach the disk: %q", got)
	}
}

func TestEngineIsIdempotent(t *testing.T) {
	r := newRig(t)
	r.writeLocal("a.txt", "x")
	r.writeRemote("b.txt", "y")
	r.run()

	second := r.run()

	if second.Planned != 0 {
		t.Fatalf("a settled pair must plan no work, got %d actions", second.Planned)
	}
}

func TestEngineDeletesLocallyWhenTheServerLostAFile(t *testing.T) {
	r := newRig(t)
	r.writeLocal("gone.txt", "content")
	r.run() // now in the baseline

	delete(r.srv.files, "gone.txt")
	res := r.run()

	if r.localExists("gone.txt") {
		t.Error("file should have been removed from the sync folder")
	}
	if res.DeletedLocal != 1 {
		t.Errorf("DeletedLocal = %d, want 1", res.DeletedLocal)
	}
}

// ⚠⚠ Task #259: a file deleted on the server is DELETED here - not moved into
// a local trash in the profile (copied and removed across drives), which is
// what Bitdefender's ransomware heuristic stopped filex.exe for. The server's
// trash holds it; nothing of it may be left on this computer.
func TestALocalDeleteIsADeleteNotACopy(t *testing.T) {
	r := newRig(t)
	r.writeLocal("payslip.pdf", "important")
	r.writeLocal("Reports/q1.txt", "q1")
	r.run()
	delete(r.srv.files, "payslip.pdf")
	delete(r.srv.files, "Reports/q1.txt")
	delete(r.srv.dirs, "Reports")
	res := r.run()

	if r.localExists("payslip.pdf") || r.localExists("Reports") {
		t.Fatal("what the server deleted is still in the sync folder")
	}
	if res.DeletedLocal < 2 {
		t.Errorf("DeletedLocal = %d, want the file and the folder's content", res.DeletedLocal)
	}
	if _, err := os.Stat(filepath.Join(r.engine.Store.Dir, "trash")); !os.IsNotExist(err) {
		t.Errorf("a local trash was written (%v): no copy of a deleted file may be kept here", err)
	}
}

// What an OLDER filex put in the local trash keeps the promise it was put
// there under - 30 days - and is then swept, by every pass, as before.
func TestTheOldLocalTrashIsSweptAfterItsThirtyDays(t *testing.T) {
	r := newRig(t)
	stamp := r.clock.UTC().Format("20060102-150405")
	old := filepath.Join(r.engine.Store.Dir, "trash", "p1", stamp)
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "kept.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err := r.engine.Store.SweepLegacyTrash("p1", LegacyTrashDays, r.clock.AddDate(0, 0, LegacyTrashDays-1))
	if err != nil || n != 0 {
		t.Fatalf("swept too early: n=%d err=%v", n, err)
	}
	n, err = r.engine.Store.SweepLegacyTrash("p1", LegacyTrashDays, r.clock.AddDate(0, 0, LegacyTrashDays+1))
	if err != nil || n != 1 {
		t.Fatalf("the expired run was not swept: n=%d err=%v", n, err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("still there: %v", err)
	}
}

// A folder deleted on the server goes with filex's and the system's
// leftovers in it - a partial download, Thumbs.db, desktop.ini - and a
// symbolic link (never what it points to).
func TestRemoveLocal_AFolderGoesWithItsLeftovers(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "Reports")
	if err := os.MkdirAll(f, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Thumbs.db", "desktop.ini", ".DS_Store", ".filex-part-123"} {
		if err := os.WriteFile(filepath.Join(f, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(dir, "elsewhere.txt")
	if err := os.WriteFile(target, []byte("not mine to delete"), 0o644); err != nil {
		t.Fatal(err)
	}
	linked := os.Symlink(target, filepath.Join(f, "link")) == nil
	if err := RemoveLocal(f); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f); !os.IsNotExist(err) {
		t.Fatalf("the folder is still there: %v", err)
	}
	if linked {
		if b, err := os.ReadFile(target); err != nil || string(b) != "not mine to delete" {
			t.Fatalf("a link's target was deleted with the folder: %q %v", b, err)
		}
	}
}

// ⚠⚠ Nothing that was never on the server is deleted: a folder that holds
// something sync does not carry (here a folder sync ignores by name) stays,
// and the action says so instead of deleting what nobody else has a copy of.
func TestRemoveLocal_AFolderHoldingWhatSyncDoesNotCarryStays(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "Reports")
	inner := filepath.Join(f, ".versions")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inner, "only-here.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := RemoveLocal(f)
	if !errors.Is(err, ErrLocalChanged) {
		t.Fatalf("err = %v, want ErrLocalChanged", err)
	}
	if b, err := os.ReadFile(filepath.Join(inner, "only-here.txt")); err != nil || string(b) != "mine" {
		t.Fatalf("a file that was never synced was deleted: %q %v", b, err)
	}
}

// A file marked read-only is deleted all the same: a move used to carry it,
// and Windows refuses to delete one without the mark cleared first.
func TestRemoveLocal_AReadOnlyFileIsDeleted(t *testing.T) {
	f := filepath.Join(t.TempDir(), "locked.txt")
	if err := os.WriteFile(f, []byte("x"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := RemoveLocal(f); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f); !os.IsNotExist(err) {
		t.Fatalf("still there: %v", err)
	}
	// Gone already is not an error.
	if err := RemoveLocal(f); err != nil {
		t.Fatalf("an absent path: %v", err)
	}
}

func TestEngineDeletesRemotelyWhenTheFolderLostAFile(t *testing.T) {
	r := newRig(t)
	r.writeLocal("bye.txt", "content")
	r.run()

	if err := os.Remove(filepath.Join(r.dir, "bye.txt")); err != nil {
		t.Fatal(err)
	}
	r.run()

	if _, ok := r.srv.files["bye.txt"]; ok {
		t.Error("file should have been removed from the server")
	}
}

// The whole reason a first run merges instead of syncing.
func TestFirstRunAdoptsExistingFoldersWithoutDeleting(t *testing.T) {
	r := newRig(t)
	r.writeLocal("mine.txt", "a")
	r.writeRemote("theirs.txt", "b")

	res := r.run()

	if !res.FirstRun {
		t.Fatal("expected the run to know it was the first")
	}
	if res.DeletedLocal != 0 || res.DeletedRemot != 0 {
		t.Fatalf("a first run deleted something: %+v", res)
	}
	if !r.localExists("theirs.txt") {
		t.Error("remote file should have been adopted")
	}
	if _, ok := r.srv.files["mine.txt"]; !ok {
		t.Error("local file should have been adopted")
	}
}

func TestConflictKeepsBothVersions(t *testing.T) {
	r := newRig(t)
	r.writeLocal("report.txt", "v1")
	r.run()

	r.writeLocal("report.txt", "my edit")
	r.writeRemote("report.txt", "their edit")
	res := r.run()

	if res.Conflicts != 1 {
		t.Fatalf("want 1 conflict, got %d", res.Conflicts)
	}
	if got := r.readLocal("report.txt"); got != "my edit" {
		t.Errorf("the user's own file must keep its name and content, got %q", got)
	}
	side := "report (server copy 2026-08-07 12-02).txt"
	found := false
	entries, _ := os.ReadDir(r.dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "report (server copy") {
			found = true
			if b, _ := os.ReadFile(filepath.Join(r.dir, e.Name())); string(b) != "their edit" {
				t.Errorf("conflict copy holds %q", b)
			}
		}
	}
	if !found {
		t.Errorf("no conflict copy beside the original (expected something like %q); dir=%v", side, names(entries))
	}
	if got := string(r.srv.files["report.txt"]); got != "my edit" {
		t.Errorf("the local edit should also have reached the server, got %q", got)
	}
	// The person who saved there is told, once, while the document is still
	// theirs.
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "report (server copy") {
			side = e.Name()
		}
	}
	if want := "report.txt|" + side + "|true|their edit|<nil>"; len(r.srv.kept) != 1 || r.srv.kept[0] != want {
		t.Errorf("told %q, want %q", r.srv.kept, want)
	}
	r.run()
	if len(r.srv.kept) != 1 {
		t.Errorf("told again: %q", r.srv.kept)
	}
}

// The same bytes on both sides are no conflict, and a copy the server has not
// got is nothing to tell about.
func TestConflictTellsNobodyWithoutACopyOnTheServer(t *testing.T) {
	r := newRig(t)
	r.writeLocal("same.txt", "v1")
	r.writeLocal("report.txt", "v1")
	r.run()
	r.writeLocal("same.txt", "the new one")
	r.writeRemote("same.txt", "the new one")
	r.writeLocal("report.txt", "my edit")
	r.writeRemote("report.txt", "their edit")
	r.srv.uploadErr = func(rel string) error {
		if strings.Contains(rel, "(server copy") {
			return errors.New("no room")
		}
		return nil
	}
	if res := r.run(); res.Conflicts != 1 || len(r.srv.kept) != 0 {
		t.Errorf("%d conflicts, told %q", res.Conflicts, r.srv.kept)
	}
}

func names(entries []os.DirEntry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// One failing transfer must not stop the rest, and must not be recorded as
// settled — otherwise a single broken file wedges the folder forever.
func TestAFailedTransferIsRetriedNextRun(t *testing.T) {
	r := newRig(t)
	r.writeRemote("good.txt", "fine")
	r.writeRemote("bad.txt", "also fine, eventually")
	r.srv.fail["bad.txt"] = fmt.Errorf("storage hiccup")

	first := r.run()

	if !r.localExists("good.txt") {
		t.Error("the healthy file should have downloaded")
	}
	if r.localExists("bad.txt") {
		t.Error("the failed file must not exist locally")
	}
	if len(first.Errors) != 1 {
		t.Fatalf("the failure must be reported, got %v", first.Errors)
	}

	second := r.run()

	if !r.localExists("bad.txt") {
		t.Error("the failed file should be retried on the next run")
	}
	if got := r.readLocal("bad.txt"); got != "also fine, eventually" {
		t.Errorf("retried content = %q", got)
	}
	_ = second
}

// An interrupted download must never be mistaken for a complete file.
func TestAnInterruptedDownloadLeavesNothingBehind(t *testing.T) {
	r := newRig(t)
	r.writeRemote("big.bin", "payload")
	r.srv.fail["big.bin"] = fmt.Errorf("connection reset")

	r.run()

	entries, _ := os.ReadDir(r.dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".filex-part-") {
			t.Fatalf("a partial file was left in the sync folder: %s", e.Name())
		}
		if e.Name() == "big.bin" {
			t.Fatal("a failed download must not produce the destination file")
		}
	}
}

func TestNestedTreesSyncBothWays(t *testing.T) {
	r := newRig(t)
	r.writeLocal("a/b/c/deep.txt", "down here")
	r.writeRemote("x/y/other.txt", "over there")

	r.run()

	if got := string(r.srv.files["a/b/c/deep.txt"]); got != "down here" {
		t.Errorf("nested local file did not reach the server: %q", got)
	}
	if got := r.readLocal("x/y/other.txt"); got != "over there" {
		t.Errorf("nested remote file did not reach the disk: %q", got)
	}
	if second := r.run(); second.Planned != 0 {
		t.Errorf("nested trees should settle in one pass, second run planned %d", second.Planned)
	}
}

// ⚠ Names come from the server. A listing carrying `..` must not be able to
// write outside the sync folder.
func TestRemotePathsCannotEscapeTheSyncFolder(t *testing.T) {
	root := t.TempDir()
	for _, bad := range []string{"../evil.txt", "a/../../evil.txt", "/etc/passwd", "a//b"} {
		if _, err := localPathOf(root, bad); err == nil {
			t.Errorf("localPathOf accepted %q", bad)
		}
	}
	if _, err := localPathOf(root, "fine/name.txt"); err != nil {
		t.Errorf("localPathOf rejected a legitimate path: %v", err)
	}
}

func TestOverlappingPairsAreRefused(t *testing.T) {
	dir := t.TempDir()
	s := &Store{Dir: filepath.Join(dir, "state")}
	parent := filepath.Join(dir, "docs")
	child := filepath.Join(dir, "docs", "2026")

	if _, err := s.AddPair(Pair{Local: parent, Remote: "docs://a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddPair(Pair{Local: child, Remote: "docs://b"}); err == nil {
		t.Error("a pair inside an existing pair must be refused")
	}
	if _, err := s.AddPair(Pair{Local: filepath.Join(dir, "other"), Remote: "docs://a"}); err == nil {
		t.Error("two folders syncing to the same remote must be refused")
	}
}

// A remote path is the server's answer, not the user's typing, and callers
// build local directory names out of it — so a `..` in it is a way to name a
// folder outside the mirror root, which a first run would then merge INTO the
// server. Refused at the door.
func TestARemoteThatClimbsOutIsRefused(t *testing.T) {
	dir := t.TempDir()
	s := &Store{Dir: filepath.Join(dir, "state")}

	for _, remote := range []string{"docs://../secrets", "docs://a/../../secrets", "docs://.."} {
		if _, err := s.AddPair(Pair{Local: filepath.Join(dir, "x"), Remote: remote}); err == nil {
			t.Errorf("%q must be refused", remote)
		}
	}
	// A folder that merely CONTAINS dots in its name is legitimate.
	if _, err := s.AddPair(Pair{Local: filepath.Join(dir, "ok"), Remote: "docs://a..b/c"}); err != nil {
		t.Errorf("a dotted folder name is not a traversal: %v", err)
	}
}

func TestRemovingAPairLeavesTheFilesAlone(t *testing.T) {
	dir := t.TempDir()
	s := &Store{Dir: filepath.Join(dir, "state")}
	local := filepath.Join(dir, "docs")
	if err := os.MkdirAll(local, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(local, "keep.txt")
	if err := os.WriteFile(keep, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := s.AddPair(Pair{Local: local, Remote: "docs://a"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveBaseline(p.ID, Baseline{}); err != nil {
		t.Fatal(err)
	}
	if err := s.RemovePair(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("unpairing must not touch the user's files: %v", err)
	}
}

// The baseline file only exists after a first run has COMPLETED. Unpairing
// before that (a long first sync the user cancels by removing the pair) used
// to fail with the raw ENOENT, which the desktop surfaced as an error dialog —
// and then skipped its own watcher cleanup because the remove "failed".
func TestRemovingAPairBeforeItsFirstRunSucceeds(t *testing.T) {
	dir := t.TempDir()
	s := &Store{Dir: filepath.Join(dir, "state")}
	p, err := s.AddPair(Pair{Local: filepath.Join(dir, "docs"), Remote: "docs://a"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RemovePair(p.ID); err != nil {
		t.Fatalf("removing a never-run pair must not fail: %v", err)
	}
	pairs, err := s.LoadPairs()
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != 0 {
		t.Errorf("pair still present after remove: %v", pairs)
	}
}

// Progress must speak even when Log is silent: the desktop runs the engine
// with --quiet and shows only the last stdout line, and the inventory phase
// of a big first sync otherwise prints nothing for minutes.
func TestProgressReportsInventoryAndTransfer(t *testing.T) {
	r := newRig(t)
	r.srv.files["a.txt"] = []byte("one")
	r.srv.files["sub/b.txt"] = []byte("two")
	r.srv.dirs["sub"] = true

	var lines []string
	r.engine.Progress = func(s string) { lines = append(lines, s) }
	r.run()

	joined := strings.Join(lines, "\n")
	for _, want := range []string{"inventory:", "plan:", "transfer:", "settling:"} {
		if !strings.Contains(joined, want) {
			t.Errorf("progress lines missing %q:\n%s", want, joined)
		}
	}
}

// fileRig wires a single-FILE pair against the same fake server.
func fileRig(t *testing.T) (*rig, *Engine) {
	t.Helper()
	r := newRig(t)
	eng := &Engine{
		Pair: Pair{
			ID:     "f1",
			Local:  filepath.Join(filepath.Dir(r.dir), "mirror", "a.txt"),
			Remote: "docs://work/a.txt",
			File:   true,
		},
		API:   r.srv,
		Store: r.engine.Store,
		Now:   func() time.Time { return r.clock },
	}
	return r, eng
}

func TestFilePairFirstRunDownloads(t *testing.T) {
	r, eng := fileRig(t)
	r.srv.files["a.txt"] = []byte("from the server")
	r.srv.mod["a.txt"] = r.srv.clock

	res, err := eng.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Downloaded != 1 {
		t.Fatalf("want 1 download, got %+v", res)
	}
	b, err := os.ReadFile(eng.Pair.Local)
	if err != nil || string(b) != "from the server" {
		t.Fatalf("local copy wrong: %q %v", b, err)
	}
}

func TestFilePairUploadsALocalEdit(t *testing.T) {
	r, eng := fileRig(t)
	r.srv.files["a.txt"] = []byte("v1")
	r.srv.mod["a.txt"] = r.srv.clock
	if _, err := eng.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	r.clock = r.clock.Add(time.Hour)
	if err := os.WriteFile(eng.Pair.Local, []byte("v2 edited here"), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(eng.Pair.Local, future, future); err != nil {
		t.Fatal(err)
	}

	res, err := eng.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Uploaded != 1 {
		t.Fatalf("want 1 upload, got %+v", res)
	}
	if string(r.srv.files["a.txt"]) != "v2 edited here" {
		t.Fatalf("server copy wrong: %q", r.srv.files["a.txt"])
	}
}

func TestFilePairRemoteDeleteDeletesTheLocalCopy(t *testing.T) {
	r, eng := fileRig(t)
	r.srv.files["a.txt"] = []byte("short-lived")
	r.srv.mod["a.txt"] = r.srv.clock
	if _, err := eng.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	delete(r.srv.files, "a.txt")
	delete(r.srv.mod, "a.txt")
	res, err := eng.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.DeletedLocal != 1 {
		t.Fatalf("want the local copy deleted, got %+v", res)
	}
	if _, err := os.Stat(eng.Pair.Local); !os.IsNotExist(err) {
		t.Fatalf("local copy should be gone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(eng.Store.Dir, "trash")); !os.IsNotExist(err) {
		t.Fatalf("a local trash was written: %v", err)
	}
}

// The exact disaster the adopt rule prevents: a first run interrupted after
// most of the tree came down. On resume there is no baseline, both sides hold
// the same files — and every one of them used to become a "changed in both
// places" conflict pair. Thousands of "(remote copy)" duplicates from one
// restart, measured almost-live on a 7,800-file tree.
func TestInterruptedFirstRunResumesWithoutConflicts(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 12; i++ {
		rel := fmt.Sprintf("docs/f%02d.txt", i)
		r.srv.files[rel] = []byte(strings.Repeat("x", i+1))
		r.srv.mod[rel] = r.srv.clock + int64(i)*1000
	}
	r.srv.dirs["docs"] = true

	res := r.run()
	if res.Downloaded != 12 {
		t.Fatalf("seed run: want 12 downloads, got %+v", res)
	}

	// Simulate the interruption: the work is on disk, the baseline is not.
	if err := os.Remove(filepath.Join(r.engine.Store.Dir, "baseline", "p1.json")); err != nil {
		t.Fatal(err)
	}

	res = r.run()
	if res.Planned != 0 {
		t.Fatalf("resume must adopt settled files, planned %d: %+v", res.Planned, res)
	}
	copies, _ := filepath.Glob(filepath.Join(r.dir, "docs", "* copy*"))
	if len(copies) != 0 {
		t.Fatalf("resume made conflict copies: %v", copies)
	}
}

// The slack in adoption is two seconds — FAT's mtime step, and a cover for
// tools that stamp times through float seconds and land a millisecond off
// (measured: 1,667 conflict pairs from exactly that). Outside it, the
// planner stays as suspicious as ever — and the engine compares the bytes.
func TestAdoptionToleratesCoarseMtimes(t *testing.T) {
	r := newRig(t)
	r.srv.files["a.txt"] = []byte("same bytes")
	r.srv.mod["a.txt"] = r.srv.clock
	res := r.run()
	if res.Downloaded != 1 {
		t.Fatalf("seed: %+v", res)
	}
	if err := os.Remove(filepath.Join(r.engine.Store.Dir, "baseline", "p1.json")); err != nil {
		t.Fatal(err)
	}

	lp := filepath.Join(r.dir, "a.txt")
	off := time.UnixMilli(r.srv.mod["a.txt"] - 1500)
	if err := os.Chtimes(lp, off, off); err != nil {
		t.Fatal(err)
	}
	res = r.run()
	if res.Planned != 0 {
		t.Fatalf("1.5s off must adopt, planned %d: %+v", res.Planned, res)
	}

	if err := os.Remove(filepath.Join(r.engine.Store.Dir, "baseline", "p1.json")); err != nil {
		t.Fatal(err)
	}
	far := time.UnixMilli(r.srv.mod["a.txt"] - 5000)
	if err := os.Chtimes(lp, far, far); err != nil {
		t.Fatal(err)
	}
	res = r.run()
	// Outside the slack the planner still refuses to adopt on metadata alone;
	// the engine then compares the bytes, finds them equal, and settles the
	// pair without a copy.
	if res.Planned != 1 || res.Conflicts != 0 || res.Identical != 1 || res.Uploaded != 0 {
		t.Fatalf("5s off must be planned as a conflict and resolved as identical, got %+v", res)
	}
}

// The transfer pool must produce exactly the serial results — run under
// -race, with the fake server shared by every worker.
func TestParallelTransfersDownloadEverything(t *testing.T) {
	r := newRig(t)
	want := 0
	for d := 0; d < 4; d++ {
		dir := fmt.Sprintf("d%d", d)
		r.srv.dirs[dir] = true
		for i := 0; i < 10; i++ {
			rel := fmt.Sprintf("%s/f%02d.bin", dir, i)
			r.srv.files[rel] = []byte(strings.Repeat("y", 100+i))
			r.srv.mod[rel] = r.srv.clock + int64(want)*500
			want++
		}
	}
	r.engine.Transfers = 6

	res := r.run()
	if res.Downloaded != want || len(res.Errors) != 0 {
		t.Fatalf("want %d downloads and no errors, got %+v", want, res)
	}
	local, _, err := WalkLocal(r.dir)
	if err != nil {
		t.Fatal(err)
	}
	files := 0
	for _, n := range local {
		if !n.IsDir {
			files++
		}
	}
	if files != want {
		t.Fatalf("want %d files on disk, got %d", want, files)
	}
}

// Moving a mirror keeps its baseline, so the next run is an ordinary
// incremental pass — not a first-run merge.
func TestMovePairLocalKeepsBaseline(t *testing.T) {
	r := newRig(t)
	// The rig drives the engine directly; MovePairLocal reads pairs.json, so
	// the pair has to exist on disk the way a real one would.
	if _, err := r.engine.Store.AddPair(Pair{ID: "p1", Local: r.dir, Remote: "docs://work"}); err != nil {
		t.Fatal(err)
	}
	r.srv.files["a.txt"] = []byte("hello")
	r.srv.mod["a.txt"] = r.srv.clock
	r.writeLocal("b.txt", "local born")
	r.run()

	newLocal := filepath.Join(filepath.Dir(r.dir), "moved-folder")
	if err := os.Rename(r.dir, newLocal); err != nil {
		t.Fatal(err)
	}
	moved, err := r.engine.Store.MovePairLocal("p1", newLocal)
	if err != nil {
		t.Fatal(err)
	}
	if moved.Local != newLocal {
		t.Fatalf("pair not repointed: %+v", moved)
	}

	r.engine.Pair.Local = newLocal
	res := r.run()
	if res.Planned != 0 {
		t.Fatalf("moved mirror must settle with zero work, planned %d: %+v", res.Planned, res)
	}
}

// A subtree that could not be LISTED is not a subtree that is gone. The
// walk runs eight listings wide through proxies that the client now knows
// can die under it; if one failed listing came back as "absent", the planner
// would bin the local copy of that whole subtree ("folder removed on the
// server") — and if it happened in the settle pass, the baseline would lose
// the subtree instead and every uploaded file in it would become a conflict
// pair next round. The run must fail, loudly, and touch nothing.
func TestATransientListingFailureDoesNotBinTheLocalCopy(t *testing.T) {
	r := newRig(t)
	r.writeRemote("docs/a.txt", "kept")
	r.writeRemote("docs/deeper/b.txt", "kept too")
	r.run()
	if !r.localExists("docs/a.txt") || !r.localExists("docs/deeper/b.txt") {
		t.Fatal("seed run did not download the tree")
	}

	r.srv.listErr = map[string]error{"docs": errors.New("HTTP 502: bad gateway")}
	if _, err := r.engine.Run(context.Background()); err == nil {
		t.Fatal("a listing failure must fail the run, not read as an empty folder")
	}
	if !r.localExists("docs/a.txt") || !r.localExists("docs/deeper/b.txt") {
		t.Fatal("a listing failure binned the local copies")
	}
	if _, ok := r.srv.files["docs/a.txt"]; !ok {
		t.Fatal("a listing failure deleted on the server")
	}

	// The baseline survived untouched: once the proxy is back there is
	// nothing to do — no re-download, no conflict copies.
	r.srv.listErr = nil
	if res := r.run(); res.Planned != 0 {
		t.Fatalf("after the outage the pair must be in step, planned %d: %+v", res.Planned, res)
	}

	// A folder that truly vanished between its parent's listing and its own
	// is the one case the walk may skip.
	r.srv.listErr = map[string]error{"docs/deeper": fmt.Errorf("%w: HTTP 404", ErrRemoteNotFound)}
	if _, err := r.engine.Run(context.Background()); err != nil {
		t.Fatalf("a 404 mid-walk must not fail the run: %v", err)
	}
}

// `sync move` exists so a baseline survives a move; pointing a pair at a
// path that is NOT there would turn that surviving baseline into a mass
// delete on the next run (empty mirror = every file deleted here).
func TestMovePairLocalRefusesAMissingOrWrongKindPath(t *testing.T) {
	r := newRig(t)
	if _, err := r.engine.Store.AddPair(Pair{ID: "p1", Local: r.dir, Remote: "docs://work"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.engine.Store.MovePairLocal("p1", filepath.Join(filepath.Dir(r.dir), "nowhere")); err == nil {
		t.Fatal("moved a pair to a path that does not exist")
	}
	file := filepath.Join(filepath.Dir(r.dir), "a-file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := r.engine.Store.MovePairLocal("p1", file); err == nil {
		t.Fatal("moved a folder pair onto a file")
	}
	pairs, _ := r.engine.Store.LoadPairs()
	if len(pairs) != 1 || pairs[0].Local != r.dir {
		t.Fatalf("a refused move changed the pair: %+v", pairs)
	}
}

// The mirror folder is gone — unplugged drive, moved by hand, deleted — and
// the baseline still remembers files. Recreating it empty and running would
// make every remembered file "deleted here" and delete it on the server.
// The run refuses instead, names the way out, and creates nothing.
func TestAVanishedMirrorWithHistoryRefusesToRun(t *testing.T) {
	r := newRig(t)
	r.writeRemote("a.txt", "on the server")
	r.writeLocal("b.txt", "on the laptop")
	r.run()
	if _, ok := r.srv.files["b.txt"]; !ok {
		t.Fatal("seed run did not upload")
	}

	if err := os.RemoveAll(r.dir); err != nil {
		t.Fatal(err)
	}
	_, err := r.engine.Run(context.Background())
	if err == nil {
		t.Fatal("a vanished mirror with history must refuse to run")
	}
	if !strings.Contains(err.Error(), "sync move") {
		t.Fatalf("the refusal must name the way out, got: %v", err)
	}
	for _, rel := range []string{"a.txt", "b.txt"} {
		if _, ok := r.srv.files[rel]; !ok {
			t.Fatalf("%s was deleted on the server", rel)
		}
	}
	if _, statErr := os.Stat(r.dir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("the refused run recreated the mirror folder")
	}

	// With no history there is nothing to lose: a fresh pair's folder is
	// still created on demand.
	if err := os.Remove(filepath.Join(r.engine.Store.Dir, "baseline", "p1.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.engine.Run(context.Background()); err != nil {
		t.Fatalf("a pair without history must create its folder: %v", err)
	}
}

// A run that dies mid-way — the laptop closed, the watcher killed — continues
// from its checkpoint, UPLOADS included. The adopt rule covers downloads; an
// uploaded file gets the server's own mtime, so without a baseline row every
// one of them used to come back as a conflict pair on the next run.
func TestAnInterruptedRunResumesFromItsCheckpoint(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 12; i++ {
		r.writeRemote(fmt.Sprintf("down/d%02d.txt", i), "from the server")
	}
	for i := 0; i < 12; i++ {
		r.writeLocal(fmt.Sprintf("up/u%02d.txt", i), "from the laptop")
	}
	r.engine.Transfers = 1 // planner order: the 12 downloads, then the 12 uploads
	r.engine.CheckpointEvery = 5

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	transfers := 0
	r.srv.afterTransfer = func() {
		transfers++
		if transfers == 16 { // 12 downloads + 4 uploads, then the plug is pulled
			cancel()
		}
	}
	res, _ := r.engine.Run(ctx)
	if res.Downloaded != 12 || res.Uploaded != 4 {
		t.Fatalf("the interruption did not land where intended: %+v", res)
	}

	rows, had, err := r.engine.Store.LoadBaseline("p1")
	if err != nil || !had {
		t.Fatalf("no checkpoint on disk: had=%v err=%v", had, err)
	}
	// The two folders the run created are recorded too (a folder row is
	// what later lets a folder DELETE propagate); the files are what this
	// test is about.
	files := 0
	for _, e := range rows {
		if !e.IsDir {
			files++
		}
	}
	if files != 16 {
		t.Fatalf("checkpoint must hold the 16 settled files, has %d (rows: %v)", files, rows)
	}
	if e, ok := rows["up/u03.txt"]; !ok || e.Remote == "" || e.Local == "" {
		t.Fatalf("an upload's row must carry BOTH signatures (the remote one from the server's answer): %+v ok=%v", e, ok)
	}

	r.srv.afterTransfer = nil
	res2 := r.run()
	if res2.Conflicts != 0 {
		t.Fatalf("resume made conflict copies: %+v", res2)
	}
	if res2.Uploaded != 8 || res2.Downloaded != 0 {
		t.Fatalf("resume must finish exactly the 8 pending uploads and redo nothing: %+v", res2)
	}
	for i := 0; i < 12; i++ {
		if _, ok := r.srv.files[fmt.Sprintf("up/u%02d.txt", i)]; !ok {
			t.Fatalf("up/u%02d.txt never reached the server", i)
		}
	}
}

// A corrupt baseline must degrade to a merge, never to "everything was deleted".
func TestACorruptBaselineFallsBackToAFirstRun(t *testing.T) {
	r := newRig(t)
	r.writeLocal("a.txt", "keep me")
	r.run()

	bad := filepath.Join(r.engine.Store.Dir, "baseline", "p1.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	delete(r.srv.files, "a.txt") // looks like a remote delete

	res := r.run()

	if !res.FirstRun {
		t.Error("a corrupt baseline should be treated as no baseline")
	}
	if !r.localExists("a.txt") {
		t.Error("a corrupt baseline must not cause a deletion")
	}
}

func TestSyncStateDirectoryIsNeverSynced(t *testing.T) {
	r := newRig(t)
	r.writeLocal(".filex-sync/state.json", "internal")
	r.writeLocal("real.txt", "user file")

	r.run()

	if _, ok := r.srv.files[".filex-sync/state.json"]; ok {
		t.Error("the engine uploaded its own bookkeeping")
	}
	if _, ok := r.srv.files["real.txt"]; !ok {
		t.Error("a real file next to it should still have synced")
	}
}

// Pairing to a server folder that does not exist yet must work. Measured
// against a live server first: the walk 404s on a missing root and the whole
// pair failed on every run, which no amount of retrying fixes.
func TestPairingToAMissingRemoteFolderCreatesIt(t *testing.T) {
	r := newRig(t)
	r.engine.Pair.Remote = "docs://work/brand-new"
	r.srv.root = "docs://work/brand-new"
	delete(r.srv.dirs, "") // the fake now knows of no such folder at all
	r.writeLocal("a.txt", "content")

	res, err := r.engine.Run(context.Background())
	if err != nil {
		t.Fatalf("run against a missing remote folder: %v", err)
	}
	if len(res.Errors) > 0 {
		t.Fatalf("run reported errors: %v", res.Errors)
	}
	if got := string(r.srv.files["a.txt"]); got != "content" {
		t.Errorf("file did not reach the newly created folder, got %q", got)
	}
}

func TestResultCountsAreMeasurements(t *testing.T) {
	r := newRig(t)
	r.writeLocal("up.txt", "a")
	r.writeRemote("down.txt", "b")

	res := r.run()

	if res.Uploaded != 1 || res.Downloaded != 1 {
		t.Errorf("Uploaded=%d Downloaded=%d, want 1/1", res.Uploaded, res.Downloaded)
	}
	if res.Applied != res.Planned {
		t.Errorf("Applied=%d Planned=%d — a clean run should complete everything", res.Applied, res.Planned)
	}
}

var _ = bytes.MinRead
