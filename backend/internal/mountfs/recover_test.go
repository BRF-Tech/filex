package mountfs

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/brf-tech/filex/backend/internal/mountfs/e2etest"
	"github.com/brf-tech/filex/backend/internal/mountfs/mountrig"
	"github.com/brf-tech/filex/backend/internal/unsaved"
)

// dies is the end of f's process as the disk sees it.
func dies(f *FS) {
	f.homeMu.Lock()
	defer f.homeMu.Unlock()
	if f.homeDir != nil {
		f.homeDir.Close()
		f.homeDir = nil
	}
}

// refuses has every upload fail until the function it answers is called.
func (r *rig) refuses() (stop func()) {
	r.sees(func(req *http.Request) {
		if isUpload(req) {
			panic(http.ErrAbortHandler)
		}
	})
	return func() { r.sees(nil) }
}

// crashed is a computer whose mount ended while content was being uploaded to
// name, and the file system of its next one.
func (r *rig) crashed(name, content string, change func(*Config)) (next *FS, said *told) {
	r.t.Helper()
	said = &told{}
	home, spool := r.t.TempDir(), r.t.TempDir()
	same := func(c *Config) {
		c.UnsavedDir, c.SpoolDir, c.Server, c.Account, c.AccountName = home, spool, r.url, "1", "ayse"
		if change != nil {
			change(c)
		}
	}
	f := r.fs(same)
	var h *File
	if _, err := f.Stat(bg, "/"+name); err == nil {
		h = open(r.t, f, name, os.O_RDWR)
	} else if h, err = f.CreateFile(bg, "/"+name, os.O_RDWR); err != nil {
		r.t.Fatal(err)
	}
	if err := h.Truncate(bg, 0); err != nil {
		r.t.Fatal(err)
	}
	write(r.t, h, content, 0)
	stop := r.refuses()
	if err := h.Save(bg); err == nil {
		r.t.Fatal("the save went through")
	}
	stop()
	dies(f)
	return r.fs(func(c *Config) { same(c); said.to(c) }), said
}

func (r *rig) left(f *FS, problem LeftProblem) LeftFile {
	r.t.Helper()
	list := f.Left(bg, true)
	if len(list) != 1 || list[0].Problem != problem {
		r.t.Fatalf("left: %+v, want one with the problem %q", list, problem)
	}
	return list[0]
}

func (r *rig) refusedWith(code string, f *FS, rec Recovery) {
	r.t.Helper()
	_, err := f.Recover(bg, rec)
	var no *RecoverError
	if !errors.As(err, &no) || no.Code != code {
		r.t.Errorf("%s: %v, want %s", rec.Action, err, code)
	}
}

func recovers(t *testing.T, f *FS, rec Recovery) Recovered {
	t.Helper()
	done, err := f.Recover(bg, rec)
	if err != nil {
		t.Fatalf("%s: %v", rec.Action, err)
	}
	if list := f.Left(bg, true); len(list) != 0 {
		t.Errorf("still left: %+v", list)
	}
	return done
}

func TestRecover_Upload(t *testing.T) {
	for _, name := range []string{"plan.txt", "new.txt"} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.save("plan.txt", v1)
			f, said := r.crashed(name, v2, nil)
			f.TellLeft(bg)
			if all := said.kinds(NoticeLeft); len(all) != 1 || !strings.Contains(all[0].Text, "/"+name) || !slices.Contains(all[0].Actions, ActionRecover) {
				t.Errorf("the person was told %+v", said.whole)
			}
			if name == "plan.txt" {
				same(t, "nothing is uploaded by itself", r.onServer("plan.txt"), v1)
			}
			l := r.left(f, "")
			if l.Path != "/"+name || l.Account != "ayse" || l.Server != r.url || l.Size != int64(len(v2)) || l.Unfinished {
				t.Errorf("left: %+v", l)
			}
			done := recovers(t, f, Recovery{ID: l.ID, Action: RecoverUpload})
			if done.Already || !strings.HasSuffix(done.Remote, "/"+name) {
				t.Errorf("done: %+v", done)
			}
			same(t, "on the server", r.onServer(name), v2)
			same(t, "in the mount", read(t, f, name), v2)
		})
	}
}

