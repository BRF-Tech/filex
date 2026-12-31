package mountfs

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
)

// long is a trust in listings that no test outlives: whatever is seen sooner
// was announced.
const long = time.Hour

// eventually is waitFor for the tests that need no driver.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(12 * time.Second); time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out: %s", what)
}

// heardOf collects what a binding is told.
type heardOf struct {
	mu  sync.Mutex
	all []Change
}

func (h *heardOf) on(f *FS) {
	f.OnChange(func(c Change) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.all = append(h.all, c)
	})
}

func (h *heardOf) has(c Change) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Contains(h.all, c)
}

// reads is all an open file reads.
func reads(t *testing.T, h *File) string {
	t.Helper()
	s, err := rest(h)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return s
}

// renames is the explorer's: from and to are in docs://.
func (r *rig) renames(from, to string) {
	r.t.Helper()
	if _, err := r.program().MoveIf(bg, "docs://"+from, "docs://"+to, ""); err != nil {
		r.t.Fatalf("move %s: %v", from, err)
	}
}

func TestEvents_WhatOthersDoIsSeenAtOnce(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", v1)
	r.save("sub/deep.txt", v1)
	r.save("old.txt", v1)
	r.save("gone.txt", v1)
	f := r.fs(func(c *Config) { c.AttrTTL = long })
	var heard heardOf
	heard.on(f)
	r.follows(f)
	for _, d := range []string{"/", "/sub"} {
		if _, err := f.ReadDir(bg, d); err != nil {
			t.Fatal(err)
		}
	}

	r.save("plan.txt", v1+v2)
	eventually(t, "the new size", func() bool {
		st, err := f.Stat(bg, "/plan.txt")
		return err == nil && st.Size == int64(len(v1+v2))
	})
	eventually(t, "word of the change", func() bool { return heard.has(Change{Kind: Modified, Path: "/plan.txt"}) })

	r.save("sub/new.txt", v2)
	eventually(t, "the new file in its folder", func() bool {
		all, err := f.ReadDir(bg, "/sub")
		return err == nil && len(all) == 2
	})
	eventually(t, "word of the new file", func() bool { return heard.has(Change{Kind: Created, Path: "/sub/new.txt"}) })

	// An empty folder has been shown too.
	if err := f.Mkdir(bg, "/empty"); err != nil {
		t.Fatal(err)
	}
	if all, err := f.ReadDir(bg, "/empty"); err != nil || len(all) != 0 {
		t.Fatalf("an empty folder: %v, %v", all, err)
	}
	r.save("empty/first.txt", v2)
	eventually(t, "word of the first file", func() bool { return heard.has(Change{Kind: Created, Path: "/empty/first.txt"}) })

	r.renames("old.txt", "renamed.txt")
	eventually(t, "word of the rename", func() bool {
		return heard.has(Change{Kind: Renamed, Path: "/old.txt", To: "/renamed.txt"})
	})
	if _, err := r.program().Remove(bg, "docs://gone.txt"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "word of the delete", func() bool { return heard.has(Change{Kind: Removed, Path: "/gone.txt"}) })
	if _, err := f.Stat(bg, "/gone.txt"); Classify(err) != ErrNotFound {
		t.Errorf("a deleted file: %v", err)
	}
}

// A folder is shown as soon as the drive is there, the stream comes a moment
// later: what somebody saves in between is said once it is up.
func TestEvents_WhatChangedBeforeTheStreamWasUpIsSaid(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", v1)
	f := r.fs(func(c *Config) { c.AttrTTL = long })
	var heard heardOf
	heard.on(f)
	if _, err := f.ReadDir(bg, "/"); err != nil {
		t.Fatal(err)
	}
	r.save("early.txt", v1)
	r.follows(f)
	eventually(t, "the file saved before the stream was up is said", func() bool {
		return heard.has(Change{Kind: Created, Path: "/early.txt"})
	})
}

// Follow lists folders while programs work in them: an answer that was asked
// for before something was done here comes in after it. A name that has just
// been renamed away must not be back, or the next program that makes a file of
// that name opens one that is not there.
func TestEvents_AnAnswerFromBeforeOwnWorkBringsNothingBack(t *testing.T) {
	r := newRig(t)
	r.save("sub/report.new", v1)
	f := r.fs(func(c *Config) { c.AttrTTL = long })
	before, err := f.ReadDir(bg, "/sub")
	if err != nil || len(before) != 1 {
		t.Fatalf("%v, %v", before, err)
	}
	rev := f.revision()
	if err := f.Rename(bg, "/sub/report.new", "/sub/report.docx"); err != nil {
		t.Fatal(err)
	}
	f.putAttr(rev, "/sub", &cliclient.Stat{Name: "sub", IsDir: true}, before)
	f.putAttr(rev, "/sub/report.new", before[0], nil)
	if _, err := f.Stat(bg, "/sub/report.new"); Classify(err) != ErrNotFound {
		t.Errorf("the old name: %v", err)
	}
	if f.shows("/sub/report.new") {
		t.Error("the old name is shown")
	}
	all, err := f.ReadDir(bg, "/sub")
	if err != nil || len(all) != 1 || all[0].Name != "report.docx" {
		t.Errorf("the folder: %v, %v", all, err)
	}
}

