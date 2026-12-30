package mountsmb

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountfs/e2etest"
	"github.com/brf-tech/filex/backend/internal/mountfs/mounttest"
)

// slowLine is a drive whose uploads end when the test lets them, on a system
// that waits for no answer longer than soon.
type slowLine struct {
	*mounttest.Rig
	disk
	s    *served
	told mounttest.Told
	let  chan struct{} // one upload each
	// quickly is an upload that waits for nothing: another computer's.
	quickly atomic.Bool
	unsaved string
}

const soon = 100 * time.Millisecond

// doc is on the server already, and read here: as "one".
func newSlowLine(t *testing.T, doc string) *slowLine {
	l := &slowLine{Rig: mounttest.NewRig(t, true), let: make(chan struct{}, 100)}
	l.Save(doc, "one")
	fs := l.FS(func(c *mountfs.Config) { l.told.To(c); l.unsaved = c.UnsavedDir })
	l.s = start(t, fs, "docs")
	l.s.drive.patience, l.s.drive.defers = soon, true
	l.disk = diskOf(t, l.s)
	l.holds(doc, "one")
	l.Hook(func(_ http.ResponseWriter, req *http.Request) bool {
		if uploads(req) && !l.quickly.Load() {
			<-l.let
		}
		return false
	})
	return l
}

func uploads(req *http.Request) bool {
	return req.Method == http.MethodPut || req.URL.Query().Get("action") == "upload"
}

// quick fails when do takes as long as macOS does not wait.
func (l *slowLine) quick(what string, do func() error) {
	l.Rig.T.Helper()
	begun := time.Now()
	if err := do(); err != nil {
		l.Rig.T.Fatalf("%s: %v", what, err)
	}
	if took := time.Since(begun); took > 20*soon {
		l.Rig.T.Errorf("%s took %s", what, took)
	}
}

// holds checks what the drive shows.
func (l *slowLine) holds(name, want string) {
	l.Rig.T.Helper()
	if b, err := l.disk.Read(name); err != nil || string(b) != want {
		l.Rig.T.Errorf("the drive has %s as %q, %v", name, b, err)
	}
}

// saveAsWord saves as Word, PowerPoint and Excel do.
func (l *slowLine) saveAsWord(doc string, n int, content string) {
	l.Rig.T.Helper()
	tmp, aside := fmt.Sprintf("~WRD%04d.tmp", n), fmt.Sprintf("~WRL%04d.tmp", n)
	l.quick("write", func() error { return l.disk.Write(tmp, []byte(content)) })
	l.quick("move aside", func() error { return l.disk.Rename(doc, aside) })
	if _, err := l.disk.Read(doc); err == nil {
		l.Rig.T.Errorf("%s still has its name", doc)
	}
	l.quick("put in place", func() error { return l.disk.Rename(tmp, doc) })
	l.holds(doc, content)
	l.quick("delete", func() error { return l.disk.Remove(aside) })
	for _, gone := range []string{tmp, aside} {
		if _, err := l.disk.Read(gone); err == nil {
			l.Rig.T.Errorf("%s is still there", gone)
		}
	}
	l.holds(doc, content)
}

