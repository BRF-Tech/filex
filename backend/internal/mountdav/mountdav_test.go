package mountdav

import (
	"context"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountfs/mounttest"
	"github.com/brf-tech/filex/backend/internal/mountvia"
)

// attach serves one more computer's drive and answers its WebDAV client.
func attach(t *testing.T, r *mounttest.Rig, change func(*mountfs.Config)) *webClient {
	c, _ := attachAs(t, r, change, 0, nil)
	return c
}

func attachAs(t *testing.T, r *mounttest.Rig, change func(*mountfs.Config), limit int64, say func(mountvia.Notice)) (*webClient, *mount) {
	t.Helper()
	m, err := serve(mountvia.Request{FS: r.FS(change), Lang: "en", Say: say}, t.TempDir(), limit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Unmount() })
	return newWebClient(t, m.url, m.login), m
}

func face(caches bool) mounttest.Face {
	const alone = "the system's WebDAV client works on a copy of its own while a file is open, so a rename or a delete meets a file it sends later"
	return mounttest.Face{
		Attach: func(t *testing.T, r *mounttest.Rig, change func(*mountfs.Config)) mounttest.Disk {
			c := attach(t, r, change)
			c.caches = caches
			return c
		},
		Differs: map[string]string{
			"ADeletedOpenFileDoesNotComeBack":        alone,
			"ARenamedOpenFileIsSavedUnderItsNewName": alone,
		},
	}
}

func TestScenarios(t *testing.T) { mounttest.Run(t, face(false), nil) }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (c *webClient) want(t *testing.T, r reply, status int, what string) {
	t.Helper()
	if r.status != status {
		t.Errorf("%s: %d, want %d (%s)", what, r.status, status, strings.TrimSpace(r.body))
	}
}

// What is cached is not asked for again when it is opened for writing: the
// program then changes the older version.
func TestASaveOfACachedOlderVersionKeepsTheNewerOne(t *testing.T) {
	r := mounttest.NewRig(t, true)
	first, theirs := mounttest.Pattern("first", 9000), mounttest.Pattern("theirs", 9000)
	r.Save("report.docx", first)
	var heard mounttest.Told
	c := attach(t, r, heard.To)
	c.caches = true
	if b, err := c.Read("report.docx"); err != nil || string(b) != first {
		t.Fatal(err)
	}
	mounttest.Later()
	r.Save("report.docx", theirs)

	f, err := c.Open("report.docx", true)
	must(t, err)
	_, err = f.WriteAt([]byte("MINE"), 0)
	must(t, err)
	must(t, f.Close())
	mine := "MINE" + first[4:]
	r.Arrives("report.docx", mine)
	eventually(t, "both are there", func() bool { return len(r.Names()) == 2 })
	for _, n := range r.Names() {
		if n != "report.docx" {
			mounttest.Same(t, "the other save, "+n, r.OnServer(n), theirs)
		}
	}
	if n := heard.All(); len(n) != 1 {
		t.Errorf("told %q", n)
	}

	// And the next save is one like any other.
	must(t, c.Write("report.docx", []byte(mine+"more")))
	r.Arrives("report.docx", mine+"more")
	if n := r.Names(); len(n) != 2 {
		t.Errorf("after the next save: %v", n)
	}
}

func TestACachedFileNobodyChangedIsSavedAsEver(t *testing.T) {
	r := mounttest.NewRig(t, true)
	c := attach(t, r, nil)
	c.caches = true
	for n := range 4 {
		must(t, c.Write("a.txt", []byte(strings.Repeat("x", n+1))))
		_, err := c.Read("a.txt")
		must(t, err)
	}
	r.Arrives("a.txt", "xxxx")
	if n := r.Names(); len(n) != 1 {
		t.Errorf("%v", n)
	}
}