// ⚠ The point of all of it: somebody else's newer version is never replaced.
func TestRecover_TheServerHasANewerOne(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", v1)
	f, _ := r.crashed("plan.txt", v2, nil)
	r.save("plan.txt", v3)
	l := r.left(f, ProblemChanged)
	if slices.Contains(l.Actions, RecoverUpload) {
		t.Errorf("an upload is offered: %v", l.Actions)
	}
	r.refusedWith(string(ProblemChanged), f, Recovery{ID: l.ID, Action: RecoverUpload})
	same(t, "on the server", r.onServer("plan.txt"), v3)
	recovers(t, f, Recovery{ID: l.ID, Action: RecoverCopy})
	same(t, "on the server", r.onServer("plan.txt"), v3)
	same(t, "beside it", r.onServer(beside(t, r, "plan.txt")), v2)
}

// The upload had arrived, and only its answer was lost: nobody is asked.
func TestRecover_TheServerHasIt(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", v1)
	f, said := r.crashed("plan.txt", v2, nil)
	r.save("plan.txt", v2)
	f.TellLeft(bg)
	if len(said.all()) != 0 || len(f.Left(bg, false)) != 0 {
		t.Errorf("told %q", said.all())
	}
}

func TestRecover_SaveAndDiscard(t *testing.T) {
	r := newRig(t)
	f, _ := r.crashed("plan.txt", v2, nil)
	l := r.left(f, "")
	dir := t.TempDir()
	taken := filepath.Join(dir, "plan.txt")
	if err := os.WriteFile(taken, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := Recovery{ID: l.ID, Action: RecoverSave, To: dir, Readable: true}
	r.refusedWith(RecoverExists, f, rec)
	b, _ := os.ReadFile(taken)
	same(t, "what was there", string(b), "mine")
	if e2etest.On() {
		plainly := rec
		plainly.Readable = false
		r.refusedWith(RecoverPlainly, f, plainly)
	}
	rec.To = filepath.Join(dir, "saved.txt")
	if done := recovers(t, f, rec); done.File != rec.To {
		t.Errorf("done: %+v", done)
	}
	b, _ = os.ReadFile(rec.To)
	same(t, "saved", string(b), v2)

	f, _ = r.crashed("other.txt", v2, nil)
	recovers(t, f, Recovery{ID: f.Left(bg, false)[0].ID, Action: RecoverDiscard})
	r.refusedWith(RecoverNone, f, Recovery{ID: l.ID, Action: RecoverDiscard})
	if n := r.names(); len(n) != 0 {
		t.Errorf("on the server: %v", n)
	}
}

// Another account of this computer may take the file, and not send it as its own.
func TestRecover_AnotherAccounts(t *testing.T) {
	r := newRig(t)
	e2etest.Skip(t, "its folder is locked for the other one")
	home := ""
	f, _ := r.crashed("plan.txt", v2, func(c *Config) { home = c.UnsavedDir })
	_ = f
	var said told
	other := r.fs(func(c *Config) { c.UnsavedDir, c.Server, c.Account = home, r.url, "2"; said.to(c) })
	other.TellLeft(bg)
	if len(said.all()) != 0 {
		t.Errorf("told %q", said.all())
	}
	l := r.left(other, ProblemAccount)
	r.refusedWith(string(ProblemAccount), other, Recovery{ID: l.ID, Action: RecoverUpload})
	recovers(t, other, Recovery{ID: l.ID, Action: RecoverSave, To: filepath.Join(t.TempDir(), "a")})
}

// A file whose program had not saved it is half a file, for all anybody knows.
func TestRecover_Unfinished(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", v1)
	home := t.TempDir()
	f := r.fs(func(c *Config) { c.UnsavedDir = home })
	h := open(t, f, "plan.txt", os.O_RDWR)
	write(t, h, v2[:10], 0)
	dies(f)
	var said told
	f = r.fs(func(c *Config) { c.UnsavedDir = home; said.to(c) })
	if e2etest.On() {
		// What it could be read with was in the memory of the process.
		f.TellLeft(bg)
		if all := said.kinds(NoticeLeft); len(all) != 1 || len(all[0].Actions) != 0 {
			t.Errorf("told %+v", all)
		}
		if list := f.Left(bg, true); len(list) != 0 {
			t.Errorf("left: %+v", list)
		}
		return
	}
	l := r.left(f, ProblemUnfinished)
	r.refusedWith(string(ProblemUnfinished), f, Recovery{ID: l.ID, Action: RecoverUpload})
	recovers(t, f, Recovery{ID: l.ID, Action: RecoverCopy})
	same(t, "on the server", r.onServer("plan.txt"), v1)
}

// What could not be saved while the mount went on is there to be decided about
// at once, and the copy goes with the decision.
func TestRecover_WhatWasKept(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", v1)
	var said told
	home := ""
	f := r.fs(func(c *Config) { said.to(c); home = c.UnsavedDir })
	h := open(t, f, "plan.txt", os.O_RDWR)
	write(t, h, v2, 0)
	stop := r.refuses()
	if err := h.Close(bg); err == nil {
		t.Fatal("close said it was saved")
	}
	stop()
	if all := said.kinds(NoticeKept); len(all) != 1 || all[0].Path != "/plan.txt" || !slices.Contains(all[0].Actions, ActionRecover) {
		t.Errorf("told %+v", said.whole)
	}
	l := r.left(f, "")
	if l.File == "" || l.Reason == "" || filepath.Dir(l.File) != home {
		t.Errorf("left: %+v", l)
	}
	recovers(t, f, Recovery{ID: l.ID, Action: RecoverUpload})
	same(t, "on the server", r.onServer("plan.txt"), v2)
	if _, err := os.Stat(l.File); !os.IsNotExist(err) {
		t.Errorf("the copy: %v", err)
	}
}

// The record is there with the first byte, goes by the name the file has, and
// goes when the server has the file or somebody deletes it.
func TestJournal(t *testing.T) {
	r := newRig(t)
	home := t.TempDir()
	f := r.fs(func(c *Config) { c.UnsavedDir = home })
	records := func() []string {
		all, _ := filepath.Glob(filepath.Join(home, ".uploading", "*", "*.json"))
		return all
	}
	h := create(t, f, "new.txt", v1)
	if n := records(); len(n) != 1 {
		t.Fatalf("records after the first write: %v", n)
	}
	says := func(name string) bool {
		b, _ := os.ReadFile(records()[0])
		return strings.Contains(string(b), name)
	}
	if !e2etest.HidesNames() && !says("new.txt") {
		t.Error("the record does not say which file it is")
	}
	if e2etest.HidesNames() && says("new.txt") {
		t.Error("the record says a name that is encrypted on the server")
	}
	if err := h.Save(bg); err != nil {
		t.Fatal(err)
	}
	if n := records(); len(n) != 0 {
		t.Errorf("records of a file the server has: %v", n)
	}
	write(t, h, v2, 0)
	if _, err := f.ReadDir(bg, "/"); err != nil { // which file on the server it is
		t.Fatal(err)
	}
	r.follows(f)
	r.renames("new.txt", "plan.txt") // by somebody else, while it is open here
	mountrig.WaitFor(t, "the record goes by the new name", func() bool {
		u := f.Uploads()
		return len(u) == 1 && u[0].Path == "/plan.txt" && len(records()) == 1 && (e2etest.HidesNames() || says("plan.txt"))
	})
	if u := f.Uploads(); len(u) != 1 || u[0].Path != "/plan.txt" || u[0].State != UploadOpen || u[0].Size != int64(len(v2)) {
		t.Errorf("uploads: %+v", u)
	}
	if err := f.Remove(bg, "/plan.txt"); err != nil {
		t.Fatal(err)
	}
	if n := records(); len(n) != 0 {
		t.Errorf("records of a deleted file: %v", n)
	}
	_ = h.Close(bg)
	if u := f.Uploads(); len(u) != 0 {
		t.Errorf("uploads: %+v", u)
	}
	f.Shut()
	if _, err := os.Stat(filepath.Join(home, ".uploading")); !os.IsNotExist(err) {
		t.Errorf("the mount left its folder: %v", err)
	}
}

// An empty file is written down as well before it is sent: a crash then would
// lose it like any other.
func TestJournal_EmptyFile(t *testing.T) {
	r := newRig(t)
	home := t.TempDir()
	f := r.fs(func(c *Config) { c.UnsavedDir = home })
	var ready []string
	r.sees(func(req *http.Request) {
		if isUpload(req) {
			ready, _ = filepath.Glob(filepath.Join(home, ".uploading", "*", "*.ready"))
		}
	})
	h, err := f.CreateFile(bg, "/empty.txt", os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Close(bg); err != nil {
		t.Fatal(err)
	}
	r.sees(nil)
	if len(ready) != 1 {
		t.Errorf("written down while it was sent: %v", ready)
	}
	same(t, "on the server", r.onServer("empty.txt"), "")
	if list := f.Left(bg, true); len(list) != 0 {
		t.Errorf("left: %+v", list)
	}
}

// The app asks for the list again and again while files are being saved. Every
// one of them arrives, and none is kept as a copy.
func TestLeft_AskedWhileFilesAreSaved(t *testing.T) {
	r := newRig(t)
	home := t.TempDir()
	said := &told{}
	f := r.fs(func(c *Config) { c.UnsavedDir = home; said.to(c) })
	other := r.fs(func(c *Config) { c.UnsavedDir = home })
	stop := make(chan struct{})
	var asking sync.WaitGroup
	for _, one := range []*FS{f, f, other} {
		asking.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					one.Left(bg, false)
				}
			}
		})
	}
	for n := range 60 {
		name := fmt.Sprintf("many-%d.txt", n)
		h, err := f.CreateFile(bg, "/"+name, os.O_RDWR)
		if err != nil {
			t.Fatal(err)
		}
		write(t, h, name+v2, 0)
		if err := h.Close(bg); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		same(t, name, r.onServer(name), name+v2)
	}
	close(stop)
	asking.Wait()
	if len(said.whole) != 0 {
		t.Errorf("the person was told %+v", said.whole)
	}
}

