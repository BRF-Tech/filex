package davlock_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/webdav"

	"github.com/brf-tech/filex/backend/internal/davlock"
	"github.com/brf-tech/filex/backend/internal/filelock"
)

// The WebDAV server filex has, without a storage behind it: Handler over the
// library's own in-memory file system. /dav's tests (internal/dav
// lock_lifetime_test.go) say the same over real storages.

const lockBody = `<?xml version="1.0"?><lockinfo xmlns="DAV:"><lockscope><exclusive/></lockscope><locktype><write/></locktype><owner>alice</owner></lockinfo>`

type client struct {
	t *testing.T
	h *davlock.Handler
}

func newClient(t *testing.T, fs webdav.FileSystem, table *filelock.Service) *client {
	t.Helper()
	return &client{t: t, h: &davlock.Handler{Prefix: "/dav", FileSystem: fs, Locks: davlock.New(table)}}
}

// count is how many locks the table has.
func count(t *testing.T, table *filelock.Service) int {
	t.Helper()
	on, err := table.Under(context.Background(), time.Now(), filelock.At(0, ""))
	if err != nil {
		t.Fatal(err)
	}
	return len(on)
}

func (c *client) do(method, path, body string, hdr ...string) *httptest.ResponseRecorder {
	c.t.Helper()
	r := httptest.NewRequest(method, "/dav"+path, strings.NewReader(body))
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	return w
}

func (c *client) want(status int, method, path, body string, hdr ...string) {
	c.t.Helper()
	if got := c.do(method, path, body, hdr...).Code; got != status {
		c.t.Fatalf("%s %s = %d, want %d", method, path, got, status)
	}
}

// lock answers the If header that presents the lock it took.
func (c *client) lock(path string) string {
	c.t.Helper()
	w := c.do("LOCK", path, lockBody, "Timeout", "Second-3600")
	if w.Code >= 300 {
		c.t.Fatalf("LOCK %s = %d", path, w.Code)
	}
	return "(" + w.Header().Get("Lock-Token") + ")"
}

// Windows' save window, and the save after it (GitHub #194).
func TestADeleteEndsTheLockOnWhatItDeleted(t *testing.T) {
	table := filelock.NewMemory()
	c := newClient(t, webdav.NewMemFS(), table)
	c.want(http.StatusCreated, http.MethodPut, "/new.txt", "")
	token := c.lock("/new.txt")
	c.want(http.StatusLocked, http.MethodDelete, "/new.txt", "")
	c.want(http.StatusNoContent, http.MethodDelete, "/new.txt", "", "If", token)
	if n := count(t, table); n != 0 {
		t.Fatalf("%d locks left after the DELETE, want none", n)
	}
	c.want(http.StatusCreated, http.MethodPut, "/new.txt", "saved")
}

func TestAMoveEndsTheLocksUnderWhatItMoved(t *testing.T) {
	table := filelock.NewMemory()
	c := newClient(t, webdav.NewMemFS(), table)
	c.want(http.StatusCreated, "MKCOL", "/a", "")
	c.want(http.StatusCreated, "MKCOL", "/ab", "")
	c.want(http.StatusCreated, http.MethodPut, "/a/1.txt", "x")
	c.want(http.StatusCreated, http.MethodPut, "/ab/2.txt", "x")
	c.lock("/a/1.txt")
	c.lock("/ab/2.txt")
	c.want(http.StatusCreated, "MOVE", "/a", "", "Destination", "/dav/b")
	if n := count(t, table); n != 1 {
		t.Fatalf("%d locks left after the MOVE, want the neighbour's alone", n)
	}
	c.want(http.StatusCreated, http.MethodPut, "/b/1.txt", "y")
	c.want(http.StatusLocked, http.MethodPut, "/ab/2.txt", "y")
}

