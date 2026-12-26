package mountfs

import (
	"bytes"
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/s3"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/testutil/lives3"
	"github.com/brf-tech/filex/backend/internal/versioning"
)

// rig is a whole filex server (the real router, database and local storage)
// with one storage, docs://, and a record of every request it was asked.
// Two file systems over it are two computers with the same server mounted.
type rig struct {
	t     *testing.T
	url   string
	token string
	// drv is docs:// itself: what the server really holds. root is where it
	// is on this machine's disk, or "" when it is on an S3 server (disk).
	drv   storage.Driver
	root  string
	store db.Store
	st    *model.Storage
	sql   *sql.DB // the server's own

	mu  sync.Mutex
	log []string
	// hook sees every request before the server does (nil = nobody).
	hook func(r *http.Request)
}

// s3Env, set to 1, puts docs:// on the S3 server FILEX_TEST_S3_* names
// (lives3): a file there gets a new date when it is renamed, and dates have
// whole seconds. Tests that reach for the disk skip themselves then.
const s3Env = "FILEX_MOUNT_TEST_S3"

func newRig(t *testing.T) *rig { return newRigWith(t, true) }

// newRigWith: versions is whether the server keeps what an overwrite replaces.
func newRigWith(t *testing.T, versions bool) *rig { return newRigOn(t, versions, nil) }

// objects is this machine's disk with an object store's manners: dates have
// whole seconds, a renamed file gets a new one, and the bytes have a name.
type objects struct{ *local.Driver }

func (d objects) Stat(ctx context.Context, p string) (storage.Object, error) {
	o, err := d.Driver.Stat(ctx, p)
	if err != nil || o.Kind == storage.KindDirectory {
		return o, err
	}
	rc, err := d.Driver.Read(ctx, p)
	if err != nil {
		return o, err
	}
	defer rc.Close()
	sum := md5.New()
	if _, err := io.Copy(sum, rc); err != nil {
		return o, err
	}
	o.Mtime, o.Etag = o.Mtime.Truncate(time.Second), hex.EncodeToString(sum.Sum(nil))
	return o, nil
}

func (d objects) List(ctx context.Context, p string) ([]storage.Object, error) {
	all, err := d.Driver.List(ctx, p)
	for i := range all {
		all[i].Mtime = all[i].Mtime.Truncate(time.Second)
	}
	return all, err
}

func (d objects) Move(ctx context.Context, src, dst string) error {
	if err := d.Driver.Move(ctx, src, dst); err != nil {
		return err
	}
	now := time.Now()
	return os.Chtimes(filepath.Join(d.Root(), filepath.FromSlash(dst)), now, now)
}

func (d objects) WalkTree(ctx context.Context, p string, fn func(storage.Object) error) error {
	all, err := d.List(ctx, p)
	if err != nil {
		return err
	}
	for _, o := range all {
		if err := fn(o); err != nil {
			return err
		}
		if o.Kind == storage.KindDirectory {
			if err := d.WalkTree(ctx, o.Path, fn); err != nil {
				return err
			}
		}
	}
	return nil
}

// newObjectRig is newRig on such a store, whatever docs:// is kept on.
func newObjectRig(t *testing.T) *rig {
	t.Helper()
	if os.Getenv(s3Env) == "1" {
		return newRig(t)
	}
	return newRigOn(t, true, func(d storage.Driver) storage.Driver { return objects{d.(*local.Driver)} })
}