// answered has fn run between the server's answer about a file that is being
// opened and what the mount makes of it.
type answered struct {
	cliclient.Server
	fn func()
}

func (a *answered) Version(ctx context.Context, remote string) (cliclient.FileVersion, error) {
	v, err := a.Server.Version(ctx, remote)
	if fn := a.fn; fn != nil {
		a.fn = nil
		fn()
	}
	return v, err
}

// The same for an open and for an upload: the file is renamed or deleted here
// while the server's answer about it is on its way.
func TestEvents_AFileRenamedWhileItIsOpenedIsNotBack(t *testing.T) {
	for name, away := range map[string]func(*FS) error{
		"renamed": func(f *FS) error { return f.Rename(bg, "/report.new", "/report.docx") },
		"deleted": func(f *FS) error { return f.Remove(bg, "/report.new") },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.save("report.new", v1)
			between := &answered{}
			f := r.fs(func(c *Config) {
				c.AttrTTL = long
				between.Server, c.Client = c.Client, between
			})
			between.fn = func() {
				if err := away(f); err != nil {
					t.Error(err)
				}
			}
			if h, err := f.OpenFile(bg, "/report.new", os.O_RDONLY); err == nil {
				_ = h.Close(bg)
			}
			if _, err := f.Stat(bg, "/report.new"); Classify(err) != ErrNotFound {
				t.Errorf("after the open, the old name: %v", err)
			}

			r.save("report.new", v1)
			f.Forget("/report.new")
			rev := f.revision()
			_ = f.Remove(bg, "/report.docx")
			if err := away(f); err != nil {
				t.Fatal(err)
			}
			f.wrote(rev, "/report.new", &cliclient.Stat{Name: "report.new"})
			if _, err := f.Stat(bg, "/report.new"); Classify(err) != ErrNotFound {
				t.Errorf("after the upload, the old name: %v", err)
			}
		})
	}
}

// An answer that was asked for before a change is not trusted after it.
func TestEvents_AnAnswerFromBeforeTheChangeIsNotKept(t *testing.T) {
	r := newRig(t)
	r.save("sub/plan.txt", v1)
	r.save("other/plan.txt", v1)
	f := r.fs(func(c *Config) { c.AttrTTL = long })
	rev := f.revision()
	st, err := f.Stat(bg, "/sub/plan.txt")
	if err != nil {
		t.Fatal(err)
	}
	f.Changed("/sub")
	f.putAttr(rev, "/sub/plan.txt", st, nil)
	f.putAttr(rev, "/other/plan.txt", st, nil)
	if _, ok := f.cachedAttr("/sub/plan.txt"); ok {
		t.Error("the old answer is trusted")
	}
	if _, ok := f.cachedAttr("/other/plan.txt"); !ok {
		t.Error("an answer about another folder is not")
	}
	if !f.shows("/sub/plan.txt") {
		t.Error("a rename onto it would be refused: the mount has shown it")
	}
}

