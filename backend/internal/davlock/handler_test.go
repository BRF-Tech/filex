package davlock_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/webdav"

	"github.com/brf-tech/filex/backend/internal/davlock"
)

// The WebDAV server filex has, without a storage behind it: Handler over the
// library's own in-memory file system. /dav's tests (internal/dav
// lock_lifetime_test.go) say the same over real storages.

const lockBody = `<?xml version="1.0"?><lockinfo xmlns="DAV:"><lockscope><exclusive/></lockscope><locktype><write/></locktype><owner>alice</owner></lockinfo>`

type client struct {
	t *testing.T
	h *davlock.Handler
}

func newClient(t *testing.T, fs webdav.FileSystem, locks *davlock.System) *client {
	t.Helper()
	return &client{t: t, h: &davlock.Handler{Prefix: "/dav", FileSystem: fs, Locks: locks}}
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
	locks := davlock.NewMemory()
	c := newClient(t, webdav.NewMemFS(), locks)
	c.want(http.StatusCreated, http.MethodPut, "/new.txt", "")
	token := c.lock("/new.txt")
	c.want(http.StatusLocked, http.MethodDelete, "/new.txt", "")
	c.want(http.StatusNoContent, http.MethodDelete, "/new.txt", "", "If", token)
	if n := locks.Len(); n != 0 {
		t.Fatalf("%d locks left after the DELETE, want none", n)
	}
	c.want(http.StatusCreated, http.MethodPut, "/new.txt", "saved")
}

func TestAMoveEndsTheLocksUnderWhatItMoved(t *testing.T) {
	locks := davlock.NewMemory()
	c := newClient(t, webdav.NewMemFS(), locks)
	c.want(http.StatusCreated, "MKCOL", "/a", "")
	c.want(http.StatusCreated, "MKCOL", "/ab", "")
	c.want(http.StatusCreated, http.MethodPut, "/a/1.txt", "x")
	c.want(http.StatusCreated, http.MethodPut, "/ab/2.txt", "x")
	c.lock("/a/1.txt")
	c.lock("/ab/2.txt")
	c.want(http.StatusCreated, "MOVE", "/a", "", "Destination", "/dav/b")
	if n := locks.Len(); n != 1 {
		t.Fatalf("%d locks left after the MOVE, want the neighbour's alone", n)
	}
	c.want(http.StatusCreated, http.MethodPut, "/b/1.txt", "y")
	c.want(http.StatusLocked, http.MethodPut, "/ab/2.txt", "y")
}