// A document too large for its line can be saved, and saved again before the
// first save has arrived. The server always has one under its name.
func TestASaveSlowerThanTheSystemWaits(t *testing.T) {
	l := newSlowLine(t, "report.docx")

	l.saveAsWord("report.docx", 1, "two, longer")
	if got := l.OnServer("report.docx"); got != "one" {
		t.Errorf("the server has %q while the upload runs", got)
	}
	l.saveAsWord("report.docx", 2, "three, longer still")
	if got := l.OnServer("report.docx"); got != "one" {
		t.Errorf("the server has %q while the uploads run", got)
	}
	mounttest.WaitFor(t, "each outlives the drive until it has arrived", func() bool { return len(l.safe()) == 2 })
	if said := l.told.All(); len(said) == 0 || !strings.Contains(said[0], "/report.docx is still being uploaded") {
		t.Errorf("the person was told %q", said)
	}

	l.let <- struct{}{}
	l.let <- struct{}{}
	l.Arrives("report.docx", "three, longer still")
	l.s.drive.work.Wait()
	if n := l.Names(); !slices.Equal(n, []string{"report.docx"}) {
		t.Errorf("the server has %q", n)
	}
	l.holds("report.docx", "three, longer still")
	if kept := l.copies(); len(kept) != 0 {
		t.Errorf("copies of what has arrived: %q", kept)
	}
	if safe := l.safe(); len(safe) != 0 {
		t.Errorf("records of what has arrived: %q", safe)
	}
	if left := l.s.drive.later.steps(); len(left) != 0 {
		t.Errorf("left to do: %v", left)
	}

	// And the next one, when the line is quick again
	close(l.let)
	l.saveAsWord("report.docx", 3, "four")
	l.Arrives("report.docx", "four")
}

// LibreOffice and most editors rename the new file over the document.
func TestASaveOverTheDocumentSlowerThanTheSystemWaits(t *testing.T) {
	l := newSlowLine(t, "notes.odt")
	for i, content := range []string{"two, longer", "three, longer still"} {
		tmp := fmt.Sprintf("lu%d.tmp", i)
		l.quick("write", func() error { return l.disk.Write(tmp, []byte(content)) })
		l.quick("rename", func() error { return l.disk.Rename(tmp, "notes.odt") })
		l.holds("notes.odt", content)
	}
	if got := l.OnServer("notes.odt"); got != "one" {
		t.Errorf("the server has %q while the uploads run", got)
	}
	close(l.let)
	l.Arrives("notes.odt", "three, longer still")
	l.s.drive.work.Wait()
	if n := l.Names(); !slices.Equal(n, []string{"notes.odt"}) {
		t.Errorf("the server has %q", n)
	}
}

// What did not arrive is kept, and the document on the server is as it was.
func TestASlowSaveThatFails(t *testing.T) {
	l := newSlowLine(t, "report.docx")
	fail, moved := make(chan struct{}), false
	l.Hook(func(w http.ResponseWriter, req *http.Request) bool {
		if uploads(req) {
			<-fail
			http.Error(w, `{"error":"no"}`, http.StatusForbidden)
			return true
		}
		moved = moved || req.URL.Query().Get("action") == "rename"
		return false
	})
	l.saveAsWord("report.docx", 1, "two, longer")
	close(fail)
	l.s.drive.work.Wait()
	if moved {
		t.Error("the document left its name for one that is not there")
	}
	if n := l.Names(); !slices.Equal(n, []string{"report.docx"}) || l.OnServer("report.docx") != "one" {
		t.Errorf("the server has %q", n)
	}
	l.holds("report.docx", "one")
	if kept := l.copies(); len(kept) != 1 || !e2etest.HidesNames() && !strings.HasSuffix(kept[0], " report.docx") {
		t.Errorf("kept: %q", kept)
	}
	said := strings.Join(l.told.All(), "\n")
	if !strings.Contains(said, "/report.docx did not take its place") || !strings.Contains(said, "/report.docx could not be saved") {
		t.Errorf("the person was told %q", said)
	}
}

// The drive waits for them when it is disconnected.
func TestASlowSaveOutlastsTheDrive(t *testing.T) {
	l := newSlowLine(t, "report.docx")
	l.saveAsWord("report.docx", 1, "two, longer")
	stopped := make(chan struct{})
	go func() { l.s.stop(); close(stopped) }()
	select {
	case <-stopped:
		t.Error("the drive ended before the upload")
	case <-time.After(2 * soon):
	}
	close(l.let)
	<-stopped
	if got := l.OnServer("report.docx"); got != "two, longer" {
		t.Errorf("the server has %q", got)
	}
}