func newRigOn(t *testing.T, versions bool, as func(storage.Driver) storage.Driver) *rig {
	t.Helper()
	r := &rig{t: t}
	kind, settings := "local", map[string]any{}
	if os.Getenv(s3Env) == "1" {
		kind, settings = "s3", lives3.Config(t, "keep docs:// on a real S3 server")
		settings["prefix"] = fmt.Sprintf("mountfs-%d-%d/", time.Now().UnixNano(), queues.Add(1))
	} else {
		r.root = t.TempDir()
		settings["root"] = filepath.ToSlash(r.root)
	}
	drv, err := storage.Get(kind)
	if err == nil {
		err = drv.Init(context.Background(), settings)
	}
	if err != nil {
		t.Fatal(err)
	}
	if as != nil {
		drv = as(drv)
	}
	r.drv = drv
	var queue *ops.Service
	ctx, stop := context.WithCancel(context.Background())
	srv, _, store := testutil.NewTestServerWith(t, func(c *config.Config) { c.VersionsOnOverwrite = versions }, func(d *api.Deps) {
		d.StorageResolver = func(int64) (storage.Driver, error) { return drv, nil }
		d.Versions = versioning.New(d.Store, d.StorageResolver)
		d.Ops = ops.New(queueDB(t), d.StorageResolver)
		if err := d.Ops.Migrate(context.Background()); err != nil {
			t.Fatal(err)
		}
		queue = d.Ops
		t.Cleanup(func() { stop(); queue.Stop() })
	})
	// As the server does: the queue runs once the router has wired it.
	go queue.Run(ctx)
	r.store, r.sql = store, testutil.SQLDB(srv)
	config, _ := json.Marshal(settings)
	if r.st, err = store.CreateStorage(context.Background(), &model.Storage{
		Name: "docs", Driver: kind, MountPath: "/data", Enabled: true, ConfigJSON: config,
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
	b, err := r.holds(name)
	if err != nil {
		r.t.Fatalf("%s on the server: %v", name, err)
	}
	return b
}

// holds is onServer for a file that may not be there yet.
func (r *rig) holds(name string) (string, error) {
	rc, err := r.drv.Read(context.Background(), name)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	return string(b), err
}

// disk is where name is on this machine's disk.
func (r *rig) disk(name string) string {
	r.t.Helper()
	if r.root == "" {
		r.t.Skip("needs docs:// on this machine's disk")
	}
	return filepath.Join(r.root, name)
}

// walk calls fn with every file at dir and under it.
func (r *rig) walk(dir string, fn func(name string)) {
	r.t.Helper()
	list, err := r.drv.List(context.Background(), dir)
	if err != nil && dir != ".filex-trash" { // there is none until something is deleted
		r.t.Fatal(err)
	}
	for _, o := range list {
		if name := path.Join(dir, path.Base(o.Path)); o.Kind == storage.KindDirectory {
			r.walk(name, fn)
		} else {
			fn(name)
		}
	}
}

var (
	queueOnce   sync.Once
	queueSchema []string
	queues      atomic.Int64
)

// queueDB is a database with what the job queue reads and writes, and nothing
// else. Migrating a second whole one for every rig took half of each test.
func queueDB(t *testing.T) *sql.DB {
	t.Helper()
	ctx := context.Background()
	queueOnce.Do(func() {
		whole, _ := testutil.NewTestDB(t)
		rows, err := whole.QueryContext(ctx, `SELECT sql FROM sqlite_master WHERE tbl_name IN ('pending_ops', 'op_transfer_steps', 'nodes') AND sql IS NOT NULL ORDER BY type <> 'table'`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			queueSchema = append(queueSchema, s)
		}
	})
	if len(queueSchema) == 0 {
		t.Fatal("no schema of the job queue")
	}
	conn, err := db.MustGet("sqlite").Open(ctx, fmt.Sprintf("file:mountfs_queue_%d?mode=memory&cache=shared", queues.Add(1)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	for _, s := range queueSchema {
		if _, err := conn.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	return conn
}

// node is the server's record of name.
func (r *rig) node(name string) *model.Node {
	r.t.Helper()
	n, err := r.store.GetNodeByPath(context.Background(), r.st.ID, pathkey.Hash(r.st.ID, "/"+name))
	if err != nil || n == nil {
		r.t.Fatalf("no record of %s: %v", name, err)
	}
	return n
}

// history is the content of every version kept of name, the newest first.
func (r *rig) history(name string) []string {
	r.t.Helper()
	list, err := r.store.ListNodeVersions(context.Background(), r.node(name).ID)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, v := range list {
		out = append(out, r.onServer(v.StorageKey))
	}
	return out
}

// trashed is the content of every file in the trash.
func (r *rig) trashed() []string {
	r.t.Helper()
	var out []string
	r.walk(".filex-trash", func(name string) { out = append(out, r.onServer(name)) })
	return out
}

// names is every file of docs://, at any depth, but for the server's own.
func (r *rig) names() []string {
	r.t.Helper()
	var out []string
	r.walk("", func(name string) {
		if !strings.HasPrefix(name, ".") {
			out = append(out, name)
		}
	})
	slices.Sort(out)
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
func later() {
	if os.Getenv(s3Env) == "1" {
		time.Sleep(1100 * time.Millisecond) // a date there has whole seconds
		return
	}
	time.Sleep(20 * time.Millisecond)
}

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

// told collects a mount's notices.
type told struct {
	mu   sync.Mutex
	said []string
}

func (n *told) to(c *Config) {
	c.Notice = func(m string) {
		n.mu.Lock()
		defer n.mu.Unlock()
		n.said = append(n.said, m)
	}
}

func (n *told) all() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.said)
}