// Excel, as recorded: the new file is locked when it is moved into place, and
// nobody lets that lock go.
func TestExcelsOrder(t *testing.T) {
	r := mounttest.NewRig(t, true)
	first, second := mounttest.Pattern("first", 9000), mounttest.Pattern("second", 9100)
	r.Save("book.xlsx", first)
	id := r.Node("book.xlsx").ID
	c := attach(t, r, nil)
	for _, now := range []string{second, first} {
		doc, err := c.open("book.xlsx", true, true)
		must(t, err)
		must(t, c.Write("A1B20001", []byte(now)))
		must(t, doc.Close())
		token, err := c.lock("A1B20001")
		must(t, err)
		must(t, c.move("book.xlsx", "C3D4.tmp", "T", ""))
		must(t, c.move("A1B20001", "book.xlsx", "T", token))
		must(t, c.Remove("C3D4.tmp"))
		r.Arrives("book.xlsx", now)
	}
	if n := r.Names(); !slices.Equal(n, []string{"book.xlsx"}) {
		t.Errorf("%v", n)
	}
	if now := r.Node("book.xlsx").ID; now != id {
		t.Error("the document has a new record")
	}
	// The lock went with the name it was on.
	must(t, c.Write("A1B20001", []byte("x")))
}

// A move onto a file that is there, with Overwrite: T.
func TestAMoveOntoAFileReplacesIt(t *testing.T) {
	r := mounttest.NewRig(t, true)
	r.Save("a.txt", "a")
	r.Save("b.txt", "b")
	c := attach(t, r, nil)
	c.want(t, reply{status: 412}, 412, "")
	if err := c.move("a.txt", "b.txt", "F", ""); err == nil {
		t.Error("Overwrite: F replaced it")
	}
	if err := c.move("gone.txt", "b.txt", "T", ""); err == nil || r.OnServer("b.txt") != "b" {
		t.Errorf("a move of nothing: %v", err)
	}
	must(t, c.move("a.txt", "b.txt", "T", ""))
	if n := r.Names(); !slices.Equal(n, []string{"b.txt"}) || r.OnServer("b.txt") != "a" {
		t.Errorf("%v", n)
	}
}

// A file that cannot be written says so at the LOCK, and a save after a LOCK
// is taken whatever happens; what the server refuses is kept and told.
func TestASaveAfterALockIsNotRefused(t *testing.T) {
	r := mounttest.NewRig(t, true)
	r.Save("plan.txt", "one")
	var heard mounttest.Told
	unsaved := t.TempDir()
	c := attach(t, r, func(c *mountfs.Config) { heard.To(c); c.UnsavedDir = unsaved })
	f, err := c.Open("plan.txt", true)
	must(t, err)
	r.Hook(func(w http.ResponseWriter, q *http.Request) bool {
		if q.Method == http.MethodPost || q.Method == http.MethodPut {
			http.Error(w, `{"error":"quota_exceeded"}`, http.StatusInsufficientStorage)
			return true
		}
		return false
	})
	_, err = f.WriteAt([]byte("two"), 0)
	must(t, err)
	must(t, f.Close())
	eventually(t, "the person is told", func() bool { return len(heard.All()) > 0 })
	if kept, _ := filepath.Glob(filepath.Join(unsaved, "2*")); len(kept) != 1 {
		t.Errorf("kept on this computer: %v; told %q", kept, heard.All())
	}
	r.Hook(nil)
	if got := r.OnServer("plan.txt"); got != "one" {
		t.Errorf("on the server: %q", got)
	}

	// Without a LOCK the answer is the server's.
	r.Hook(func(w http.ResponseWriter, q *http.Request) bool {
		if q.Method == http.MethodPost || q.Method == http.MethodPut {
			http.Error(w, `{"error":"quota_exceeded"}`, http.StatusInsufficientStorage)
			return true
		}
		return false
	})
	c.want(t, c.do("PUT", "other.txt", "x", nil), http.StatusInsufficientStorage, "a PUT without a lock")
	r.Hook(nil)
}

