package ondemand

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/cloudfiles"
)

func init() { Settle = 0 }

func TestListAndRead(t *testing.T) {
	g := newRig(t)
	big := strings.Repeat("0123456789abcdef", 3000) // 48000 bytes, several blocks
	g.r.put("hello.txt", "hello")
	g.r.put("empty.txt", "")
	g.r.put("big.bin", big)
	g.r.put("docs/nested/deep.txt", "deep")
	g.open("")
	eq(t, "root", names(t, g.root), []string{"big.bin", "docs", "empty.txt", "hello.txt"})
	eq(t, "hello", g.read("hello.txt"), "hello")
	eq(t, "empty", g.read("empty.txt"), "")
	if got := g.read("big.bin"); got != big {
		t.Fatalf("big.bin: %d bytes, first diff somewhere", len(got))
	}
	if n := g.r.count("read"); n < 48000/8192 {
		t.Fatalf("big.bin read in %d ranges, want blocks of 8192", n)
	}
	eq(t, "docs is partial", g.state("docs").Partial, true)
	g.open("docs")
	g.open("docs/nested")
	eq(t, "deep", g.read("docs/nested/deep.txt"), "deep")
	id := g.identity("hello.txt")
	eq(t, "identity", []any{id.Name, id.Size, id.Dir}, []any{"hello.txt", 5, false})
}