// Today a second file is born under the old name.
func TestEvents_AnOpenFileIsSavedUnderItsNewName(t *testing.T) {
	for _, c := range []struct{ name, from, to, file, now string }{
		{"renamed", "a/plan.txt", "a/final.txt", "a/plan.txt", "a/final.txt"},
		{"moved", "a/plan.txt", "b/final.txt", "a/plan.txt", "b/final.txt"},
		{"its folder renamed", "a", "c", "a/plan.txt", "c/plan.txt"},
		{"its folder moved", "a", "b/a", "a/plan.txt", "b/a/plan.txt"},
	} {
		for _, live := range []bool{true, false} {
			name := c.name
			if !live {
				if c.name == "moved" || c.name == "its folder moved" {
					continue // nothing but an event says which folder to look in
				}
				name += ", nobody said so"
			}
			t.Run(name, func(t *testing.T) {
				r := newObjectRig(t)
				r.save("a/plan.txt", v1)
				r.save("b/other.txt", v1)
				var said told
				f := r.fs(func(c *Config) { c.AttrTTL = long; said.to(c) })
				if live {
					r.follows(f)
				}
				for _, d := range []string{"/", "/a", "/b"} {
					if _, err := f.ReadDir(bg, d); err != nil {
						t.Fatal(err)
					}
				}
				h := open(t, f, "/a/plan.txt", os.O_RDWR)
				if got := reads(t, h); got != v1 {
					t.Fatalf("read %q", got)
				}
				r.renames(c.from, c.to)
				if live {
					eventually(t, "the open file to have its new name", func() bool { return h.c.at() == "/"+c.now })
				}
				if got := reads(t, h); got != v1 {
					t.Errorf("the open file reads %q after the rename", got)
				}
				write(t, h, v2, 0)
				if err := h.Close(bg); err != nil {
					t.Fatalf("close: %v", err)
				}
				if n := r.names(); !slices.Equal(n, []string{"b/other.txt", c.now}) && !slices.Equal(n, []string{c.now, "b/other.txt"}) {
					t.Fatalf("on the server: %v", n)
				}
				if got := r.onServer(c.now); !strings.HasPrefix(got, v2) {
					t.Errorf("on the server: %q", got)
				}
				if all := said.all(); len(all) > 0 {
					t.Errorf("somebody was told %q", all)
				}
			})
		}
	}
}

// A program that keeps a backup renames the document away and writes it anew:
// the document is under its name again before anybody goes after it.
func TestEvents_ABackupIsNotTheDocument(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", v1)
	f := r.fs(func(c *Config) { c.AttrTTL = long })
	f.events.settles = time.Second
	r.follows(f)
	if _, err := f.ReadDir(bg, "/"); err != nil {
		t.Fatal(err)
	}
	h := open(t, f, "/plan.txt", os.O_RDWR)
	defer h.Close(bg)
	r.renames("plan.txt", "plan copy.txt")
	time.Sleep(300 * time.Millisecond)
	r.save("plan.txt", v2)
	time.Sleep(3 * time.Second)
	if p := h.c.at(); p != "/plan.txt" {
		t.Errorf("the open file is saved as %s", p)
	}
	r.renames("plan.txt", "plan.txt~")
	time.Sleep(3 * time.Second)
	if p := h.c.at(); p != "/plan.txt" {
		t.Errorf("the open file is saved as %s", p)
	}
}

func TestEvents_ANewerVersionOfAnOpenFile(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	r.save("notes.txt", v1)
	var said told
	f := r.fs(func(c *Config) { c.AttrTTL = long; c.Lang = "tr"; said.to(c) })
	r.follows(f)

	h := open(t, f, "/plan.docx", os.O_RDONLY)
	if got := reads(t, h); got != v1 {
		t.Fatalf("read %q", got)
	}
	later()
	r.save("plan.docx", v2+v2)
	eventually(t, "word of the newer version", func() bool { return len(said.kinds(NoticeNewer)) == 1 })
	n := said.kinds(NoticeNewer)[0]
	if n.Path != "/plan.docx" || !slices.Equal(n.Actions, []NoticeAction{ActionOpenNew, ActionEditTogether}) ||
		!strings.Contains(n.Text, "daha yeni bir sürümü") {
		t.Errorf("told %+v", n)
	}
	if got := reads(t, h); got != v1 {
		t.Errorf("the open file reads %q", got)
	}
	fresh := open(t, f, "/plan.docx", os.O_RDONLY)
	if got := reads(t, fresh); got != v2+v2 {
		t.Errorf("a new open reads %q", got)
	}
	_, _ = fresh.Close(bg), h.Close(bg)

	w := open(t, f, "/notes.txt", os.O_RDWR)
	write(t, w, "mine", 0)
	later()
	r.save("notes.txt", v2)
	f.SavedBy("/notes.txt", "Ayşe")
	eventually(t, "word of the version that would be overwritten", func() bool { return len(said.kinds(NoticeNewerUnsaved)) == 1 })
	if n := said.kinds(NoticeNewerUnsaved)[0]; !slices.Equal(n.Actions, []NoticeAction{ActionOpenNew}) ||
		n.Person != "" && !strings.Contains(n.Text, "Ayşe") {
		t.Errorf("told %+v", n)
	}
	if err := w.Close(bg); Classify(err) != ErrStale {
		t.Errorf("close: %v", err)
	}
	if got := r.onServer("notes.txt"); got != v2 {
		t.Errorf("on the server: %q", got)
	}
	if len(said.kinds(NoticeNewer)) != 1 || len(said.kinds(NoticeNewerUnsaved)) != 1 {
		t.Errorf("told %q", said.all())
	}
}