// Windows writes over a file without a LOCK and tells nobody when that is
// refused. The filex server being away is no reason to lose the save, or the
// drive.
func TestASaveWhileTheServerIsAwayIsKept(t *testing.T) {
	for _, first := range []string{"written here before", "read here before", "not known here"} {
		t.Run(first, func(t *testing.T) {
			r := mounttest.NewRig(t, true)
			r.Save("plan.txt", "one")
			var heard mounttest.Told
			unsaved := t.TempDir()
			c := attach(t, r, func(c *mountfs.Config) { heard.To(c); c.UnsavedDir = unsaved })
			switch first {
			case "written here before":
				c.want(t, c.do("PUT", "plan.txt", "one", nil), http.StatusCreated, "PUT")
			case "read here before":
				_, err := c.Read("plan.txt")
				must(t, err)
			}
			r.Hook(func(w http.ResponseWriter, _ *http.Request) bool {
				if h, ok := w.(http.Hijacker); ok {
					if conn, _, err := h.Hijack(); err == nil {
						_ = conn.Close()
					}
				}
				return true
			})
			if s := c.do("PUT", "plan.txt", "two", nil).status; s < 500 {
				t.Errorf("it was answered %d", s)
			}
			c.want(t, c.do("PROPFIND", "", "", map[string]string{"Depth": "0"}), http.StatusMultiStatus, "the drive itself")
			r.Hook(nil)
			eventually(t, "the person is told", func() bool { return len(heard.All()) > 0 })
			kept, _ := filepath.Glob(filepath.Join(unsaved, "2*"))
			if len(kept) != 1 {
				t.Fatalf("kept on this computer: %v; told %q", kept, heard.All())
			}
			if got := r.E2E.Kept(t, kept[0], "plan.txt"); got != "two" {
				t.Errorf("kept on this computer: %q", got)
			}
			if got := r.OnServer("plan.txt"); got != "one" {
				t.Errorf("on the server: %q", got)
			}
			must(t, c.Write("plan.txt", []byte("three")))
			eventually(t, "the next save", func() bool { return r.OnServer("plan.txt") == "three" })
		})
	}
}

// A file that may not be read, as in an encrypted folder that is closed, is not
// a file that is not there. The file system is asked, as no rig closes a folder.
func TestAFileThatMayNotBeReadIsNotMissing(t *testing.T) {
	for _, c := range []struct {
		method string
		err    error
		want   int
	}{
		{http.MethodGet, fs.ErrPermission, http.StatusForbidden},
		{http.MethodHead, fs.ErrPermission, http.StatusForbidden},
		{http.MethodGet, fs.ErrNotExist, 0}, // the library's own 404
	} {
		a := &ask{method: c.method}
		_ = refused(context.WithValue(context.Background(), askKey{}, a), "open", "/a", c.err)
		if a.status != c.want {
			t.Errorf("%s, %v: %d, want %d", c.method, c.err, a.status, c.want)
		}
	}
}

// Word's document keeps its name when the file that was to replace it did not
// reach the server.
func TestADocumentKeepsItsNameWhenTheNewFileIsNotThere(t *testing.T) {
	r := mounttest.NewRig(t, true)
	r.Save("report.docx", "one")
	c := attach(t, r, nil)
	r.Hook(func(w http.ResponseWriter, q *http.Request) bool {
		if q.Method == http.MethodPost || q.Method == http.MethodPut {
			http.Error(w, `{"error":"quota_exceeded"}`, http.StatusInsufficientStorage)
			return true
		}
		return false
	})
	must(t, c.Write("~WRD0001.tmp", []byte("two")))
	r.Hook(nil)
	if err := c.Rename("report.docx", "~WRL0002.tmp"); err == nil {
		t.Error("it left its name")
	}
	if n := r.Names(); !slices.Contains(n, "report.docx") {
		t.Errorf("%v", n)
	}
}

func TestAReadOnlyDriveRefusesAtTheLock(t *testing.T) {
	r := mounttest.NewRig(t, true)
	r.Save("plan.txt", "one")
	c := attach(t, r, func(c *mountfs.Config) { c.ReadOnly = true })
	if _, err := c.lock("plan.txt"); err == nil {
		t.Error("it was locked")
	}
	c.want(t, c.do("PUT", "plan.txt", "x", nil), http.StatusForbidden, "PUT")
	c.want(t, c.do("DELETE", "plan.txt", "", nil), http.StatusForbidden, "DELETE")
	c.want(t, c.do("MKCOL", "dir", "", nil), http.StatusForbidden, "MKCOL")
	if b, err := c.Read("plan.txt"); err != nil || string(b) != "one" {
		t.Error(string(b), err)
	}
}

