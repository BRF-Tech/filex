// Package mountrig is the server the tests of `filex mount` mount: a whole
// filex server (the real router, database and storage) with one storage,
// docs://.
//
// It knows nothing of internal/mountfs, so that its own tests can use it too.
// Whoever is outside takes internal/mountfs/mounttest, which has the computers.
package mountrig

import (
	"bytes"
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/coedit"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/mountfs/e2etest"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/secretbox"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/s3"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/testutil/lives3"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/versioning"
)

// Rig is one such server, and a record of every request it was asked. Every
// program signed in to it (Client) is one more computer.
type Rig struct {
	T     *testing.T
	URL   string
	Token string

	email, password string
	// Root is where docs:// is on this machine's disk, or "" when it is on an
	// S3 server (Disk).
	Root  string
	Store db.Store
	SQL   *sql.DB // the server's own
	// E2E is docs:// as an encrypted folder (e2etest), nil when it is not one.
	// What the rig says of the server's files is then what they are decrypted.
	E2E *e2etest.Folder
	// Down: every request is refused. Deaf: only the stream of events is.
	Down atomic.Bool
	Deaf atomic.Bool

	drv storage.Driver // docs:// itself: what the server really holds
	st  *model.Storage

	other sync.Once // Program
	their cliclient.Server

	mu    sync.Mutex
	log   []string
	hook  func(http.ResponseWriter, *http.Request) bool
	conns []net.Conn // the connections there are
}

// Options is what is different about a rig.
type Options struct {
	// Versions: the server keeps what an overwrite replaces.
	Versions bool
	// Objects: docs:// has an object store's manners, whatever it is kept on.
	Objects bool
	// CoEdit: files are edited together (internal/coedit).
	CoEdit bool
	// Config changes the server's settings.
	Config func(*config.Config)
}

// s3Env, set to 1, puts docs:// on the S3 server FILEX_TEST_S3_* names
// (lives3): a file there gets a new date when it is renamed, and dates have
// whole seconds. Tests that reach for the disk skip themselves then.
const s3Env = "FILEX_MOUNT_TEST_S3"

// lines keeps the connections of the server, so that they can be cut.
type lines struct {
	net.Listener
	r *Rig
}

func (l *lines) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.r.mu.Lock()
		l.r.conns = append(l.r.conns, c)
		l.r.mu.Unlock()
	}
	return c, err
}

