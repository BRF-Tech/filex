package e2eview

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/storage"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/versioning"
)

// rig is a whole filex server (the real router, database, job queue and local
// storage) with one storage, docs://, whose folder on this machine is root.
type rig struct {
	t    *testing.T
	root string
	srv  *between
	view *View
	tmp  string // the view's TempDir

	mu   sync.Mutex
	log  []string // every request: method, action, range
	sent bytes.Buffer
}

// between lets a test change an answer of the server.
type between struct {
	Server
	list func(*cliclient.ListResult)
	// before is called with what is about to be read.
	before func(remote string, off, length int64)
}

func (b *between) List(ctx context.Context, remote string) (*cliclient.ListResult, error) {
	res, err := b.Server.List(ctx, remote)
	if err == nil && b.list != nil {
		b.list(res)
	}
	return res, err
}

func (b *between) ReadRangeOf(ctx context.Context, remote string, off, length int64, of cliclient.FileVersion) ([]byte, error) {
	if b.before != nil {
		b.before(remote, off, length)
	}
	return b.Server.ReadRangeOf(ctx, remote, off, length, of)
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, root: t.TempDir(), tmp: t.TempDir()}
	settings := map[string]any{"root": filepath.ToSlash(r.root)}
	drv, err := storage.Get("local")
	require.NoError(t, err)
	require.NoError(t, drv.Init(context.Background(), settings))
	ctx, stop := context.WithCancel(context.Background())
	var queue *ops.Service
	srv, _, store := testutil.NewTestServerWith(t, func(c *config.Config) { c.VersionsOnOverwrite = true }, func(d *api.Deps) {
		d.StorageResolver = func(int64) (storage.Driver, error) { return drv, nil }
		d.Versions = versioning.New(d.Store, d.StorageResolver)
		conn, _ := testutil.NewTestDB(t)
		d.Ops = ops.New(conn, d.StorageResolver)
		require.NoError(t, d.Ops.Migrate(context.Background()))
		queue = d.Ops
		t.Cleanup(func() { stop(); queue.Stop() })
	})
	go queue.Run(ctx)
	cfg, _ := json.Marshal(settings)
	_, err = store.CreateStorage(context.Background(), &model.Storage{Name: "docs", Driver: "local", MountPath: "/data", Enabled: true, ConfigJSON: cfg})
	require.NoError(t, err)

	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
		r.mu.Lock()
		r.log = append(r.log, strings.TrimSpace(req.Method+" "+req.URL.Query().Get("action")+" "+req.Header.Get("Range")))
		r.sent.Write(body)
		r.sent.WriteString(req.URL.String())
		r.mu.Unlock()
		srv.Config.Handler.ServeHTTP(w, req)
	}))
	t.Cleanup(front.Close)

	email, pw := testutil.SeedAdmin(t, store)
	body, _ := json.Marshal(map[string]string{"email": email, "password": pw})
	resp, err := http.Post(front.URL+"/api/auth/login", "application/json", bytes.NewReader(body))
	require.NoError(t, err)
	defer resp.Body.Close()
	var answer struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&answer))
	require.NotEmpty(t, answer.Token)
	c := cliclient.New(cliclient.Conn{URL: front.URL, Token: answer.Token})
	c.ResumeDir = t.TempDir()
	r.srv = &between{Server: c}
	r.view = New(r.srv, Config{TempDir: r.tmp})
	t.Cleanup(r.view.Close)
	return r
}

// asked is how many requests since the last call hold what.
func (r *rig) asked(what string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, l := range r.log {
		if strings.Contains(l, what) {
			n++
		}
	}
	r.log = nil
	return n
}

// folder is a new encrypted folder docs://name, unlocked in the view.
func (r *rig) folder(name, pw string) *e2edecrypt.Keys {
	r.t.Helper()
	k := r.lockedFolder(name, pw)
	root, err := r.view.Unlock(context.Background(), "docs://"+name, Secret{Password: pw})
	require.NoError(r.t, err)
	require.Equal(r.t, "docs://"+name, root)
	return k
}

func (r *rig) lockedFolder(name, pw string) *e2edecrypt.Keys {
	r.t.Helper()
	made, err := e2edecrypt.CreateFolder(pw, e2edecrypt.CreateOptions{})
	require.NoError(r.t, err)
	r.put(name+"/"+e2edecrypt.MarkerName, made.Marker)
	return made.Keys
}

// put writes a file into the storage past filex, disk is where it is.
func (r *rig) put(name string, b []byte) {
	r.t.Helper()
	require.NoError(r.t, os.MkdirAll(filepath.Dir(r.disk(name)), 0o755))
	require.NoError(r.t, os.WriteFile(r.disk(name), b, 0o644))
}

func (r *rig) disk(name string) string { return filepath.Join(r.root, filepath.FromSlash(name)) }

func (r *rig) onDisk(name string) []byte {
	r.t.Helper()
	b, err := os.ReadFile(r.disk(name))
	require.NoError(r.t, err)
	return b
}

func (r *rig) seal(k *e2edecrypt.Keys, plain []byte) []byte {
	r.t.Helper()
	b, err := e2edecrypt.EncryptContent(k.FMK, plain, nil)
	require.NoError(r.t, err)
	return b
}

// save uploads content through the view.
func (r *rig) save(remote, content, expect string) ([]byte, error) {
	r.t.Helper()
	rp, err := cliclient.ParseRemotePath(remote)
	require.NoError(r.t, err)
	local := filepath.Join(r.t.TempDir(), "body")
	require.NoError(r.t, os.WriteFile(local, []byte(content), 0o600))
	return r.view.UploadTo(context.Background(), local, rp.Dir(), rp.Base(), expect)
}

func (r *rig) version(remote string) cliclient.FileVersion {
	r.t.Helper()
	ver, err := r.view.Version(context.Background(), remote)
	require.NoError(r.t, err, remote)
	return ver
}

// read is a whole file, in windows of step bytes.
func (r *rig) read(remote string, step int64) []byte {
	r.t.Helper()
	ver := r.version(remote)
	var out []byte
	for off := int64(0); off < ver.Size; off += step {
		n := min(step, ver.Size-off)
		b, err := r.view.ReadRangeOf(context.Background(), remote, off, n, ver)
		require.NoError(r.t, err, remote)
		require.Len(r.t, b, int(n))
		out = append(out, b...)
	}
	return out
}