// Nobody is given the empty file Windows makes first.
func TestANewFileIsNotOnTheServerEmpty(t *testing.T) {
	r := mounttest.NewRig(t, true)
	c := attach(t, r, nil)
	c.want(t, c.do("PUT", "new.txt", "", nil), http.StatusCreated, "PUT")
	if n := r.Names(); len(n) != 0 {
		t.Errorf("on the server: %v", n)
	}
	if got := c.propfind("", "1").body; !strings.Contains(got, "new.txt") {
		t.Error("it is not in its folder's listing")
	}
	token, err := c.lock("new.txt")
	must(t, err)
	c.want(t, c.do("PUT", "new.txt", "content", map[string]string{"If": "(" + token + ")"}), http.StatusCreated, "PUT")
	c.do("UNLOCK", "new.txt", "", map[string]string{"Lock-Token": token})
	r.Arrives("new.txt", "content")
	if h := r.History("new.txt"); len(h) != 0 {
		t.Errorf("older versions: %q", h)
	}

	// Windows' save window: made, locked, deleted, and nothing is left.
	c.do("PUT", "try.txt", "", nil)
	token, err = c.lock("try.txt")
	must(t, err)
	c.want(t, c.do("DELETE", "try.txt", "", map[string]string{"If": "(" + token + ")"}), http.StatusNoContent, "DELETE")
	must(t, c.Write("try.txt", []byte("x")))
	r.Arrives("try.txt", "x")
}

// An empty file that stays empty gets there as well.
func TestAnEmptyFileArrives(t *testing.T) {
	r := mounttest.NewRig(t, true)
	c, m := attachAs(t, r, nil, 0, nil)
	c.do("PUT", "empty.txt", "", nil)
	must(t, m.Unmount())
	if got, err := r.Holds("empty.txt"); err != nil || got != "" {
		t.Errorf("%q, %v", got, err)
	}
}

// LibreOffice on a Mac: the document empty, then the document.
func TestAnEmptyFileBeforeTheContentIsNoVersion(t *testing.T) {
	for _, locks := range []bool{true, false} {
		r := mounttest.NewRig(t, true)
		r.Save("report.odt", "one")
		c, m := attachAs(t, r, nil, 0, nil)
		head := map[string]string{}
		var token string
		if locks {
			var err error
			token, err = c.lock("report.odt")
			must(t, err)
			head["If"] = "(" + token + ")"
		}
		for _, content := range []string{"two", "three"} {
			if s := c.do("PUT", "report.odt", "", head).status; s >= 300 {
				t.Errorf("the empty one: %d", s)
			}
			if got := r.OnServer("report.odt"); got == "" {
				t.Errorf("locked %v: it is empty at the server", locks)
			}
			if got := c.do("GET", "report.odt", "", nil).body; got != "" {
				t.Errorf("locked %v: the drive has %q", locks, got)
			}
			if s := c.do("PUT", "report.odt", content, head).status; s >= 300 {
				t.Errorf("the content: %d", s)
			}
			r.Arrives("report.odt", content)
		}
		if h := r.History("report.odt"); slices.Contains(h, "") || len(h) != 2 {
			t.Errorf("locked %v: older versions %q", locks, h)
		}
		// And one that stays empty is empty.
		c.do("PUT", "report.odt", "", head)
		if locks {
			c.do("UNLOCK", "report.odt", "", map[string]string{"Lock-Token": token})
		}
		must(t, m.Unmount())
		r.Arrives("report.odt", "")
	}
}

// The same from a copy the system had cached.
func TestACachedOlderVersionSentAfterAnEmptyFileKeepsTheNewerOne(t *testing.T) {
	r := mounttest.NewRig(t, true)
	r.Save("a.txt", "first")
	c := attach(t, r, nil)
	if _, err := c.Read("a.txt"); err != nil {
		t.Fatal(err)
	}
	mounttest.Later()
	r.Save("a.txt", "theirs")
	token, err := c.lock("a.txt")
	must(t, err)
	head := map[string]string{"If": "(" + token + ")"}
	c.do("PUT", "a.txt", "", head)
	if got := r.OnServer("a.txt"); got != "theirs" {
		t.Errorf("after the empty one the server has %q", got)
	}
	c.do("PUT", "a.txt", "mine", head)
	c.do("UNLOCK", "a.txt", "", map[string]string{"Lock-Token": token})
	r.Arrives("a.txt", "mine")
	eventually(t, "both are there", func() bool { return len(r.Names()) == 2 })
	for _, n := range r.Names() {
		if h := r.History(n); slices.Contains(h, "") {
			t.Errorf("an empty version of %s: %q", n, h)
		}
	}
}

