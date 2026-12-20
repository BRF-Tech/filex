package mountfs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// rig is a whole filex server (the real router, database and local storage)
// with one storage, docs://, and a record of every request it was asked.
// Two file systems over it are two computers with the same server mounted.
type rig struct {
	t     *testing.T
	url   string
	token string
	// root is docs:// on this machine's disk: what the server really holds.
	root string

	mu  sync.Mutex
	log []string
	// hook sees every request before the server does (nil = nobody).
	hook func(r *http.Request)
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, root: t.TempDir()}
	drv := &local.Driver{}
	if err := drv.Init(context.Background(), map[string]any{"root": r.root}); err != nil {
		t.Fatal(err)
	}
	srv, _, store := testutil.NewTestServerWith(t, nil, func(d *api.Deps) {
		d.StorageResolver = func(int64) (storage.Driver, error) { return drv, nil }
	})
	if _, err := store.CreateStorage(context.Background(), &model.Storage{
		Name: "docs", Driver: "local", MountPath: "/data", Enabled: true,
		ConfigJSON: json.RawMessage(fmt.Sprintf(`{"root":%q}`, filepath.ToSlash(r.root))),
	}); err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		line := req.Method + " " + req.URL.Path
		if a := req.URL.Query().Get("action"); a != "" {
			line += " " + a
		}
		if rg := req.Header.Get("Range"); rg != "" {
			line += " " + rg
		}
		r.mu.Lock()
		r.log = append(r.log, line)
		hook := r.hook
		r.mu.Unlock()
		if hook != nil {
			hook(req)
		}
		srv.Config.Handler.ServeHTTP(w, req)
	}))
	t.Cleanup(front.Close)
	r.url = front.URL

	email, pw := testutil.SeedAdmin(t, store)
	body, _ := json.Marshal(map[string]string{"email": email, "password": pw})
	resp, err := http.Post(r.url+"/api/auth/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var answer struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil || answer.Token == "" {
		t.Fatalf("sign in: status %d, %v", resp.StatusCode, err)
	}
	r.token = answer.Token
	return r
}

// client is one more program signed in to the server.
func (r *rig) client() *cliclient.Client {
	c := cliclient.New(cliclient.Conn{URL: r.url, Token: r.token})
	c.ResumeDir = r.t.TempDir()
	return c
}

// fs is one more computer: a file system of docs:// with its own cache.
func (r *rig) fs(change func(*Config)) *FS {
	r.t.Helper()
	cfg := Config{Client: r.client(), Remote: "docs://", SpoolDir: r.t.TempDir()}
	if change != nil {
		change(&cfg)
	}
	f, err := New(cfg)
	if err != nil {
		r.t.Fatal(err)
	}
	return f
}

// save writes name through the API, the way the web app or another computer
// does.
func (r *rig) save(name, content string) {
	r.t.Helper()
	tmp := filepath.Join(r.t.TempDir(), "body")
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		r.t.Fatal(err)
	}
	if _, _, err := r.client().Upload(context.Background(), tmp, "docs://"+name); err != nil {
		r.t.Fatalf("save %s: %v", name, err)
	}
}

// onServer is what the server's storage holds under name.
func (r *rig) onServer(name string) string {
	r.t.Helper()
	b, err := os.ReadFile(filepath.Join(r.root, name))
	if err != nil {
		r.t.Fatalf("%s on the server: %v", name, err)
	}
	return string(b)
}

// names is every file of docs://, at any depth.
func (r *rig) names() []string {
	r.t.Helper()
	var out []string
	err := filepath.WalkDir(r.root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(r.root, p)
		rel = filepath.ToSlash(rel)
		if !strings.HasPrefix(rel, ".") {
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

// asked runs fn and answers the requests it cost.
func (r *rig) asked(fn func()) []string {
	r.mu.Lock()
	from := len(r.log)
	r.mu.Unlock()
	fn()
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.log[from:]...)
}

// pattern is n bytes that differ from one tag to another at every offset.
func pattern(tag string, n int) string {
	line := tag + strings.Repeat(tag, 62/len(tag)+1)[:63-len(tag)] + "\n"
	return strings.Repeat(line, n/len(line)+1)[:n]
}

// later waits past the moment in which two saves could carry one date.
func later() { time.Sleep(20 * time.Millisecond) }

// same says where two contents part, rather than printing both.
func same(t *testing.T, what, got, want string) {
	t.Helper()
	if got == want {
		return
	}
	at := 0
	for at < len(got) && at < len(want) && got[at] == want[at] {
		at++
	}
	clip := func(s string) string {
		s = s[min(at, len(s)):]
		return s[:min(len(s), 24)]
	}
	t.Errorf("%s: %d bytes, want %d; they part at %d: got %q, want %q", what, len(got), len(want), at, clip(got), clip(want))
}