// Windows and Linux wait as long as it takes, and get the answer.
func TestOtherSystemsWaitForTheUpload(t *testing.T) {
	l := newSlowLine(t, "report.docx")
	l.s.drive.defers = false
	if err := l.disk.Write("~WRD0001.tmp", []byte("two, longer")); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(10*soon, func() { close(l.let) })
	begun := time.Now()
	if err := l.disk.Rename("report.docx", "~WRL0001.tmp"); err != nil {
		t.Fatal(err)
	}
	if time.Since(begun) < 5*soon || len(l.s.drive.later.steps()) != 0 {
		t.Error("it did not wait")
	}
	if n := l.Names(); !slices.Contains(n, "~WRL0001.tmp") {
		t.Errorf("the server has %q", n)
	}
}

func TestStepsNames(t *testing.T) {
	q := steps{{"doc", "bak"}, {"tmp", "doc"}, {"bak", ""}, {"a", "b/c"}}
	for _, c := range []struct {
		real, shown string // "": none
	}{
		{"doc", ""}, {"tmp", "doc"}, {"other", "other"}, {"a", "b/c"}, {"a/x/y", "b/c/x/y"}, {"docs", "docs"}, {"b/d", "b/d"},
	} {
		if got, _ := q.shown(c.real); got != c.shown {
			t.Errorf("%s is shown as %q", c.real, got)
		}
		if c.shown == "" {
			continue
		}
		if got, _ := q.real(c.shown); got != c.real {
			t.Errorf("%s is %q", c.shown, got)
		}
	}
	for _, none := range []string{"bak", "tmp", "a", "a/x"} {
		if at, ok := q.real(none); ok {
			t.Errorf("%s is %s", none, at)
		}
	}
	if !q.touches("b") || !q.touches("doc") || q.touches("other") {
		t.Error("touches")
	}
}

// copies is what lies in the folder for what was not saved.
// safe are the files on their way that are whole on this computer's disk.
func (l *slowLine) safe() []string {
	all, _ := filepath.Glob(filepath.Join(l.unsaved, ".uploading", "*", "*.ready"))
	return all
}