func TestHalfAFileIsNotSaved(t *testing.T) {
	r := mounttest.NewRig(t, true)
	r.Save("plan.txt", "one")
	c := attach(t, r, nil)
	host := strings.TrimPrefix(c.base, "http://")
	host, secret, _ := strings.Cut(strings.TrimSuffix(host, "/"), "/")
	conn, err := net.Dial("tcp", host)
	must(t, err)
	fmt.Fprintf(conn, "PUT /%s/plan.txt HTTP/1.1\r\nHost: %s\r\nContent-Length: 100\r\n\r\nhalf", secret, host)
	_ = conn.(*net.TCPConn).CloseWrite()
	time.Sleep(300 * time.Millisecond)
	_ = conn.Close()
	time.Sleep(300 * time.Millisecond)
	if got := r.OnServer("plan.txt"); got != "one" {
		t.Errorf("on the server: %q", got)
	}
}

// The clients compare dates in whole seconds.
func TestTwoSavesInOneSecondAreTwoFiles(t *testing.T) {
	r := mounttest.NewRig(t, true)
	c := attach(t, r, func(c *mountfs.Config) { c.AttrTTL = time.Millisecond })
	dates := map[string]bool{}
	for n := range 4 {
		want := "v" + strconv.Itoa(n)
		r.Save("plan.txt", want)
		time.Sleep(5 * time.Millisecond)
		got := c.do("GET", "plan.txt", "", map[string]string{"If-Modified-Since": time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)})
		if got.status != http.StatusOK || got.body != want {
			t.Errorf("save %d: %d %q", n, got.status, got.body)
		}
		dates[got.head.Get("Last-Modified")] = true
		if !strings.Contains(c.propfind("plan.txt", "0").body, got.head.Get("Last-Modified")) {
			t.Error("PROPFIND and GET name two dates")
		}
	}
	if len(dates) != 4 {
		t.Errorf("4 versions had %d dates: %v", len(dates), dates)
	}
	half := c.do("GET", "plan.txt", "", map[string]string{"Range": "bytes=1-", "If-Range": time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)})
	if half.body != "v3" {
		t.Errorf("a range by date: %q", half.body)
	}
	if part := c.do("GET", "plan.txt", "", map[string]string{"Range": "bytes=1-"}); part.status != http.StatusPartialContent || part.body != "3" {
		t.Errorf("a range: %d %q", part.status, part.body)
	}
}

func TestTheAddressAloneOpensNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no login there (osmount.NewLogin)")
	}
	r := mounttest.NewRig(t, true)
	r.Save("plan.txt", "one")
	m, err := Face{SpoolDir: t.TempDir(), NoOS: true}.Attach(context.Background(), mountvia.Request{FS: r.FS(nil), Lang: "en"})
	must(t, err)
	url := m.Where() + "plan.txt"
	for _, method := range []string{"GET", "PROPFIND", "PUT", "DELETE", "LOCK"} {
		req, _ := http.NewRequest(method, url, nil)
		res, err := http.DefaultClient.Do(req)
		must(t, err)
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: %d", method, res.StatusCode)
		}
	}
	file := m.(*mount).LoginFile()
	b, err := os.ReadFile(file)
	must(t, err)
	who := strings.Fields(string(b))
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.SetBasicAuth(who[0], who[1])
	res, err := http.DefaultClient.Do(req)
	must(t, err)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("with the login of the file: %d", res.StatusCode)
	}
	must(t, m.Unmount())
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the login file is still there: %v", err)
	}
}

func TestOnlyThisComputersOwnNameIsAnswered(t *testing.T) {
	r := mounttest.NewRig(t, true)
	r.Save("plan.txt", "one")
	c := attach(t, r, nil)
	if !strings.HasPrefix(c.base, "http://localhost:") {
		t.Errorf("Windows takes %s for the internet", c.base)
	}
	req, _ := http.NewRequest(http.MethodGet, c.at("plan.txt"), nil)
	req.SetBasicAuth(c.user, c.password)
	req.Host = "evil.example:" + req.URL.Port()
	res, err := http.DefaultClient.Do(req)
	must(t, err)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("another host name: %d", res.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodGet, "http://"+req.URL.Host+"/plan.txt", nil)
	req.SetBasicAuth(c.user, c.password)
	res, err = http.DefaultClient.Do(req)
	must(t, err)
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("without the secret: %d", res.StatusCode)
	}
}

