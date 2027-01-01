package webdav

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	xdav "golang.org/x/net/webdav"
)

// strictDAV is a real WebDAV server: it answers 409 for a write into a folder
// that is not there. asked lists the requests.
func strictDAV(t *testing.T) (d *Driver, asked func() []string) {
	t.Helper()
	h := &xdav.Handler{FileSystem: xdav.NewMemFS(), LockSystem: xdav.NewMemLS()}
	var mu sync.Mutex
	var log []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		log = append(log, r.Method+" "+r.URL.Path)
		mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return newDavDriver(t, srv), func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := log
		log = nil
		return out
	}
}

func put(t *testing.T, d *Driver, p string) {
	t.Helper()
	// Not a seeker, as most sources are not.
	if err := d.Write(t.Context(), p, io.MultiReader(strings.NewReader("hello")), 5); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	rc, err := d.Read(t.Context(), p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	defer rc.Close()
	if b, _ := io.ReadAll(rc); !bytes.Equal(b, []byte("hello")) {
		t.Errorf("%s: %q", p, b)
	}
}

// Red before parents.go: "webdav: write http 409".
func TestParents_AWriteMakesTheFoldersAboveIt(t *testing.T) {
	d, asked := strictDAV(t)
	put(t, d, "/replica/a/b/one.txt")
	asked()
	put(t, d, "replica/a/b/two.txt")
	if got := asked(); len(got) != 2 {
		t.Errorf("a second file in the folder took more than its PUT and my GET: %q", got)
	}
	put(t, d, "top.txt")
	if got := asked(); len(got) != 2 {
		t.Errorf("a file at the root: %q", got)
	}
	if err := d.Copy(t.Context(), "top.txt", "copies/x/top.txt"); err != nil {
		t.Error(err)
	}
	if err := d.Move(t.Context(), "top.txt", "moved/y/top.txt"); err != nil {
		t.Error(err)
	}
	if err := d.Mkdir(t.Context(), "deep/er/still"); err != nil {
		t.Error(err)
	}
	for range 2 {
		if err := d.Mkdir(t.Context(), "deep/er/still"); err != nil {
			t.Errorf("a folder that is there: %v", err)
		}
	}
}

func TestParents_ADeletedFolderIsMadeAgain(t *testing.T) {
	d, _ := strictDAV(t)
	put(t, d, "a/b/one.txt")
	if err := d.Delete(t.Context(), "a"); err != nil {
		t.Fatal(err)
	}
	put(t, d, "a/b/one.txt")
	if err := d.Move(t.Context(), "a", "z"); err != nil {
		t.Fatal(err)
	}
	put(t, d, "a/b/one.txt")

	// Deleted by somebody else: the write hears it, the next one goes through.
	other := &Driver{endpoint: d.endpoint, basePath: d.basePath, client: d.client, policy: d.policy}
	if err := other.Delete(t.Context(), "a"); err != nil {
		t.Fatal(err)
	}
	if err := d.Write(t.Context(), "a/b/one.txt", strings.NewReader("hello"), 5); err == nil {
		t.Error("the folder was gone, and the write said nothing")
	}
	put(t, d, "a/b/one.txt")
}