func (l *slowLine) copies() (out []string) {
	all, _ := os.ReadDir(l.unsaved)
	for _, e := range all {
		if !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	return out
}

// Somebody else saves the document while the new version is on its way: theirs
// is kept beside it, as after a save that was quick.
func TestASlowSaveKeepsAnotherComputers(t *testing.T) {
	saves := map[string]func(l *slowLine){
		"as Word": func(l *slowLine) { l.saveAsWord("report.docx", 1, "mine") },
		"as Word, twice": func(l *slowLine) {
			l.saveAsWord("report.docx", 1, "mine, an earlier one")
			l.saveAsWord("report.docx", 2, "mine")
		},
		"over it": func(l *slowLine) {
			l.quick("write", func() error { return l.disk.Write("lu1.tmp", []byte("mine")) })
			l.quick("rename", func() error { return l.disk.Rename("lu1.tmp", "report.docx") })
		},
	}
	for name, save := range saves {
		t.Run(name, func(t *testing.T) {
			l := newSlowLine(t, "report.docx")
			save(l)
			l.quickly.Store(true)
			l.Save("report.docx", "somebody else's")
			l.holds("report.docx", "mine")
			close(l.let)
			l.s.drive.work.Wait()
			if got := l.OnServer("report.docx"); got != "mine" {
				t.Errorf("the server has %q", got)
			}
			var beside []string
			for _, n := range l.Names() {
				if n != "report.docx" {
					beside = append(beside, n)
				}
			}
			if len(beside) != 1 || !strings.HasPrefix(beside[0], "report (conflict ") || l.OnServer(beside[0]) != "somebody else's" {
				t.Errorf("beside it: %q", beside)
			}
			if said := strings.Join(l.told.All(), "\n"); !strings.Contains(said, "Both are kept") {
				t.Errorf("the person was told %q", said)
			}
		})
	}
}

const killedDir = "FILEX_KILLED_MOUNT_DIR"

// A process that is killed, or a computer that loses its power, while a save is
// on its way: the next mount says where it is.
func TestASlowSaveOutlivesAKill(t *testing.T) {
	const secret = "the sentence of the report nobody else may read"
	if dir := os.Getenv(killedDir); dir != "" { // the mount that is killed
		l := &slowLine{Rig: mounttest.NewRig(t, true)}
		l.Save("report.docx", "one")
		fs := l.FS(func(c *mountfs.Config) {
			c.UnsavedDir, c.SpoolDir = filepath.Join(dir, "unsaved"), filepath.Join(dir, "spool")
		})
		l.s = start(t, fs, "docs")
		l.s.drive.patience, l.s.drive.defers = soon, true
		l.disk = diskOf(t, l.s)
		l.holds("report.docx", "one")
		l.Hook(func(_ http.ResponseWriter, req *http.Request) bool {
			if uploads(req) {
				select {}
			}
			return false
		})
		l.saveAsWord("report.docx", 1, secret)
		mounttest.WaitFor(t, "the copy by the document's name", func() bool {
			notes, _ := filepath.Glob(filepath.Join(dir, "unsaved", ".uploading", "*", "*.json"))
			whole, _ := filepath.Glob(filepath.Join(dir, "unsaved", ".uploading", "*", "*.ready"))
			if len(notes) != 1 || len(whole) != 1 {
				return false
			}
			b, _ := os.ReadFile(notes[0])
			return e2etest.HidesNames() || strings.Contains(string(b), "report.docx")
		})
		fmt.Println("saved")
		select {}
	}

	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "spool"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestASlowSaveOutlivesAKill$", "-test.timeout=1m")
	cmd.Env = append(os.Environ(), killedDir+"="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	saved, all := false, ""
	for lines := bufio.NewScanner(out); !saved && lines.Scan(); {
		saved = lines.Text() == "saved"
		all += lines.Text() + "\n"
	}
	var fs *mountfs.FS
	next := func() []string {
		var told mounttest.Told
		fs = mounttest.NewRig(t, false).FS(func(c *mountfs.Config) { told.To(c); c.UnsavedDir = filepath.Join(dir, "unsaved") })
		fs.TellLeft(context.Background())
		return told.All()
	}
	if said := next(); saved && len(said) != 0 {
		t.Errorf("told of a mount that is alive: %q", said)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if !saved {
		t.Fatalf("it did not get as far:\n%s", all)
	}

	said := next()
	if len(said) != 1 || !strings.Contains(said[0], "did not reach the server") || (!e2etest.HidesNames() && !strings.Contains(said[0], "/report.docx")) {
		t.Fatalf("the person was told %q", said)
	}
	if again := next(); len(again) != 1 {
		t.Errorf("nobody has decided about it, and the next mount says %q", again)
	}
	readable := 0
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), secret) {
				readable++
			}
			if e2etest.HidesNames() && strings.Contains(p, "report") {
				t.Errorf("the name is on the disk: %s", p)
			}
		}
		return nil
	})
	if e2etest.On() && readable > 0 {
		t.Error("what was written to an encrypted folder is on the disk, readable")
	}
	if !e2etest.On() && readable == 0 {
		t.Error("what was written is gone")
	}
	left := fs.Left(context.Background(), false)
	if len(left) != 1 || left[0].Unfinished {
		t.Fatalf("left: %+v", left)
	}
	if _, err := fs.Recover(context.Background(), mountfs.Recovery{ID: left[0].ID, Action: mountfs.RecoverDiscard}); err != nil {
		t.Fatal(err)
	}
	if again := next(); len(again) != 0 {
		t.Errorf("told of what was thrown away: %q", again)
	}
}