// Where a file is on its way, and that a running mount's files are nobody
// else's to decide about.
func TestUploads(t *testing.T) {
	r := newRig(t)
	home := ""
	f := r.fs(func(c *Config) { home = c.UnsavedDir })
	h := create(t, f, "big.bin", strings.Repeat("0123456789abcdef", 1<<15))
	let, there := make(chan struct{}), make(chan struct{})
	r.sees(func(req *http.Request) {
		if isUpload(req) {
			close(there)
			<-let
		}
	})
	closed := make(chan error, 1)
	go func() { closed <- h.Close(bg) }()
	<-there
	u := f.Uploads()
	if len(u) != 1 || u[0].State != UploadGoing || u[0].Size != 1<<19 {
		t.Errorf("uploads: %+v", u)
	}
	h.KeepMeanwhile()
	if whole, _ := filepath.Glob(filepath.Join(home, ".uploading", "*", "*.ready")); len(whole) != 1 {
		t.Errorf("on the disk: %v", whole)
	}
	if left := unsaved.Left(home); len(left) != 0 {
		t.Errorf("left by a mount that runs: %+v", left)
	}
	close(let)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if u := f.Uploads(); len(u) != 0 {
		t.Errorf("uploads: %+v", u)
	}
}

// Nothing of an encrypted folder is readable on this computer after a crash,
// and without its key nothing can be done with it but to delete it.
func TestRecover_Sealed(t *testing.T) {
	r := newRig(t)
	u := r.encrypted()
	home, spool := "", ""
	f, _ := r.crashed("secret/plan.txt", strings.Repeat(secretSentence, 500), func(c *Config) { u.in(c); home, spool = c.UnsavedDir, c.SpoolDir })
	if found := readable(t, home, spool); len(found) > 0 {
		t.Errorf("readable on this computer: %v", found)
	}
	locked := r.fs(func(c *Config) { c.UnsavedDir, c.Server = home, r.url })
	l := r.left(locked, ProblemLocked)
	if l.Folder != "docs://secret" {
		t.Errorf("left: %+v", l)
	}
	for _, a := range []RecoverAction{RecoverUpload, RecoverCopy, RecoverSave} {
		r.refusedWith(string(ProblemLocked), locked, Recovery{ID: l.ID, Action: a, To: t.TempDir(), Readable: true})
	}
	r.left(f, "")
	r.refusedWith(RecoverPlainly, f, Recovery{ID: l.ID, Action: RecoverSave, To: t.TempDir()})
	recovers(t, f, Recovery{ID: l.ID, Action: RecoverUpload})
	stored := r.onServer("secret/plan.txt")
	if strings.Contains(stored, secretSentence) {
		t.Error("the server holds the text readable")
	}
	same(t, "on the server", u.opens(t, stored), strings.Repeat(secretSentence, 500))
	if found := readable(t, home, spool); len(found) > 0 {
		t.Errorf("readable on this computer: %v", found)
	}
}