// Windows' ReplaceFile: the program's new file is locked and renamed, with its
// own token, to a name nobody has locked.
func TestAFilesHolderMayRenameIt(t *testing.T) {
	table := filelock.NewMemory()
	c := newClient(t, webdav.NewMemFS(), table)
	c.want(http.StatusCreated, http.MethodPut, "/new.tmp", "new")
	token := c.lock("/new.tmp")
	c.want(http.StatusLocked, "MOVE", "/new.tmp", "", "Destination", "/dav/doc.txt")
	c.want(http.StatusCreated, "MOVE", "/new.tmp", "", "Destination", "/dav/doc.txt", "If", token)
	if n := count(t, table); n != 0 {
		t.Fatalf("%d locks left after the MOVE, want none", n)
	}
	if got := c.do(http.MethodGet, "/doc.txt", "").Body.String(); got != "new" {
		t.Fatalf("the moved file holds %q", got)
	}
	c.want(http.StatusCreated, http.MethodPut, "/new.tmp", "the next save")
	c.want(http.StatusCreated, http.MethodPut, "/doc.txt", "anybody")
}

// The holder of one file's lock has no say over another's: not over the name
// it renames its file to, and not over the file it renames.
func TestALockOpensNothingBesidesItsOwnFile(t *testing.T) {
	table := filelock.NewMemory()
	c := newClient(t, webdav.NewMemFS(), table)
	for _, n := range []string{"/mine.txt", "/theirs.txt"} {
		c.want(http.StatusCreated, http.MethodPut, n, n)
	}
	mine := c.lock("/mine.txt")
	c.lock("/theirs.txt")
	c.want(http.StatusPreconditionFailed, "MOVE", "/mine.txt", "", "Destination", "/dav/theirs.txt", "If", mine)
	c.want(http.StatusPreconditionFailed, "MOVE", "/theirs.txt", "", "Destination", "/dav/taken.txt", "If", mine)
	c.want(http.StatusPreconditionFailed, "MOVE", "/theirs.txt", "", "Destination", "/dav/taken.txt", "If", "<http://example.com/dav/mine.txt> "+mine)
	if n := count(t, table); n != 2 {
		t.Fatalf("%d locks left, want both", n)
	}
}

// brokenFS fails where it is told to, after doing half of it.
type brokenFS struct {
	webdav.FileSystem
	remove func(ctx context.Context, name string) error
	rename func(ctx context.Context, a, b string) error
	stat   func(ctx context.Context, name string) (os.FileInfo, error)
}

func (b *brokenFS) RemoveAll(ctx context.Context, name string) error {
	if b.remove != nil {
		return b.remove(ctx, name)
	}
	return b.FileSystem.RemoveAll(ctx, name)
}

func (b *brokenFS) Rename(ctx context.Context, x, y string) error {
	if b.rename != nil {
		return b.rename(ctx, x, y)
	}
	return b.FileSystem.Rename(ctx, x, y)
}

func (b *brokenFS) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	if b.stat != nil {
		return b.stat(ctx, name)
	}
	return b.FileSystem.Stat(ctx, name)
}

// A DELETE that stopped half-way ends the locks of what went and of nothing
// else - and of nothing at all when the storage does not answer.
func TestADeleteThatFailedHalfWay(t *testing.T) {
	for _, silent := range []bool{false, true} {
		mem := webdav.NewMemFS()
		b := &brokenFS{FileSystem: mem}
		table := filelock.NewMemory()
		c := newClient(t, b, table)
		c.want(http.StatusCreated, "MKCOL", "/d", "")
		for _, n := range []string{"/d/gone.txt", "/d/there.txt"} {
			c.want(http.StatusCreated, http.MethodPut, n, "x")
			c.lock(n)
		}
		b.remove = func(ctx context.Context, _ string) error {
			if err := mem.RemoveAll(ctx, "/d/gone.txt"); err != nil {
				t.Error(err)
			}
			if silent {
				b.stat = func(context.Context, string) (os.FileInfo, error) { return nil, errors.New("no answer") }
			}
			return errors.New("the storage went away")
		}
		c.want(http.StatusMethodNotAllowed, http.MethodDelete, "/d", "")
		b.remove, b.stat = nil, nil
		want := http.StatusCreated
		if silent {
			want = http.StatusLocked
		}
		c.want(want, http.MethodPut, "/d/gone.txt", "y")
		c.want(http.StatusLocked, http.MethodPut, "/d/there.txt", "y")
	}
}