// Cut ends every connection to the server.
func (r *Rig) Cut() {
	r.mu.Lock()
	conns := r.conns
	r.conns = nil
	r.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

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

// New starts a server.
func New(t *testing.T, o Options) *Rig {
	t.Helper()
	r := &Rig{T: t}
	kind, settings := "local", map[string]any{}
	if os.Getenv(s3Env) == "1" {
		kind, settings = "s3", lives3.Config(t, "keep docs:// on a real S3 server")
		settings["prefix"] = fmt.Sprintf("mountrig-%d-%d/", time.Now().UnixNano(), queues.Add(1))
	} else {
		r.Root = t.TempDir()
		settings["root"] = filepath.ToSlash(r.Root)
	}
	drv, err := storage.Get(kind)
	if err == nil {
		err = drv.Init(context.Background(), settings)
	}
	if err != nil {
		t.Fatal(err)
	}
	if disk, ok := drv.(*local.Driver); ok && o.Objects {
		drv = objects{disk}
	}
	r.drv, r.E2E = drv, e2etest.In(t, drv)
	var queue *ops.Service
	ctx, stop := context.WithCancel(context.Background())
	srv, _, store := testutil.NewTestServerWith(t, func(c *config.Config) {
		c.VersionsOnOverwrite = o.Versions
		if o.Config != nil {
			o.Config(c)
		}
	}, func(d *api.Deps) {
		d.StorageResolver = func(int64) (storage.Driver, error) { return drv, nil }
		d.Versions = versioning.New(d.Store, d.StorageResolver)
		d.Trash = trash.New(d.Store, d.StorageResolver, nil)
		d.Ops = ops.New(queueDB(t), d.StorageResolver)
		if err := d.Ops.Migrate(context.Background()); err != nil {
			t.Fatal(err)
		}
		queue = d.Ops
		if o.CoEdit {
			box, err := secretbox.New("0123456789abcdef0123456789abcdef")
			if err != nil {
				t.Fatal(err)
			}
			d.CoEdit = coedit.New(coedit.Options{Store: d.Store, BlobDir: t.TempDir(), Keys: box})
		}
		t.Cleanup(func() { stop(); queue.Stop() })
	})
	// As the server does: the queue runs once the router has wired it.
	go queue.Run(ctx)
	r.Store, r.SQL = store, testutil.SQLDB(srv)
	config, _ := json.Marshal(settings)
	open := false // to every account of the test
	if r.st, err = store.CreateStorage(context.Background(), &model.Storage{
		Name: "docs", Driver: kind, MountPath: "/data", Enabled: true, ConfigJSON: config, RBACEnabled: model.RBACEnabledFor(&open),
	}); err != nil {
		t.Fatal(err)
	}
	front := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
		if hook != nil && hook(w, req) {
			return
		}
		if r.Down.Load() || (r.Deaf.Load() && strings.Contains(req.URL.Path, "/ws")) {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		srv.Config.Handler.ServeHTTP(w, req)
	}))
	front.Listener = &lines{Listener: front.Listener, r: r}
	front.Start()
	t.Cleanup(func() { r.Cut(); front.Close() })
	r.URL = front.URL

	r.email, r.password = testutil.SeedAdmin(t, store)
	r.Token = r.SignIn()
	return r
}