func TestAFileTheSystemWillNotOpenIsTold(t *testing.T) {
	r := mounttest.NewRig(t, true)
	r.Save("film.bin", mounttest.Pattern("x", 3000))
	r.Save("large.docx", mounttest.Pattern("x", 3000))
	r.Save("small.bin", "x")
	var mu sync.Mutex
	var said []mountvia.Notice
	c, _ := attachAs(t, r, nil, 2000, func(n mountvia.Notice) { mu.Lock(); said = append(said, n); mu.Unlock() })
	c.propfind("", "1")
	c.propfind("small.bin", "0")
	if len(said) != 0 {
		t.Fatalf("a listing said %v", said)
	}
	c.propfind("film.bin", "0")
	c.propfind("film.bin", "0")
	if len(said) != 1 || said[0].Path != "/film.bin" || said[0].Kind != mountvia.KindTooLarge ||
		!slices.Equal(said[0].Actions, []mountfs.NoticeAction{"open_in_filex", "raise_limit"}) || !strings.Contains(said[0].Text, "/film.bin") {
		t.Fatalf("%+v", said)
	}
	// To write: a LOCK, and an UNLOCK, with nothing in between.
	token, err := c.lock("large.docx")
	must(t, err)
	c.do("UNLOCK", "large.docx", "", map[string]string{"Lock-Token": token})
	eventually(t, "the second notice", func() bool { mu.Lock(); defer mu.Unlock(); return len(said) == 2 })
}

func TestTheSystemsOwnFilesStayHere(t *testing.T) {
	r := mounttest.NewRig(t, true)
	r.Save("Thumbs.db", "theirs")
	c := attach(t, r, nil)
	must(t, c.Write(".DS_Store", []byte("mine")))
	must(t, c.Write("._plan.docx", []byte("mine")))
	if b, err := c.Read(".DS_Store"); err != nil || string(b) != "mine" {
		t.Errorf("%q, %v", b, err)
	}
	if list := c.propfind("", "1").body; !strings.Contains(list, ".DS_Store") || !strings.Contains(list, "Thumbs.db") {
		t.Error(list)
	}
	if b, err := c.Read("Thumbs.db"); err != nil || string(b) != "theirs" {
		t.Errorf("one that is on the server: %q, %v", b, err)
	}
	must(t, c.Write("after.txt", []byte("after")))
	r.Arrives("after.txt", "after")
	if n := r.Names(); !slices.Equal(n, []string{"Thumbs.db", "after.txt"}) {
		t.Errorf("on the server: %v", n)
	}
	must(t, c.Remove(".DS_Store"))
	if _, err := c.Read(".DS_Store"); err == nil {
		t.Error("it is still there")
	}
	// Written under such a name and renamed: the person's file.
	must(t, c.Rename("._plan.docx", "plan.docx"))
	r.Arrives("plan.docx", "mine")
	if n := r.Names(); !slices.Equal(n, []string{"Thumbs.db", "after.txt", "plan.docx"}) {
		t.Errorf("on the server: %v", n)
	}
}

func TestFoldersAndCopies(t *testing.T) {
	r := mounttest.NewRig(t, true)
	r.Save("a.txt", "a")
	c := attach(t, r, nil)
	c.want(t, c.do("MKCOL", "dir", "", nil), http.StatusCreated, "MKCOL")
	c.want(t, c.do("MKCOL", "dir", "", nil), http.StatusMethodNotAllowed, "MKCOL again")
	c.want(t, c.do("COPY", "a.txt", "", map[string]string{"Destination": c.at("b.txt")}), http.StatusCreated, "COPY")
	r.Arrives("b.txt", "a")
	c.want(t, c.do("GET", "none.txt", "", nil), http.StatusNotFound, "GET")
	room := c.do("PROPFIND", "", `<propfind xmlns="DAV:"><prop><quota-available-bytes/></prop></propfind>`, map[string]string{"Depth": "0"})
	if !regexp.MustCompile(`quota-available-bytes>\d+<`).MatchString(room.body) {
		t.Errorf("the room on the drive: %s", room.body)
	}
	must(t, c.Remove("dir"))
}