// A MOVE that failed leaves the source where it is, and its lock. The
// destination it had already cleared is gone, and so is that lock.
func TestAMoveThatFailedAfterClearingItsDestination(t *testing.T) {
	b := &brokenFS{FileSystem: webdav.NewMemFS()}
	table := filelock.NewMemory()
	c := newClient(t, b, table)
	for _, d := range []string{"/new", "/old"} {
		c.want(http.StatusCreated, "MKCOL", d, "")
		c.want(http.StatusCreated, http.MethodPut, d+"/f.txt", "x")
		c.lock(d + "/f.txt")
	}
	b.rename = func(context.Context, string, string) error { return errors.New("the storage went away") }
	c.want(http.StatusForbidden, "MOVE", "/new", "", "Destination", "/dav/old", "Overwrite", "T")
	b.rename = nil
	if n := count(t, table); n != 1 {
		t.Fatalf("%d locks left, want the source's alone", n)
	}
	c.want(http.StatusLocked, http.MethodPut, "/new/f.txt", "y")
}

// What the handler says about a name, not what the caller may see of it,
// decides: a file hidden from the caller keeps its lock.
func TestAFileTheCallerCannotSeeIsStillThere(t *testing.T) {
	mem := webdav.NewMemFS()
	b := &brokenFS{FileSystem: mem}
	table := filelock.NewMemory()
	c := newClient(t, b, table)
	c.want(http.StatusCreated, "MKCOL", "/d", "")
	c.want(http.StatusCreated, http.MethodPut, "/d/hidden.txt", "x")
	c.lock("/d/hidden.txt")
	c.h.Exists = func(ctx context.Context, name string) (bool, error) {
		_, err := mem.Stat(ctx, name)
		return err == nil, nil
	}
	b.stat = func(ctx context.Context, name string) (os.FileInfo, error) {
		if strings.Contains(name, "hidden") {
			return nil, os.ErrNotExist
		}
		return mem.Stat(ctx, name)
	}
	b.remove = func(context.Context, string) error { return os.ErrPermission }
	c.want(http.StatusMethodNotAllowed, http.MethodDelete, "/d", "")
	if n := count(t, table); n != 1 {
		t.Fatalf("%d locks left, want the hidden file's", n)
	}
}

// The hold of a request that presented no lock stops others while it runs and
// is never written down.
func TestARequestsOwnHoldIsNotWrittenDown(t *testing.T) {
	table := filelock.NewMemory()
	mem := webdav.NewMemFS()
	b := &brokenFS{FileSystem: mem}
	c := newClient(t, b, table)
	c.want(http.StatusCreated, http.MethodPut, "/a.txt", "x")
	asked := false
	b.remove = func(ctx context.Context, name string) error {
		asked = true
		c.want(http.StatusLocked, http.MethodPut, "/a.txt", "somebody else")
		if n := count(t, table); n != 0 {
			t.Errorf("a restart now would find %d locks, want none", n)
		}
		return mem.RemoveAll(ctx, name)
	}
	c.want(http.StatusNoContent, http.MethodDelete, "/a.txt", "")
	if !asked {
		t.Fatal("the DELETE did not reach the file system")
	}
	if n := c.h.Locks.Running(); n != 0 {
		t.Fatalf("%d holds left after the request", n)
	}
}