// What is saved here is nobody's news here.
func TestEvents_OwnSavesAreNotAnnounced(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", v1)
	var said told
	f := r.fs(func(c *Config) { c.AttrTTL = long; said.to(c) })
	r.follows(f)
	if _, err := f.ReadDir(bg, "/"); err != nil {
		t.Fatal(err)
	}
	reader := open(t, f, "/plan.txt", os.O_RDONLY)
	defer reader.Close(bg)
	_ = reads(t, reader)
	for _, name := range []string{"/new.tmp", "/more.tmp"} {
		later()
		n, err := f.CreateFile(bg, name, os.O_RDWR)
		if err != nil {
			t.Fatal(err)
		}
		write(t, n, v2+name, 0)
		if err := n.Close(bg); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Stat(bg, "/plan.txt"); err != nil {
			t.Fatal(err)
		}
		if err := f.Rename(bg, name, "/plan.txt"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1500 * time.Millisecond)
	}
	if all := said.all(); len(all) > 0 {
		t.Errorf("told %q", all)
	}
}

// Without an event the files that stay open are asked about all the same: the
// file may be written to the storage past filex.
func TestEvents_AFileThatStaysOpenIsAskedAbout(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", v1)
	var said told
	f := r.fs(func(c *Config) { c.AttrTTL = long; said.to(c) })
	f.events.every = time.Second
	at := r.disk("plan.txt")
	r.follows(f)
	h := open(t, f, "/plan.txt", os.O_RDONLY)
	defer h.Close(bg)
	_ = reads(t, h)
	later()
	if err := os.WriteFile(at, r.e2e.Bytes(t, v2+v2), 0o600); err != nil {
		t.Fatal(err)
	}
	eventually(t, "word of it", func() bool { return len(said.kinds(NoticeNewer)) == 1 })
	time.Sleep(2500 * time.Millisecond)
	if n := said.kinds(NoticeNewer); len(n) != 1 {
		t.Errorf("told %d times", len(n))
	}
}

// After a connection that was down, the folders in which nothing happened are
// not listed again.
func TestEvents_AfterALostConnectionOnlyWhatChangedIsAsked(t *testing.T) {
	r := newRig(t)
	for _, n := range []string{"a/one.txt", "b/two.txt", "c/three.txt"} {
		r.save(n, v1)
	}
	f := r.fs(func(c *Config) { c.AttrTTL = long })
	var heard heardOf
	heard.on(f)
	r.follows(f)
	for _, d := range []string{"/a", "/b", "/c"} {
		if _, err := f.ReadDir(bg, d); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(time.Second)

	r.Down.Store(true)
	r.cut()
	r.Down.Store(false)
	var asked []string
	var mu sync.Mutex
	r.sees(func(req *http.Request) {
		if req.URL.Path == "/api/files/ws-ticket" {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, req.URL.Query().Get("action")+" "+req.URL.Query().Get("path"))
	})
	r.save("b/two.txt", v2+v2)
	r.connected(f)
	eventually(t, "word of the change", func() bool { return heard.has(Change{Kind: Modified, Path: "/b/two.txt"}) })
	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(asked, "index docs://"+r.e2e.At("b")) {
		t.Errorf("asked %q", asked)
	}
	for _, line := range asked {
		if line == "index docs://"+r.e2e.At("a") || line == "index docs://"+r.e2e.At("c") {
			t.Errorf("asked %q", asked)
		}
	}
}

func TestEvents_TheMountedFolderIsGone(t *testing.T) {
	r := newRig(t)
	r.save("proj/plan.txt", v1)
	var said told
	dir := t.TempDir()
	f := r.fs(func(c *Config) { c.Remote, c.UnsavedDir = "docs://proj", dir; said.to(c) })
	r.follows(f)
	h := open(t, f, "/plan.txt", os.O_RDWR)
	write(t, h, v2, 0)
	n, err := f.CreateFile(bg, "/new.txt", os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	write(t, n, v2, 0)
	r.renames("proj", "archive")
	if err := h.Close(bg); Classify(err) != ErrStale {
		t.Errorf("close: %v", err)
	}
	if err := n.Close(bg); Classify(err) != ErrStale {
		t.Errorf("close of the new file: %v", err)
	}
	if got := r.names(); !slices.Equal(got, []string{"archive/plan.txt"}) {
		t.Errorf("on the server: %v", got)
	}
	if got := r.onServer("archive/plan.txt"); got != v1 {
		t.Errorf("on the server: %q", got)
	}
	kept, _ := filepath.Glob(filepath.Join(dir, "2*"))
	if len(kept) != 2 {
		t.Errorf("kept here: %v", kept)
	}
	if g := said.kinds(NoticeRootGone); len(g) != 1 || !strings.Contains(g[0].Text, "docs://proj") {
		t.Errorf("told %q", said.all())
	}
}
