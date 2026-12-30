package mountfs

import (
	"context"
	"database/sql"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/mountfs/e2etest"
	"github.com/brf-tech/filex/backend/internal/mountfs/mountrig"
)

// rig is the server of all mount tests (mountrig), for tests that reach into a
// file system on it. Two file systems over it are two computers with the same
// server mounted.
type rig struct {
	*mountrig.Rig
	t          *testing.T
	url, token string
	store      db.Store
	sql        *sql.DB
	e2e        *e2etest.Folder // docs:// as an encrypted folder, else nil
}

func newRig(t *testing.T) *rig { return newRigWith(t, true) }

// newRigWith: versions is whether the server keeps what an overwrite replaces.
func newRigWith(t *testing.T, versions bool) *rig {
	t.Helper()
	return rigOf(t, mountrig.Options{Versions: versions})
}

// newObjectRig is newRig on a store with an object store's manners.
func newObjectRig(t *testing.T) *rig {
	t.Helper()
	return rigOf(t, mountrig.Options{Versions: true, Objects: true})
}

func rigOf(t *testing.T, o mountrig.Options) *rig {
	t.Helper()
	r := mountrig.New(t, o)
	return &rig{Rig: r, t: t, url: r.URL, token: r.Token, store: r.Store, sql: r.SQL, e2e: r.E2E}
}

func (r *rig) cut()                              { r.Cut() }
func (r *rig) client() *cliclient.Client         { return r.Client() }
func (r *rig) program() cliclient.Server         { r.t.Helper(); return r.Program() }
func (r *rig) save(name, content string)         { r.t.Helper(); r.Save(name, content) }
func (r *rig) onServer(name string) string       { r.t.Helper(); return r.OnServer(name) }
func (r *rig) holds(name string) (string, error) { return r.Holds(name) }
func (r *rig) disk(name string) string           { r.t.Helper(); return r.Disk(name) }
func (r *rig) node(name string) *model.Node      { r.t.Helper(); return r.Node(name) }
func (r *rig) history(name string) []string      { r.t.Helper(); return r.History(name) }
func (r *rig) trashed() []string                 { r.t.Helper(); return r.Trashed() }
func (r *rig) names() []string                   { r.t.Helper(); return r.Names() }
func (r *rig) asked(fn func()) []string          { return r.Asked(fn) }

// sees has fn see every request before the server does (nil = nobody).
func (r *rig) sees(fn func(*http.Request)) {
	if fn == nil {
		r.Hook(nil)
		return
	}
	r.Hook(func(_ http.ResponseWriter, req *http.Request) bool { fn(req); return false })
}

var (
	pattern = mountrig.Pattern
	later   = mountrig.Later
	same    = mountrig.Same
)

// follows has f follow the server until stop, and waits until it does.
func (r *rig) follows(f *FS) (stop func()) {
	r.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.Follow(ctx)
	}()
	stop = sync.OnceFunc(func() { cancel(); <-done })
	r.t.Cleanup(stop)
	r.connected(f)
	return stop
}

func (r *rig) connected(f *FS) {
	r.t.Helper()
	select {
	case <-f.events.ready:
	case <-time.After(20 * time.Second):
		r.t.Fatal("the mount never heard from the server")
	}
}

// fs is one more computer: a file system of docs:// with its own cache.
func (r *rig) fs(change func(*Config)) *FS {
	r.t.Helper()
	cfg := Config{Client: r.client(), Remote: "docs://", SpoolDir: r.t.TempDir(), UnsavedDir: r.t.TempDir()}
	if change != nil {
		change(&cfg)
	}
	if r.e2e != nil && cfg.Sealed == nil {
		v := r.e2e.View(r.t, cfg.Client, cfg.SpoolDir)
		cfg.Client = v
		cfg.Sealed = func(remote string) Sealed {
			if s := v.Sealed(remote); s != nil {
				return s
			}
			return nil
		}
	}
	f, err := New(cfg)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(f.Shut)
	return f
}

// told collects a mount's notices.
type told struct {
	mu    sync.Mutex
	said  []string
	whole []Notice
}

func (n *told) to(c *Config) {
	c.Notice = func(m Notice) {
		n.mu.Lock()
		defer n.mu.Unlock()
		n.said, n.whole = append(n.said, m.Text), append(n.whole, m)
	}
}

// kinds is the notices of kind.
func (n *told) kinds(kind NoticeKind) (out []Notice) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, m := range n.whole {
		if m.Kind == kind {
			out = append(out, m)
		}
	}
	return out
}

func (n *told) all() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.said)
}