// Somebody else's lock below a folder keeps the folder where it is: not
// deleted, not moved, not replaced by a MOVE or a COPY. One's own does not,
// and neither does one whose holder is not known.
func TestAFolderWithSomebodyElsesLockInItStays(t *testing.T) {
	table := filelock.NewMemory()
	alice := newClient(t, webdav.NewMemFS(), table)
	alice.h.Holder = filelock.Holder{UserID: 1, Name: "Alice"}
	bobs := *alice.h
	bobs.Holder = filelock.Holder{UserID: 2, Name: "Bob"}
	bob := &client{t: t, h: &bobs}
	alice.want(http.StatusCreated, "MKCOL", "/d", "")
	alice.want(http.StatusCreated, "MKCOL", "/new", "")
	alice.want(http.StatusCreated, http.MethodPut, "/d/open.docx", "x")
	ifHdr := alice.lock("/d/open.docx")

	bob.want(http.StatusLocked, http.MethodDelete, "/d", "")
	bob.want(http.StatusLocked, "MOVE", "/d", "", "Destination", "/dav/e")
	for _, method := range []string{"MOVE", "COPY"} {
		bob.want(http.StatusLocked, method, "/new", "", "Destination", "http://example.com/dav/d", "Overwrite", "T")
	}
	if n := count(t, table); n != 1 {
		t.Fatalf("%d locks after the refusals, want Alice's", n)
	}
	alice.want(http.StatusCreated, http.MethodPut, "/d/open.docx", "saved", "If", ifHdr)
	// The folder beside it, and a copy of the folder, are nobody's.
	bob.want(http.StatusCreated, "COPY", "/d", "", "Destination", "/dav/copy")
	bob.want(http.StatusNoContent, http.MethodDelete, "/new", "")
	alice.want(http.StatusNoContent, http.MethodDelete, "/d", "")

	alice.h.Holder, bobs.Holder = filelock.Holder{}, filelock.Holder{UserID: 2}
	alice.want(http.StatusCreated, "MKCOL", "/d", "")
	alice.want(http.StatusCreated, http.MethodPut, "/d/open.docx", "x")
	alice.lock("/d/open.docx")
	bob.want(http.StatusNoContent, http.MethodDelete, "/d", "")
}

// The client is told how long its lock lasts, whatever it asked for.
func TestTheAnswerSaysHowLongTheLockLasts(t *testing.T) {
	c := newClient(t, webdav.NewMemFS(), filelock.NewMemory())
	for i, tc := range []struct{ asked, told string }{
		{"", "Second-3600"},
		{"Infinite", "Second-3600"},
		{"Infinite, Second-4100000000", "Second-3600"},
		{"Second-604800", "Second-3600"},
		{"Second-99999999999999999999", "Second-3600"},
		{"Second-180", "Second-180"},
	} {
		p := "/f" + string(rune('a'+i))
		var hdr []string
		if tc.asked != "" {
			hdr = []string{"Timeout", tc.asked}
		}
		w := c.do("LOCK", p, lockBody, hdr...)
		if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), tc.told+"<") {
			t.Fatalf("LOCK with Timeout %q = %d %s, want %s", tc.asked, w.Code, w.Body.String(), tc.told)
		}
		ifHdr := "(" + w.Header().Get("Lock-Token") + ")"
		w = c.do("LOCK", p, "", append(hdr, "If", ifHdr)...)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), tc.told+"<") || !strings.Contains(w.Body.String(), ">"+p+"<") {
			t.Fatalf("refresh with Timeout %q = %d %s", tc.asked, w.Code, w.Body.String())
		}
	}
	c.want(http.StatusBadRequest, "LOCK", "/x", lockBody, "Timeout", "soon")
}

// Windows asks for a file it keeps a copy of with If-Modified-Since alone, in
// whole seconds, and the date is the Last-Modified of the answer it has. Two
// saves within one second had the same one, so whoever read the file between
// them was told "not modified" from then on (task #632).
func TestAFileReadInTheSecondItWasSavedIsReadAgain(t *testing.T) {
	c := newClient(t, webdav.NewMemFS(), filelock.NewMemory())
	c.want(http.StatusCreated, http.MethodPut, "/a.txt", "one")
	first := c.do(http.MethodGet, "/a.txt", "")
	seen := first.Header().Get("Last-Modified")
	if seen == "" || first.Body.String() != "one" {
		t.Fatalf("GET = %d %q, Last-Modified %q", first.Code, first.Body.String(), seen)
	}
	c.want(http.StatusCreated, http.MethodPut, "/a.txt", "two")
	again := c.do(http.MethodGet, "/a.txt", "", "If-Modified-Since", seen)
	if again.Code != http.StatusOK || again.Body.String() != "two" {
		t.Fatalf("GET with If-Modified-Since %s = %d %q, want the new content", seen, again.Code, again.Body.String())
	}
	if h := c.do(http.MethodHead, "/a.txt", "").Header().Get("Last-Modified"); h == "" {
		t.Fatal("HEAD has no Last-Modified")
	}
	// Once that second is over the copy is good: the date is the file's own,
	// and asking again costs no body.
	time.Sleep(2100 * time.Millisecond)
	settled := c.do(http.MethodGet, "/a.txt", "").Header().Get("Last-Modified")
	if settled == seen {
		t.Fatalf("Last-Modified stays %s", settled)
	}
	c.want(http.StatusNotModified, http.MethodGet, "/a.txt", "", "If-Modified-Since", settled)
}