// A file is not on this computer's disk in the clear while it arrives.
func TestWhatArrivesIsNotReadableOnTheDisk(t *testing.T) {
	r := mounttest.NewRig(t, true)
	c, m := attachAs(t, r, nil, 0, nil)
	dir := m.d.spool
	host, secret, _ := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(c.base, "http://"), "/"), "/")
	conn, err := net.Dial("tcp", host)
	must(t, err)
	defer conn.Close()
	const words = "nobody else reads this sentence"
	fmt.Fprintf(conn, "PUT /%s/plan.txt HTTP/1.1\r\nHost: %s\r\nContent-Length: 200000\r\n\r\n%s", secret, host, strings.Repeat(words, 3000))
	time.Sleep(300 * time.Millisecond)
	out, _ := exec.Command("sh", "-c", `for f in "$1"/* /proc/$2/fd/*; do case "$(readlink -f "$f")" in "$1"*) grep -aq "nobody else" "$f" && echo "$f";; esac; done`, "sh", dir, strconv.Itoa(os.Getpid())).Output()
	if len(out) != 0 {
		t.Errorf("readable: %s", out)
	}
}

// The real system client, where there is one (GNOME). Elsewhere the lab.
func TestTheWholeWayThroughAttach(t *testing.T) {
	r := mounttest.NewRig(t, true)
	fsys := r.FS(nil)
	m, c, err := mountvia.Attach(context.Background(), mountvia.DAV, []mountvia.Face{Face{NoOS: true, SpoolDir: t.TempDir()}}, mountvia.Request{FS: fsys, Lang: "en"})
	must(t, err)
	if c.Via != mountvia.DAV || !strings.HasPrefix(m.Where(), "http://localhost:") || m.Path() != "" {
		t.Errorf("%+v at %s", c, m.Where())
	}
	must(t, m.Unmount())
	m.Wait()
	if _, err := http.Get(m.Where()); err == nil {
		t.Error("the server is still there")
	}
}

// WebDAV has no word from the server to the client. What the mount hears of
// others is in the next answer, however long a listing would be trusted.
func TestTheNextAnswerHasWhatSomebodyElseDid(t *testing.T) {
	r := mounttest.NewRig(t, false)
	r.Save("plan.txt", "first")
	c, m := attachAs(t, r, func(c *mountfs.Config) { c.AttrTTL = time.Hour }, 0, nil)
	r.Follow(m.d.fs)
	has := func(s string) bool { return strings.Contains(c.propfind("", "1").body, s) }
	if !has("plan.txt") || !has(">5<") {
		t.Fatal(c.propfind("", "1").body)
	}
	r.Save("plan.txt", "a second")
	eventually(t, "the new size", func() bool { return has(">8<") })
	r.Save("b.txt", "new")
	eventually(t, "the new file", func() bool { return has("b.txt") })
	if _, err := r.Program().Remove(context.Background(), "docs://b.txt"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the deleted file", func() bool { return !has("b.txt") })
}

// macOS renames over a file without the Overwrite header. What was there is a
// version of the document, or in the trash.
func TestReplacingWithoutTheHeaderLosesNothing(t *testing.T) {
	for _, method := range []string{"MOVE", "COPY"} {
		for _, versions := range []bool{true, false} {
			t.Run(fmt.Sprint(method, ", versions ", versions), func(t *testing.T) {
				r := mounttest.NewRig(t, versions)
				r.Save("plan.txt", "old")
				r.Save("new.txt", "new")
				id := r.Node("plan.txt").ID
				c := attach(t, r, nil)
				to := map[string]string{"Destination": c.at("plan.txt"), "Overwrite": "F"}
				c.want(t, c.do(method, "new.txt", "", to), http.StatusPreconditionFailed, method+" that may not replace")
				delete(to, "Overwrite")
				c.want(t, c.do(method, "new.txt", "", to), http.StatusNoContent, method)
				eventually(t, "the new content", func() bool { return r.OnServer("plan.txt") == "new" })
				now := r.Node("plan.txt").ID
				t.Logf("record %d, was %d; versions %q; trash %q", now, id, r.History("plan.txt"), r.Trashed())
				if !slices.Contains(r.History("plan.txt"), "old") && !slices.Contains(r.Trashed(), "old") {
					t.Error("the old content is nowhere")
				}
				if versions && now != id {
					t.Error("the document has a new record")
				}
			})
		}
	}
}