func TestRangeRead(t *testing.T) {
	g := newRig(t)
	g.r.put("r.txt", strings.Repeat("x", 10000)+"TAIL")
	g.open("")
	var got []byte
	w, err := cloudfiles.NewDataWriter(8192, 4096, 10004, cloudfiles.Alignment, func(off int64, b []byte) error {
		got = append(got, b...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	req := &cloudfiles.Request{Path: g.path("r.txt"), Identity: g.state("r.txt").Identity, FileSize: 10004}
	if err := g.p.FetchData(context.Background(), req, w.Offset(), w.Remaining(), w); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	eq(t, "tail", string(got[len(got)-4:]), "TAIL")
	eq(t, "length", len(got), 10004-8192)
}

// The desktop app does not install an update, and keeps the computer awake,
// while a file someone opened is downloading: the engine says when the first
// download starts and when the last one ends - once per busy span, however
// many files overlap, and a download that fails ends it too.
func TestDownloadsSayWhenTheyRunAndWhenTheyEnd(t *testing.T) {
	g := newRig(t)
	g.r.put("a.txt", "aaaa")
	g.r.put("b.txt", "bbbb")
	g.open("")
	span := []string{"ondemand.fetching", "ondemand.fetched"}
	if err := g.fetch("a.txt", 4); err != nil {
		t.Fatal(err)
	}
	eq(t, "one download", g.codes(span...), span)

	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	g.r.mu.Lock()
	g.r.readHook = func() { entered <- struct{}{}; <-release }
	g.r.mu.Unlock()
	done := make(chan error, 2)
	go func() { done <- g.fetch("a.txt", 4) }()
	go func() { done <- g.fetch("b.txt", 4) }()
	<-entered
	<-entered
	eq(t, "two at once: one start", g.codes(span...), append(span, "ondemand.fetching"))
	release <- struct{}{}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	eq(t, "one of two done: still busy", g.codes(span...), append(span, "ondemand.fetching"))
	release <- struct{}{}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	eq(t, "both done", g.codes(span...), append(span, span...))

	g.r.mu.Lock()
	g.r.readHook = nil
	g.r.failAll = errors.New("server down")
	g.r.mu.Unlock()
	if err := g.fetch("a.txt", 4); err == nil {
		t.Fatal("a download from a server that is down succeeded")
	}
	eq(t, "a failed download ends its span", g.codes(span...), append(append(span, span...), span...))
}

func TestNamesWindowsCannotHold(t *testing.T) {
	g := newRig(t)
	g.r.put("a:b.txt", "colon")
	g.r.put("CON", "device")
	g.r.put("Rapor.docx", "upper")
	g.r.put("rapor.docx", "lower")
	g.r.put("secret.e2e/x.txt", "hidden")
	g.open("")
	got := names(t, g.root)
	if len(got) != 4 {
		t.Fatalf("names %v: want 4 (two of them renamed, the encrypted folder hidden)", got)
	}
	for _, n := range got {
		if strings.Contains(n, ":") || n == "CON" || strings.Contains(n, ".e2e") {
			t.Fatalf("%q is not a name Windows holds, or should be hidden", n)
		}
	}
	// Every local name reads its own server file.
	seen := map[string]bool{}
	for _, n := range got {
		seen[g.read(n)] = true
	}
	eq(t, "contents", len(seen), 4)
	for _, want := range []string{"colon", "device", "upper", "lower"} {
		if !seen[want] {
			t.Fatalf("%q never read; read %v", want, seen)
		}
	}
}

func TestRenameAndMoveGoToTheServer(t *testing.T) {
	g := newRig(t)
	g.r.put("a.txt", "a")
	g.r.put("a:b.txt", "colon")
	g.r.put("sub/keep.txt", "k")
	g.open("")
	g.open("sub")
	g.rename("a.txt", "renamed.txt")
	colon := ""
	for _, n := range names(t, g.root) {
		if strings.HasPrefix(n, "a") && n != "a.txt" {
			colon = n
		}
	}
	g.rename(colon, "sub/"+colon)
	eq(t, "queued", g.p.Queue.Len(), 2)
	g.tick(true)
	eq(t, "queue drained", g.p.Queue.Len(), 0)
	if !g.r.has("renamed.txt") || g.r.has("a.txt") {
		t.Fatal("rename did not reach the server")
	}
	// A move keeps the server name, which Windows could not hold.
	if !g.r.has("sub/a:b.txt") || g.r.has("a:b.txt") {
		t.Fatal("move did not keep the server name a:b.txt")
	}
	// The full refresh after it changed nothing here.
	eq(t, "root", names(t, g.root), []string{"renamed.txt", "sub"})
	eq(t, "sub", names(t, g.path("sub")), []string{colon, "keep.txt"})
	eq(t, "renamed reads", g.read("renamed.txt"), "a")
	eq(t, "moved reads", g.read("sub/"+colon), "colon")
}

func TestRenameUpdatesIdentityName(t *testing.T) {
	g := newRig(t)
	g.r.put("dir/x.txt", "x")
	g.open("")
	g.rename("dir", "folder")
	eq(t, "identity follows", g.identity("folder").Name, "folder")
	g.tick(true)
	g.open("folder")
	eq(t, "child under renamed folder", g.read("folder/x.txt"), "x")
}

func TestDeleteGoesToTheServerAndSurvivesARestart(t *testing.T) {
	g := newRig(t)
	g.r.put("gone.txt", "g")
	g.r.put("stays.txt", "s")
	g.open("")
	if err := g.remove("gone.txt"); err != nil {
		t.Fatal(err)
	}
	eq(t, "queued", g.p.Queue.Len(), 1)
	// The process ends before the server heard of it.
	q2, err := OpenQueue(g.p.Queue.path)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "queue after restart", q2.Len(), 1)
	g.p.Queue = q2
	g.tick(true)
	if g.r.has("gone.txt") {
		t.Fatal("delete did not reach the server")
	}
	eq(t, "trash", g.r.trash, []string{"gone.txt"})
	eq(t, "root", names(t, g.root), []string{"stays.txt"})
}

func TestRefreshWaitsForChangesOnTheirWay(t *testing.T) {
	g := newRig(t)
	g.r.put("x.txt", "x")
	g.open("")
	path := g.path("x.txt")
	req := &cloudfiles.Request{Path: path, Identity: g.state("x.txt").Identity}
	if err := g.p.Delete(context.Background(), req, cloudfiles.DeleteInfo{}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	g.f.forget(path)
	// Windows deleted it but the completion has not arrived yet: a refresh
	// now must not bring the file back.
	if err := g.p.Refresh(context.Background(), nil); !errors.Is(err, errBusy) {
		t.Fatalf("Refresh during a delete: %v, want errBusy", err)
	}
	if g.exists("x.txt") {
		t.Fatal("refresh brought back a file being deleted")
	}
	g.p.Deleted(req, cloudfiles.DeleteInfo{})
	g.tick(true)
	if g.exists("x.txt") || g.r.has("x.txt") {
		t.Fatal("delete not finished")
	}
}

func TestServerChangesReachTheTree(t *testing.T) {
	g := newRig(t)
	g.r.put("same.txt", "same")
	g.r.put("changes.txt", "v1")
	g.r.put("goes.txt", "bye")
	g.r.put("pinned.txt", "p1")
	g.open("")
	eq(t, "v1", g.read("changes.txt"), "v1")
	_ = g.f.SetPin(g.path("pinned.txt"), cloudfiles.PinPinned, false)
	g.tick(false)
	eq(t, "pinned hydrated", g.state("pinned.txt").OnDisk, 2)

	g.r.put("changes.txt", "version two")
	g.r.put("pinned.txt", "p2!")
	g.r.del("goes.txt")
	g.r.put("new.txt", "new")
	g.tick(true)
	eq(t, "root", names(t, g.root), []string{"changes.txt", "new.txt", "pinned.txt", "same.txt"})
	s := g.state("changes.txt")
	eq(t, "changed file dehydrated", []any{s.OnDisk, s.InSync}, []any{0, true})
	eq(t, "changed size", g.identity("changes.txt").Size, len("version two"))
	eq(t, "changed reads", g.read("changes.txt"), "version two")
	eq(t, "pinned stays here, new version", string(mustRead(t, g.path("pinned.txt"))), "p2!")
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestStaleReadRefusesAndRefreshes(t *testing.T) {
	g := newRig(t)
	g.r.put("s.txt", "old")
	g.open("")
	g.r.put("s.txt", "newer")
	if err := g.f.Hydrate(g.path("s.txt")); err == nil {
		t.Fatal("hydrating a file that changed on the server succeeded: the bytes would not match its size")
	}
	g.tick(false) // the failed read marked the folder
	eq(t, "refreshed", g.read("s.txt"), "newer")
}

func TestEditUploadsWithPrecondition(t *testing.T) {
	g := newRig(t)
	g.r.put("doc.txt", "one")
	g.open("")
	g.read("doc.txt")
	g.f.edit(t, g.path("doc.txt"), "two!")
	g.tick(false)
	got, _ := g.r.get("doc.txt")
	eq(t, "server", got, "two!")
	s := g.state("doc.txt")
	eq(t, "in sync again", s.InSync, true)
	eq(t, "identity is the new version", g.identity("doc.txt").Size, 4)
	// A second pass does nothing.
	n := g.r.count("upload")
	g.tick(false)
	eq(t, "no second upload", g.r.count("upload"), n)
}

// Windows takes the mark off a file that is renamed: nothing was changed in it.
func TestARenamedFileIsNotSentAgain(t *testing.T) {
	g := newRig(t)
	g.r.put("doc.txt", "one")
	g.open("")
	g.read("doc.txt")
	at := time.UnixMilli(g.identity("doc.txt").MTime)
	eq(t, "touch", os.Chtimes(g.path("doc.txt"), at, at), nil)
	eq(t, "mark", g.f.SetInSync(g.path("doc.txt"), false), nil)
	g.tick(false)
	eq(t, "uploads", g.r.count("upload"), 0)
	eq(t, "in sync", g.state("doc.txt").InSync, true)
}

func TestTheSameEditOnBothSidesMakesNoCopy(t *testing.T) {
	g := newRig(t)
	g.r.put("doc.txt", "one")
	g.open("")
	g.read("doc.txt")
	g.f.edit(t, g.path("doc.txt"), "the same")
	g.r.put("doc.txt", "the same")
	g.tick(false)
	eq(t, "no copy here", names(t, g.root), []string{"doc.txt"})
	eq(t, "nobody is told of a copy", len(g.r.kept), 0)
	eq(t, "in sync", g.state("doc.txt").InSync, true)
}

func TestEditAgainstServerChangeKeepsBoth(t *testing.T) {
	g := newRig(t)
	g.r.put("doc.txt", "one")
	g.open("")
	g.read("doc.txt")
	g.r.put("doc.txt", "server edit")
	g.f.edit(t, g.path("doc.txt"), "local edit")
	at := time.Date(2026, 12, 9, 10, 30, 0, 0, time.UTC)
	now = func() time.Time { return at }
	defer func() { now = time.Now }()
	// The edit must be settled by the clock the engine reads, the fixed one
	// that names the conflict copy. edit() dates it an hour before the wall
	// clock, which from 11:30 UTC on 2026-12-09 lay ahead of that fixed
	// clock: the engine left the edit alone as written a moment ago, and the
	// test went red with nothing uploaded beside the server's version.
	old := at.Add(-time.Hour)
	_ = os.Chtimes(g.path("doc.txt"), old, old)
	settled := false
	g.r.keptHook = func() { settled = g.state("doc (conflict 2026-12-09 10.30).txt").InSync }
	g.tick(false)
	g.tick(false)
	eq(t, "in sync before the server is asked to tell", settled, true)
	srv, _ := g.r.get("doc.txt")
	eq(t, "server keeps its edit", srv, "server edit")
	conflict := "doc (conflict 2026-12-09 10.30).txt"
	local, _ := g.r.get(conflict)
	eq(t, "local edit uploaded beside it", local, "local edit")
	eq(t, "both here", names(t, g.root), []string{conflict, "doc.txt"})
	eq(t, "original name has the server version", g.read("doc.txt"), "server edit")
	eq(t, "conflict copy in sync", g.state(conflict).InSync, true)
	eq(t, "the other person is told", g.r.kept, []string{adapter + "doc.txt|" + conflict + "|false"})
}

// A folder taken out of sync keeps what had been downloaded as ordinary
// files. Turned on again, those are the server's files, not second versions of
// them (#214); one that differs, also at the same size, still keeps both.
func TestFileAlreadyHereThatTheServerHasToo(t *testing.T) {
	g := newRig(t)
	g.p.Block = 4
	g.r.put("same.txt", "0123456789")
	g.r.put("empty.txt", "")
	g.r.put("differs.txt", "0123456789")
	g.r.put("longer.txt", "0123456789")
	g.open("")
	for name, content := range map[string]string{"same.txt": "0123456789", "empty.txt": "", "differs.txt": "012345678X", "longer.txt": "0123456789 and more"} {
		g.f.forget(g.path(name)) // an ordinary file of its own
		g.f.edit(t, g.path(name), content)
	}
	g.tick(false)
	g.tick(false)
	for _, name := range []string{"same.txt", "empty.txt"} {
		st := g.state(name)
		eq(t, name+" is the server's file now", st.Placeholder && st.InSync, true)
	}
	var copies []string
	for _, n := range names(t, g.root) {
		if strings.Contains(n, "conflict") {
			copies = append(copies, n[:strings.Index(n, " ")])
			if !g.r.has(n) {
				t.Errorf("%s is not on the server", n)
			}
		}
	}
	eq(t, "kept twice", copies, []string{"differs", "longer"})
	for _, name := range []string{"same.txt", "differs.txt", "longer.txt"} {
		srv, _ := g.r.get(name)
		eq(t, name+" on the server", srv, "0123456789")
	}
}

func TestNewFilesAndFoldersUpload(t *testing.T) {
	g := newRig(t)
	g.r.put("x.txt", "x")
	g.open("")
	if err := os.MkdirAll(g.path("made/inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(g.path("made/inner/n.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(g.path("made/inner/n.txt"), old, old)
	g.tick(false)
	got, _ := g.r.get("made/inner/n.txt")
	eq(t, "uploaded", got, "new")
	eq(t, "converted", g.state("made/inner/n.txt").Placeholder, true)
	eq(t, "folder converted", g.state("made").Placeholder, true)
}

func TestNewFileNameTakenOnServerKeepsBoth(t *testing.T) {
	g := newRig(t)
	g.r.put("dir/keep.txt", "k")
	g.open("")
	g.open("dir")
	// A file the server got meanwhile, under the same name.
	g.r.put("dir/same.txt", "server")
	if err := os.WriteFile(g.path("dir/same.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(g.path("dir/same.txt"), old, old)
	g.tick(false)
	g.tick(true)
	srv, _ := g.r.get("dir/same.txt")
	eq(t, "server file untouched", srv, "server")
	found := false
	for _, n := range names(t, g.path("dir")) {
		if strings.Contains(n, "conflict") {
			b, _ := g.r.get("dir/" + n)
			eq(t, "local copy uploaded", b, "mine")
			found = true
		}
	}
	if !found {
		t.Fatalf("no conflict copy in %v", names(t, g.path("dir")))
	}
}

func TestGoneOnServerKeepsLocalEdit(t *testing.T) {
	g := newRig(t)
	g.r.put("e.txt", "e")
	g.r.put("d/inner.txt", "i")
	g.open("")
	g.open("d")
	g.read("e.txt")
	g.f.edit(t, g.path("e.txt"), "edited")
	// Upload of the edit has not happened yet when the server deletes it:
	// stop the scan from uploading by refreshing directly.
	g.r.del("e.txt")
	g.read("d/inner.txt")
	g.f.edit(t, g.path("d/inner.txt"), "inner edited")
	g.r.del("d")
	if err := g.p.Refresh(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	got, _ := g.r.get("e.txt")
	eq(t, "edit beats delete", got, "edited")
	if !g.exists("d/inner.txt") {
		t.Fatal("a folder holding an edit was removed")
	}
	g.tick(true)
	inner, _ := g.r.get("d/inner.txt")
	eq(t, "the edit in the kept folder reached the server", inner, "inner edited")
}

func TestPinnedFolderIsListedAndKept(t *testing.T) {
	g := newRig(t)
	g.r.put("keep/a.txt", "a")
	g.r.put("keep/sub/b.txt", "b")
	g.open("")
	_ = g.f.SetPin(g.path("keep"), cloudfiles.PinPinned, false)
	g.tick(false)
	g.tick(false)
	eq(t, "a here", g.state("keep/a.txt").OnDisk, 1)
	eq(t, "b here", g.state("keep/sub/b.txt").OnDisk, 1)
	eq(t, "a content", string(mustRead(t, g.path("keep/a.txt"))), "a")
}

func TestFreeUpSpace(t *testing.T) {
	g := newRig(t)
	g.r.put("f.txt", "free me")
	g.open("")
	g.read("f.txt")
	_ = g.f.SetPin(g.path("f.txt"), cloudfiles.PinUnpinned, false)
	g.tick(false)
	s := g.state("f.txt")
	eq(t, "freed", []any{s.OnDisk, s.Unpinned}, []any{0, false})
	eq(t, "reads again", g.read("f.txt"), "free me")
}

// "Free up space" is answered as soon as Windows says the file changed,
// without waiting for a pass: another program's CfDehydratePlaceholder waits
// for it (with no limit on a root registered without auto-dehydration), and
// it touches nothing on the server, so it is answered while sync is paused
// too (#432, lab run 48262352009).
func TestFreeUpSpaceIsAnsweredWithoutAPass(t *testing.T) {
	g := newRig(t)
	g.r.put("f.txt", "free me")
	g.r.put("edited.txt", "server")
	g.open("")
	g.read("f.txt")
	g.read("edited.txt")
	_ = g.f.SetPin(g.path("f.txt"), cloudfiles.PinUnpinned, false)
	g.p.FreeUnpinned(g.path("f.txt"))
	s := g.state("f.txt")
	eq(t, "freed", []any{s.OnDisk, s.Unpinned}, []any{0, false})
	eq(t, "said once", g.codes("ondemand.freed"), []string{"ondemand.freed"})
	g.p.FreeUnpinned(g.path("f.txt"))
	eq(t, "nothing more to free", g.codes("ondemand.freed"), []string{"ondemand.freed"})

	// Changed here: its bytes are not on the server yet. It stays until the
	// edit is uploaded, and a pass frees it then.
	_ = g.f.SetInSync(g.path("edited.txt"), false)
	_ = g.f.SetPin(g.path("edited.txt"), cloudfiles.PinUnpinned, false)
	g.p.FreeUnpinned(g.path("edited.txt"))
	eq(t, "an edit stays", g.state("edited.txt").OnDisk > 0, true)

	g.p.FreeUnpinned(g.root)
	g.p.FreeUnpinned(g.path("gone.txt"))
	eq(t, "folders and missing paths are left alone", g.codes("ondemand.freed"), []string{"ondemand.freed"})
}

func TestMoveOutOfTheRootDeletesOnceGone(t *testing.T) {
	g := newRig(t)
	g.r.put("out.txt", "o")
	g.open("")
	g.read("out.txt") // Windows brings the bytes before a move out
	path := g.path("out.txt")
	req := &cloudfiles.Request{Path: path, Identity: g.state("out.txt").Identity}
	outside := filepath.Join(filepath.Dir(g.root), "out.txt")
	if err := g.p.Rename(context.Background(), req, cloudfiles.RenameInfo{Target: outside, SourceInScope: true}); err != nil {
		t.Fatal(err)
	}
	// The move has not happened yet: the delete waits.
	if _, _, err := g.p.Queue.Drain(context.Background(), g.r, func(Event) {}); err != nil {
		t.Fatal(err)
	}
	if !g.r.has("out.txt") {
		t.Fatal("deleted on the server before the item left the root")
	}
	if err := os.Rename(path, outside); err != nil {
		t.Fatal(err)
	}
	g.f.forget(path)
	g.tick(true)
	if g.r.has("out.txt") {
		t.Fatal("moved out but still on the server")
	}
	eq(t, "moved file kept", string(mustRead(t, outside)), "o")
}

func TestReadOnlyRefusesDeleteAndRename(t *testing.T) {
	g := newRig(t)
	g.r.put("ro/x.txt", "x")
	g.r.setRO("ro")
	g.open("")
	g.open("ro")
	if err := g.remove("ro/x.txt"); !errors.Is(err, errReadOnly) {
		t.Fatalf("delete of a read-only item: %v", err)
	}
	req := &cloudfiles.Request{Path: g.path("ro/x.txt"), Identity: g.state("ro/x.txt").Identity}
	if err := g.p.Rename(context.Background(), req, cloudfiles.RenameInfo{Target: g.path("ro/y.txt"), TargetInScope: true, SourceInScope: true}); !errors.Is(err, errReadOnly) {
		t.Fatalf("rename of a read-only item: %v", err)
	}
	if err := g.p.Delete(context.Background(), &cloudfiles.Request{Path: g.root}, cloudfiles.DeleteInfo{}); err == nil {
		t.Fatal("the root itself may be deleted")
	}
}

func TestRefusedRenameIsUndone(t *testing.T) {
	g := newRig(t)
	g.r.put("a.txt", "a")
	g.open("")
	g.rename("a.txt", "b.txt")
	g.r.put("b.txt", "someone else's b") // the name is taken before the move
	g.tick(false)
	if !g.has("ondemand.op_dropped") {
		t.Fatal("a refused move was not reported")
	}
	eq(t, "server", []any{g.r.has("a.txt"), g.r.has("b.txt")}, []any{true, true})
	eq(t, "local tree follows the server", names(t, g.root), []string{"a.txt", "b.txt"})
	eq(t, "a", g.read("a.txt"), "a")
	eq(t, "b", g.read("b.txt"), "someone else's b")
}

func TestServerDownLeavesQueue(t *testing.T) {
	g := newRig(t)
	g.r.put("a.txt", "a")
	g.open("")
	g.rename("a.txt", "b.txt")
	g.r.failAll = errors.New("network down")
	if err := g.p.Tick(context.Background(), nil, false); err == nil {
		t.Fatal("tick with the server down reported nothing")
	}
	eq(t, "still queued", g.p.Queue.Len(), 1)
	eq(t, "tries", g.p.Queue.Ops()[0].Tries, 1)
	g.r.failAll = nil
	g.tick(false)
	eq(t, "moved", g.r.has("b.txt"), true)
}

func TestIdentityRoundTrip(t *testing.T) {
	id := Identity{Name: "a:b.txt", ID: "7", Size: 3, MTime: 9, RO: true}
	b, err := id.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeIdentity(b)
	if err != nil {
		t.Fatal(err)
	}
	got.V = 0
	eq(t, "round trip", got, id)
	if _, err := (Identity{Name: strings.Repeat("x", cloudfiles.MaxIdentity)}).Encode(); err == nil {
		t.Fatal("an identity over the platform's limit encoded")
	}
	if _, err := DecodeIdentity(nil); err == nil {
		t.Fatal("empty identity decoded")
	}
}

func TestConflictName(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)
	eq(t, "ext", conflictName("a.docx", at), "a (conflict 2026-01-02 03.04).docx")
	eq(t, "no ext", conflictName("Makefile", at), "Makefile (conflict 2026-01-02 03.04)")
	eq(t, "dotfile", conflictName(".env", at), ".env (conflict 2026-01-02 03.04)")
}

func TestRemoteHelpers(t *testing.T) {
	eq(t, "parent top", parentRemote("s3://a.txt"), "s3://")
	eq(t, "parent of a storage", parentRemote("s3://"), "")
	eq(t, "base of a storage", baseRemote("s3://"), "s3")
	eq(t, "join under storages", joinRemote("", "s3"), "s3://")
	eq(t, "parent deep", parentRemote("s3://d/e/a.txt"), "s3://d/e")
	eq(t, "base", baseRemote("s3://d/e/a.txt"), "a.txt")
	eq(t, "base of a folder with a slash", baseRemote("s3://d/e/"), "e")
	eq(t, "join root", joinRemote("s3://", "a"), "s3://a")
	eq(t, "join", joinRemote("s3://d", "a"), "s3://d/a")
}

func TestTickRefreshesAnnouncedFolders(t *testing.T) {
	g := newRig(t)
	g.r.put("a:b/x.txt", "x")
	g.r.put("closed/y.txt", "y")
	g.open("")
	var colon string
	for _, n := range names(t, g.root) {
		if n != "closed" {
			colon = n
		}
	}
	g.open(colon)
	g.r.put("a:b/new.txt", "n")
	g.r.put("closed/z.txt", "z")
	lists := g.r.count("list")
	if err := g.p.Tick(context.Background(), []string{"mem://a:b", "mem://closed", "other://x"}, false); err != nil {
		t.Fatal(err)
	}
	eq(t, "announced folder refreshed", names(t, g.path(colon)), []string{"new.txt", "x.txt"})
	eq(t, "one listing: the folder not opened here is not listed", g.r.count("list")-lists, 1)
	if d, ok := g.p.localOf("mem://"); !ok || d != g.root {
		t.Fatalf("localOf(root) = %q, %v", d, ok)
	}
}

func TestFreshFileWaitsAndSaysSo(t *testing.T) {
	g := newRig(t)
	g.r.put("x.txt", "x")
	g.open("")
	old := Settle
	Settle = time.Hour
	defer func() { Settle = old }()
	if err := os.WriteFile(g.path("new.txt"), []byte("n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g.tick(false)
	if g.r.has("new.txt") {
		t.Fatal("a file written a moment ago was uploaded at once")
	}
	eq(t, "unsettled", g.p.Unsettled(), true)
	eq(t, "forgotten once read", g.p.Unsettled(), false)
	Settle = 0
	g.tick(false)
	eq(t, "uploaded once settled", g.r.has("new.txt"), true)
}

// A file whose modification time lies ahead of the clock (a machine or a
// camera whose clock runs ahead, an archive that kept a later date) was not
// written a moment ago: a new file and an edit alike are uploaded on the
// first pass, not left until the clock passes that date (task #466). A file
// written a moment ago by the same clock still waits for Settle. The engine's
// clock is fixed and every file time here is taken from it, so the test
// reads the same whenever it runs.
func TestFileDatedAheadUploadsAtOnce(t *testing.T) {
	g := newRig(t)
	g.r.put("doc.txt", "one")
	g.open("")
	g.read("doc.txt")
	at := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	now = func() time.Time { return at }
	defer func() { now = time.Now }()
	old := Settle
	Settle = 3 * time.Second
	defer func() { Settle = old }()

	ahead := at.Add(48 * time.Hour)
	if err := os.WriteFile(g.path("new.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(g.path("new.txt"), ahead, ahead)
	g.f.edit(t, g.path("doc.txt"), "two!")
	_ = os.Chtimes(g.path("doc.txt"), ahead, ahead)
	g.tick(false)
	got, _ := g.r.get("new.txt")
	eq(t, "a new file dated ahead uploaded", got, "new")
	got, _ = g.r.get("doc.txt")
	eq(t, "an edit dated ahead uploaded", got, "two!")
	eq(t, "nothing left for later", g.p.Unsettled(), false)

	moment := at.Add(-time.Second)
	if err := os.WriteFile(g.path("fresh.txt"), []byte("f"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(g.path("fresh.txt"), moment, moment)
	g.tick(false)
	eq(t, "a file written a moment ago waits", g.r.has("fresh.txt"), false)
	eq(t, "and says so", g.p.Unsettled(), true)
	at = at.Add(Settle)
	g.tick(false)
	eq(t, "uploaded once settled", g.r.has("fresh.txt"), true)
}

// What is new or changed here is listed without the server, by a provider that
// hosts nothing.
func TestWaiting(t *testing.T) {
	g := newRig(t)
	g.r.put("dir/a.txt", "a")
	g.r.put("dir/b.txt", "b")
	g.r.put("shut/x.txt", "x")
	g.open("")
	g.open("dir")
	g.read("dir/a.txt")
	look := &Provider{Root: g.root, Remote: adapter, P: g.f, Skip: func(p string) bool { return p == g.path("kept") }}
	list := func() []string {
		t.Helper()
		got, err := look.Waiting(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, w := range got {
			s := "changed "
			if w.New {
				s = "new "
			}
			if w.Dir {
				s += "folder "
			}
			out = append(out, s+strings.TrimPrefix(w.Remote, adapter))
		}
		return out
	}
	eq(t, "in step", list(), []string{})

	for _, d := range []string{"empty", "made/inner", "kept"} {
		if err := os.MkdirAll(g.path(d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"made/inner/n.txt", "dir/new.txt", "kept/not-ours.txt"} {
		if err := os.WriteFile(g.path(f), []byte("n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	g.f.edit(t, g.path("dir/a.txt"), "edited")
	calls := g.r.count("list")
	eq(t, "waiting", list(), []string{"changed dir/a.txt", "new dir/new.txt", "new folder empty", "new made/inner/n.txt"})
	eq(t, "nobody asked", g.r.count("list"), calls)
	eq(t, "a folder nobody listed stays that way", g.state("shut").Partial, true)

	g.tick(false)
	eq(t, "sent", list(), []string{})
}