// macOS renames over a file without the header (RFC 4918 §10.6).
func TestAMoveReplacesUnlessItIsToldNotTo(t *testing.T) {
	c := newClient(t, webdav.NewMemFS(), filelock.NewMemory())
	c.want(http.StatusCreated, http.MethodPut, "/new", "new")
	c.want(http.StatusCreated, http.MethodPut, "/doc", "old")
	c.want(http.StatusPreconditionFailed, "MOVE", "/new", "", "Destination", "/dav/doc", "Overwrite", "F")
	c.want(http.StatusNoContent, "MOVE", "/new", "", "Destination", "/dav/doc")
	if got := c.do(http.MethodGet, "/doc", "").Body.String(); got != "new" {
		t.Errorf("it holds %q", got)
	}
}

// slowMkdir holds every Mkdir until gate is closed; begun says one is running.
type slowMkdir struct {
	webdav.FileSystem
	begun chan struct{}
	gate  chan struct{}
	once  sync.Once
}

func (f *slowMkdir) Mkdir(ctx context.Context, name string, perm os.FileMode) error {
	f.once.Do(func() { close(f.begun) })
	<-f.gate
	return f.FileSystem.Mkdir(ctx, name, perm)
}

// A program that copies files side by side makes their folder once for each:
// rclone sends as many MKCOLs of one new folder as it copies files into it.
// The second waits for the first and hears that the folder is there; it got a
// 423, which says that somebody has locked it, and the file was not copied.
func TestTwoRequestsMakeTheSameFolder(t *testing.T) {
	fs := &slowMkdir{FileSystem: webdav.NewMemFS(), begun: make(chan struct{}), gate: make(chan struct{})}
	c := newClient(t, fs, filelock.NewMemory())
	codes := make(chan int, 3)
	mk := func() { codes <- c.do("MKCOL", "/new", "").Code }
	go mk()
	<-fs.begun
	go mk()
	go mk()
	select {
	case code := <-codes:
		t.Fatalf("a second MKCOL answered %d while the first was running", code)
	case <-time.After(200 * time.Millisecond):
	}
	close(fs.gate)
	got := map[int]int{}
	for range 3 {
		got[<-codes]++
	}
	if got[http.StatusCreated] != 1 || got[http.StatusMethodNotAllowed] != 2 {
		t.Fatalf("answers = %v, want one 201 and two 405", got)
	}
	if n := c.h.Locks.Running(); n != 0 {
		t.Fatalf("%d holds left", n)
	}
}

// A lock somebody took is still a 423 at once, and a client that hangs up does
// not go on waiting.
func TestAFolderSomebodyLockedIsNotWaitedFor(t *testing.T) {
	c := newClient(t, webdav.NewMemFS(), filelock.NewMemory())
	c.lock("/new")
	began := time.Now()
	c.want(http.StatusLocked, "MKCOL", "/new", "")
	if d := time.Since(began); d > 2*time.Second {
		t.Fatalf("answered after %s", d)
	}

	fs := &slowMkdir{FileSystem: webdav.NewMemFS(), begun: make(chan struct{}), gate: make(chan struct{})}
	c = newClient(t, fs, filelock.NewMemory())
	first := make(chan struct{})
	go func() { defer close(first); c.do("MKCOL", "/new", "") }()
	<-fs.begun
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, httptest.NewRequest("MKCOL", "/dav/new", nil).WithContext(ctx))
	if w.Code != http.StatusLocked {
		t.Fatalf("after the client hung up = %d, want 423", w.Code)
	}
	close(fs.gate)
	<-first
}