// SignIn is a new session of the rig's account.
func (r *Rig) SignIn() string {
	r.T.Helper()
	body, _ := json.Marshal(map[string]string{"email": r.email, "password": r.password})
	resp, err := http.Post(r.URL+"/api/auth/login", "application/json", bytes.NewReader(body))
	if err != nil {
		r.T.Fatal(err)
	}
	defer resp.Body.Close()
	var answer struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil || answer.Token == "" {
		r.T.Fatalf("sign in: status %d, %v", resp.StatusCode, err)
	}
	return answer.Token
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Hook sees every request before the server does, and answers it when it
// returns true. nil ends it.
func (r *Rig) Hook(h func(http.ResponseWriter, *http.Request) bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hook = h
}

// Client is one more program signed in to the server.
func (r *Rig) Client() *cliclient.Client {
	c := cliclient.New(cliclient.Conn{URL: r.URL, Token: r.Token})
	c.ResumeDir = r.T.TempDir()
	return c
}

// Program is one program signed in to the server, the same one each time, who
// has the password when docs:// is encrypted.
func (r *Rig) Program() cliclient.Server {
	r.T.Helper()
	r.other.Do(func() {
		c := r.Client()
		// A connection for each request: Cut would end one it goes on with.
		c.HTTP = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
		r.their = c
		if r.E2E != nil {
			r.their = r.E2E.View(r.T, r.their, r.T.TempDir())
		}
	})
	return r.their
}

// Put writes a file into the storage past filex, as it is.
func (r *Rig) Put(name string, b []byte) {
	r.T.Helper()
	must(r.T, r.drv.(storage.Writer).Write(context.Background(), name, bytes.NewReader(b), int64(len(b))))
}

// Stored is Holds without a word on encryption: the bytes as they are.
func (r *Rig) Stored(name string) ([]byte, error) { return (*e2etest.Folder)(nil).Read(r.drv, name) }

// Save writes name through the API, as the web app or another computer does.
func (r *Rig) Save(name, content string) {
	r.T.Helper()
	tmp := filepath.Join(r.T.TempDir(), "body")
	must(r.T, os.WriteFile(tmp, []byte(content), 0o600))
	to, err := cliclient.ParseRemotePath("docs://" + name)
	must(r.T, err)
	as := r.Program()
	r.E2E.Dirs(r.T, as, to.Dir())
	_, err = as.UploadTo(context.Background(), tmp, to.Dir(), to.Base(), "")
	must(r.T, err)
}

// Holds is what the server's storage has under name, if anything.
func (r *Rig) Holds(name string) (string, error) {
	b, err := r.E2E.Read(r.drv, name)
	return string(b), err
}

// OnServer is Holds for a file that has to be there.
func (r *Rig) OnServer(name string) string {
	r.T.Helper()
	b, err := r.Holds(name)
	if err != nil {
		r.T.Fatalf("%s on the server: %v", name, err)
	}
	return b
}

// Arrives waits until the server has content under name.
func (r *Rig) Arrives(name, content string) {
	r.T.Helper()
	WaitFor(r.T, name+" on the server", func() bool { got, _ := r.Holds(name); return got == content })
}

// Disk is where name is on this machine's disk.
func (r *Rig) Disk(name string) string {
	r.T.Helper()
	if r.Root == "" {
		r.T.Skip("needs docs:// on this machine's disk")
	}
	return filepath.Join(r.Root, r.E2E.At(name))
}

// walk calls fn with every file at dir and under it.
func (r *Rig) walk(dir string, fn func(name string)) {
	r.T.Helper()
	err := r.E2E.Walk(r.drv, dir, fn)
	if err != nil && dir != ".filex-trash" { // there is none until something is deleted
		r.T.Fatal(err)
	}
}

// Names is every file of docs://, at any depth, but for the server's own.
func (r *Rig) Names() []string {
	r.T.Helper()
	var out []string
	r.walk("", func(name string) {
		if !strings.HasPrefix(name, ".filex") && !strings.HasPrefix(name, ".versions/") {
			out = append(out, name)
		}
	})
	slices.Sort(out)
	return out
}

// Node is the server's record of name.
func (r *Rig) Node(name string) *model.Node {
	r.T.Helper()
	n, err := r.Store.GetNodeByPath(context.Background(), r.st.ID, pathkey.Hash(r.st.ID, "/"+r.E2E.At(name)))
	if err != nil || n == nil {
		r.T.Fatalf("no record of %s: %v", name, err)
	}
	return n
}

// History is the content of every version kept of name, the newest first.
func (r *Rig) History(name string) []string {
	r.T.Helper()
	list, err := r.Store.ListNodeVersions(context.Background(), r.Node(name).ID)
	must(r.T, err)
	var out []string
	for _, v := range list {
		out = append(out, r.OnServer(v.StorageKey))
	}
	return out
}

// Trashed is the content of every deleted file.
func (r *Rig) Trashed() []string {
	r.T.Helper()
	var out []string
	r.walk(".filex-trash", func(name string) { out = append(out, r.OnServer(name)) })
	return out
}

// Asked runs fn and answers the requests it cost.
func (r *Rig) Asked(fn func()) []string {
	r.mu.Lock()
	from := len(r.log)
	r.mu.Unlock()
	fn()
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.log[from:])
}

// Pattern is n bytes that differ from one tag to another at every offset.
func Pattern(tag string, n int) string {
	line := tag + strings.Repeat(tag, 62/len(tag)+1)[:63-len(tag)] + "\n"
	return strings.Repeat(line, n/len(line)+1)[:n]
}

// Later waits past the moment in which two saves could carry one date.
func Later() {
	if os.Getenv(s3Env) == "1" {
		time.Sleep(1100 * time.Millisecond) // a date there has whole seconds
		return
	}
	time.Sleep(20 * time.Millisecond)
}

// Same says where two contents part, rather than printing both.
func Same(t *testing.T, what, got, want string) {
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

// WaitFor polls until ok: what a close does can be there a moment later.
func WaitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Errorf("timed out: %s", what)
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