// Windows' ReplaceFile: the program's new file is locked and renamed, with its
// own token, to a name nobody has locked.
func TestAFilesHolderMayRenameIt(t *testing.T) {
	locks := davlock.NewMemory()
	c := newClient(t, webdav.NewMemFS(), locks)
	c.want(http.StatusCreated, http.MethodPut, "/new.tmp", "new")
	token := c.lock("/new.tmp")
	c.want(http.StatusLocked, "MOVE", "/new.tmp", "", "Destination", "/dav/doc.txt")
	c.want(http.StatusCreated, "MOVE", "/new.tmp", "", "Destination", "/dav/doc.txt", "If", token)
	if n := locks.Len(); n != 0 {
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
	locks := davlock.NewMemory()
	c := newClient(t, webdav.NewMemFS(), locks)
	for _, n := range []string{"/mine.txt", "/theirs.txt"} {
		c.want(http.StatusCreated, http.MethodPut, n, n)
	}
	mine := c.lock("/mine.txt")
	c.lock("/theirs.txt")
	c.want(http.StatusPreconditionFailed, "MOVE", "/mine.txt", "", "Destination", "/dav/theirs.txt", "If", mine)
	c.want(http.StatusPreconditionFailed, "MOVE", "/theirs.txt", "", "Destination", "/dav/taken.txt", "If", mine)
	c.want(http.StatusPreconditionFailed, "MOVE", "/theirs.txt", "", "Destination", "/dav/taken.txt", "If", "<http://example.com/dav/mine.txt> "+mine)
	if n := locks.Len(); n != 2 {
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
		locks := davlock.NewMemory()
		c := newClient(t, b, locks)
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
	locks := davlock.NewMemory()
	c := newClient(t, b, locks)
	for _, d := range []string{"/new", "/old"} {
		c.want(http.StatusCreated, "MKCOL", d, "")
		c.want(http.StatusCreated, http.MethodPut, d+"/f.txt", "x")
		c.lock(d + "/f.txt")
	}
	b.rename = func(context.Context, string, string) error { return errors.New("the storage went away") }
	c.want(http.StatusForbidden, "MOVE", "/new", "", "Destination", "/dav/old", "Overwrite", "T")
	b.rename = nil
	if n := locks.Len(); n != 1 {
		t.Fatalf("%d locks left, want the source's alone", n)
	}
	c.want(http.StatusLocked, http.MethodPut, "/new/f.txt", "y")
}

// What the handler says about a name, not what the caller may see of it,
// decides: a file hidden from the caller keeps its lock.
func TestAFileTheCallerCannotSeeIsStillThere(t *testing.T) {
	mem := webdav.NewMemFS()
	b := &brokenFS{FileSystem: mem}
	locks := davlock.NewMemory()
	c := newClient(t, b, locks)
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
	if n := locks.Len(); n != 1 {
		t.Fatalf("%d locks left, want the hidden file's", n)
	}
}

// The hold of a request that presented no lock stops others while it runs and
// is never written down.
func TestARequestsOwnHoldIsNotWrittenDown(t *testing.T) {
	dir := t.TempDir()
	locks, err := davlock.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	mem := webdav.NewMemFS()
	b := &brokenFS{FileSystem: mem}
	c := newClient(t, b, locks)
	c.want(http.StatusCreated, http.MethodPut, "/a.txt", "x")
	asked := false
	b.remove = func(ctx context.Context, name string) error {
		asked = true
		c.want(http.StatusLocked, http.MethodPut, "/a.txt", "somebody else")
		after, err := davlock.New(dir)
		if err != nil {
			t.Error(err)
		} else if n := after.Len(); n != 0 {
			t.Errorf("a restart now would find %d locks, want none", n)
		}
		return mem.RemoveAll(ctx, name)
	}
	c.want(http.StatusNoContent, http.MethodDelete, "/a.txt", "")
	if !asked {
		t.Fatal("the DELETE did not reach the file system")
	}
	if n := locks.Len(); n != 0 {
		t.Fatalf("%d holds left after the request", n)
	}
	if _, err := os.Stat(dir + "/dav-locks.json"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("requests without a lock wrote the lock file: %v", err)
	}
}

// A lock file an older filex was stopped over in the middle of an upload: the
// upload's own hold has no end and no owner, and does not come back. A
// client's lock without an end does.
func TestAnOlderServersInterruptedHoldDoesNotComeBack(t *testing.T) {
	dir := t.TempDir()
	if err := writeFile(dir+"/dav-locks.json", `[
	  {"token":"opaquelocktoken:aa","root":"/depo/upload.bin","duration_ns":-1,"owner_xml":"","zero_depth":true,"expiry":"0001-01-01T00:00:00Z"},
	  {"token":"opaquelocktoken:bb","root":"/depo/open.docx","duration_ns":-1,"owner_xml":"<owner>alice</owner>","zero_depth":true,"expiry":"0001-01-01T00:00:00Z"}]`); err != nil {
		t.Fatal(err)
	}
	s, err := davlock.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(time.Now(), infinite("/depo/upload.bin", true)); err != nil {
		t.Fatalf("the path of an interrupted upload is still locked: %v", err)
	}
	if _, err := s.Create(time.Now(), infinite("/depo/open.docx", true)); !errors.Is(err, webdav.ErrLocked) {
		t.Fatalf("a client's own lock did not come back: %v", err)
	}
}
