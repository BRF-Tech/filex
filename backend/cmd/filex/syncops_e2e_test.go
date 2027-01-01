package main

// `filex sync do` against a real server in this process: what was renamed and
// moved while nobody was there keeps its versions, its share link, its tags
// and its comments, and a withdrawn grant sends nothing.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/auth"
	authlocal "github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/capability"
	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/filesync"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ondemand"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	syncpkg "github.com/brf-tech/filex/backend/internal/sync"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/versioning"
)

type awayServer struct {
	t       *testing.T
	url     string
	store   db.Store
	st      *model.Storage
	token   string // an administrator's
	down    atomic.Bool
	uploads atomic.Int64
	moves   atomic.Int64 // renames and moves asked for
}

func newAwayServer(t *testing.T) *awayServer {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	sqlDB, store := testutil.NewTestDB(t)
	root := t.TempDir()
	drv := &local.Driver{}
	require.NoError(t, drv.Init(ctx, map[string]any{"root": root}))
	st, err := store.CreateStorage(ctx, &model.Storage{Name: "main", Driver: "local", MountPath: "/data", Enabled: true, RBACEnabled: true,
		ConfigJSON: json.RawMessage(fmt.Sprintf(`{"root":%q}`, filepath.ToSlash(root)))})
	require.NoError(t, err)
	resolver := func(id int64) (storage.Driver, error) {
		if id != st.ID {
			return nil, fmt.Errorf("unknown storage %d", id)
		}
		return drv, nil
	}
	localDrv := authlocal.New(store)
	require.NoError(t, localDrv.Init(ctx, nil))
	auth.SetEnabled([]auth.Driver{localDrv})
	queue := ops.New(sqlDB, resolver)
	require.NoError(t, queue.Migrate(ctx))
	cfg := config.Default()
	cfg.PublicURL = "http://test.local"
	cfg.DataDir = t.TempDir()
	router := api.BuildRouter(&api.Deps{
		Cfg: cfg, Store: store, Worker: syncpkg.New(store), Caps: capability.New(store),
		Share: share.NewService(store), StorageResolver: resolver, LocalAuth: localDrv,
		Ops: queue, ACL: acl.New(store), Versions: versioning.New(store, resolver),
	})
	go queue.Run(ctx)

	s := &awayServer{t: t, store: store, st: st}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.down.Load() {
			// The line is cut: no answer at all.
			if hj, ok := w.(http.Hijacker); ok {
				if c, _, err := hj.Hijack(); err == nil {
					c.Close()
				}
			}
			return
		}
		switch action := r.URL.Query().Get("action"); {
		case action == "upload":
			s.uploads.Add(1)
		case action == "rename", r.URL.Path == "/api/files/move":
			s.moves.Add(1)
		}
		router.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	s.url = srv.URL
	email, pw := testutil.SeedAdmin(t, store)
	s.token = s.login(email, pw)
	return s
}

func (s *awayServer) login(email, pw string) string {
	s.t.Helper()
	var out struct {
		Token string `json:"token"`
	}
	s.call("", http.MethodPost, "/api/auth/login", map[string]string{"email": email, "password": pw}, &out)
	require.NotEmpty(s.t, out.Token)
	return out.Token
}

func (s *awayServer) call(token, method, path string, body, into any) {
	s.t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, s.url+path, bytes.NewReader(raw))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(s.t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	require.Less(s.t, resp.StatusCode, 300, "%s %s: %s", method, path, b)
	if into != nil {
		require.NoError(s.t, json.Unmarshal(b, into), "%s", b)
	}
}

func (s *awayServer) save(remote, body string) {
	s.t.Helper()
	s.call(s.token, http.MethodPost, "/api/files/save-text", map[string]string{"path": remote, "content": body}, nil)
}

func (s *awayServer) folder(parent, name string) {
	s.t.Helper()
	s.call(s.token, http.MethodPost, "/api/files/manager?action=newfolder", map[string]string{"path": parent, "name": name}, nil)
}

// names are a folder's items there, with their catalogue ids.
func (s *awayServer) names(remote string) map[string]int64 {
	s.t.Helper()
	var out struct {
		Files []struct {
			ID       int64  `json:"id"`
			Basename string `json:"basename"`
		} `json:"files"`
	}
	s.call(s.token, http.MethodGet, "/api/files/manager?action=index&path="+url.QueryEscape(remote), nil, &out)
	m := map[string]int64{}
	for _, f := range out.Files {
		m[f.Basename] = f.ID
	}
	return m
}

func (s *awayServer) read(remote string) string {
	s.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, s.url+"/api/files/manager?action=download&path="+url.QueryEscape(remote), nil)
	req.Header.Set("Authorization", "Bearer "+s.token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(s.t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

// belongings is everything that hangs on an item: its versions, share links,
// tags and comments, as the server tells them.
func (s *awayServer) belongings(id int64) string {
	s.t.Helper()
	var out strings.Builder
	var v struct {
		Versions []struct {
			ID int64 `json:"id"`
		} `json:"versions"`
	}
	s.call(s.token, http.MethodGet, fmt.Sprintf("/api/files/versions/?node_id=%d", id), nil, &v)
	fmt.Fprintf(&out, "versions %v; ", v.Versions)
	var c struct {
		Comments []struct {
			ID   int64  `json:"id"`
			Body string `json:"body"`
		} `json:"comments"`
	}
	s.call(s.token, http.MethodGet, fmt.Sprintf("/api/files/comments?node_id=%d", id), nil, &c)
	fmt.Fprintf(&out, "comments %v; ", c.Comments)
	var g map[string]any
	s.call(s.token, http.MethodGet, fmt.Sprintf("/api/files/manager/tags/?node_id=%d", id), nil, &g)
	fmt.Fprintf(&out, "tags %v; ", g["tags"])
	require.NotEmpty(s.t, v.Versions)
	require.NotEmpty(s.t, c.Comments)
	require.NotEmpty(s.t, g["tags"])
	return out.String()
}

type awayClient struct {
	t      *testing.T
	pair   string
	mirror string
	st     *filesync.Store
}

func newAwayClient(t *testing.T, s *awayServer, token, remote string) *awayClient {
	t.Helper()
	home := t.TempDir()
	t.Setenv("FILEX_SYNC_DIR", filepath.Join(home, "sync"))
	t.Setenv("FILEX_CLI_CONFIG", filepath.Join(home, "cli.yaml"))
	t.Setenv("FILEX_UPLOAD_STATE", filepath.Join(home, "uploads"))
	t.Setenv("FILEX_URL", s.url)
	t.Setenv("FILEX_TOKEN", token)
	c := &awayClient{t: t, mirror: filepath.Join(home, "mirror"), st: &filesync.Store{Dir: filepath.Join(home, "sync")}}
	p, err := c.st.AddPair(filesync.Pair{Local: c.mirror, Remote: remote, Account: "t"})
	require.NoError(t, err)
	c.pair = p.ID
	return c
}

func (c *awayClient) sync(stdin string, args ...string) (string, error) {
	cmd := syncCmd()
	out := &syncBuffer{}
	cmd.SetArgs(args)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(out)
	cmd.SetErr(out)
	err := cmd.Execute()
	return out.String(), err
}

func (c *awayClient) run() {
	c.t.Helper()
	out, err := c.sync("", "run", "--quiet")
	require.NoError(c.t, err, "%s", out)
	require.NotContains(c.t, out, c.pair+": list ")
}

// runFails is a pass that did not get past the listing of the server.
func (c *awayClient) runFails() {
	c.t.Helper()
	out, err := c.sync("", "run", "--quiet")
	require.Equal(c.t, 1, exitCode(err), "a script reads it from the exit status: %v\n%s", err, out)
	require.ErrorContains(c.t, err, c.pair)
	require.Contains(c.t, out, c.pair+": ")
}

func (c *awayClient) do(op string) opAnswer {
	c.t.Helper()
	out, err := c.sync(op, "do", c.pair, "--json")
	require.NoError(c.t, err, "%s", out)
	var a opAnswer
	require.NoError(c.t, json.Unmarshal([]byte(out), &a), "%s", out)
	return a
}

func (c *awayClient) pending() pendingList {
	c.t.Helper()
	out, err := c.sync("", "pending", "--json")
	require.NoError(c.t, err, "%s", out)
	var l pendingList
	require.NoError(c.t, json.Unmarshal([]byte(out), &l), "%s", out)
	return l
}

func (c *awayClient) here(rel string) string {
	b, err := os.ReadFile(filepath.Join(c.mirror, filepath.FromSlash(rel)))
	if err != nil {
		return "(" + err.Error() + ")"
	}
	return string(b)
}

func TestOfflineOpsKeepWhatBelongsToAFile(t *testing.T) {
	s := newAwayServer(t)
	s.folder("main://", "proj")
	s.folder("main://proj", "Drafts")
	s.folder("main://proj", "Final")
	for _, f := range []string{"plan.txt", "Drafts/offer.txt", "Drafts/other.txt"} {
		s.save("main://proj/"+f, "first "+f)
		s.save("main://proj/"+f, "second "+f)
	}
	ids := map[string]int64{"plan": s.names("main://proj")["plan.txt"], "offer": s.names("main://proj/Drafts")["offer.txt"]}
	links := map[string]string{}
	for name, id := range ids {
		s.call(s.token, http.MethodPost, "/api/files/comments", map[string]any{"node_id": id, "body": "look at " + name}, nil)
		s.call(s.token, http.MethodPost, "/api/files/manager/tags/", map[string]any{"node_id": id, "tags": []string{"kept"}}, nil)
		var sh struct {
			Token string `json:"token"`
		}
		s.call(s.token, http.MethodPost, "/api/files/share", map[string]any{"node_id": id}, &sh)
		require.NotEmpty(t, sh.Token)
		links[name] = sh.Token
	}
	before := map[string]string{"plan": s.belongings(ids["plan"]), "offer": s.belongings(ids["offer"])}
	t.Logf("plan.txt has %s", before["plan"])

	c := newAwayClient(t, s, s.token, "main://proj")
	c.run()
	require.Equal(t, "second plan.txt", c.here("plan.txt"))
	require.Zero(t, c.pending().Total)
	uploads := s.uploads.Load()

	// ── nobody is there ──
	s.down.Store(true)
	require.True(t, c.do(`{"op":"move","path":"plan.txt","to":"plan 2026.txt"}`).OK)              // a rename
	require.True(t, c.do(`{"op":"move","path":"Drafts/offer.txt","to":"Final/offer v2.txt"}`).OK) // a move
	require.True(t, c.do(`{"op":"move","path":"Drafts","to":"Old drafts"}`).OK)                   // a folder
	require.Equal(t, "name_taken", c.do(`{"op":"move","path":"plan 2026.txt","to":"Final"}`).Code)
	c.runFails()
	l := c.pending()
	require.Equal(t, 3, l.Total, "%+v", l)

	// ── and is again ──
	s.down.Store(false)
	c.run()
	require.Zero(t, c.pending().Total)
	require.EqualValues(t, 3, s.moves.Load())
	require.Equal(t, uploads, s.uploads.Load(), "a rename must not send the content again")
	require.Equal(t, ids["plan"], s.names("main://proj")["plan 2026.txt"])
	require.Equal(t, ids["offer"], s.names("main://proj/Final")["offer v2.txt"])
	require.NotContains(t, s.names("main://proj"), "plan.txt")
	require.NotContains(t, s.names("main://proj"), "Drafts")
	require.Contains(t, s.names("main://proj/Old drafts"), "other.txt")
	for name, id := range ids {
		require.Equal(t, before[name], s.belongings(id), "%s lost something", name)
		var meta struct {
			Share map[string]any `json:"share"`
		}
		s.call("", http.MethodGet, "/api/files/share/"+links[name], nil, &meta)
	}
	c.run()
	require.EqualValues(t, 3, s.moves.Load())
	require.Equal(t, uploads, s.uploads.Load())
}

func TestOfflineOpsMeetAChangedServer(t *testing.T) {
	s := newAwayServer(t)
	s.folder("main://", "proj")
	s.folder("main://proj", "Dir")
	for _, f := range []string{"a.txt", "b.txt", "c.txt", "d.txt"} {
		s.save("main://proj/"+f, f)
	}
	id := s.names("main://proj")["a.txt"]
	c := newAwayClient(t, s, s.token, "main://proj")
	c.run()
	s.down.Store(true)
	require.True(t, c.do(`{"op":"move","path":"a.txt","to":"Dir/x.txt"}`).OK)
	require.True(t, c.do(`{"op":"move","path":"b.txt","to":"b2.txt"}`).OK)
	require.NoError(t, os.WriteFile(filepath.Join(c.mirror, "b2.txt"), []byte("mine"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(c.mirror, "c.txt"), []byte("my c"), 0o600))
	c.runFails()
	s.down.Store(false)
	s.save("main://proj/Dir/x.txt", "somebody's")
	s.save("main://proj/b.txt", "theirs")
	s.save("main://proj/c.txt", "their c")
	c.run()

	require.Equal(t, "somebody's", c.here("Dir/x.txt"))
	require.Equal(t, "a.txt", c.here("Dir/x (2).txt"))
	require.Equal(t, id, s.names("main://proj/Dir")["x (2).txt"])
	require.Equal(t, "mine", s.read("main://proj/b2.txt"))
	require.Equal(t, "my c", s.read("main://proj/c.txt"))
	var copies int
	for name := range s.names("main://proj") {
		if strings.Contains(name, "server copy") {
			copies++
			require.Contains(t, []string{"theirs", "their c"}, s.read("main://proj/"+name))
			require.Equal(t, s.read("main://proj/"+name), c.here(name))
		}
	}
	require.Equal(t, 2, copies, "%v", s.names("main://proj"))
	codes := map[string]int{}
	for _, it := range c.pending().Items {
		require.NotNil(t, it.Problem)
		codes[*it.Problem]++
	}
	require.Equal(t, map[string]int{"name_taken_there": 1, "both_kept": 2}, codes)
	require.True(t, c.do(`{"op":"dismiss"}`).OK)
	require.Zero(t, c.pending().Total)
}

// ⭐ A person whose access was withdrawn meanwhile sends nothing, and loses
// nothing here. One who may only read gets the old name back.
func TestOfflineOpsOfSomebodyWhoMayNot(t *testing.T) {
	s := newAwayServer(t)
	ctx := context.Background()
	s.folder("main://", "Team")
	s.folder("main://Team", "Sub")
	s.save("main://Team/a.txt", "a")
	s.save("main://Team/Sub/s.txt", "s")
	testutil.SeedRegularUser(t, s.store, "ada@test.local", "AdaAdaPass!1")
	ada, err := s.store.GetUserByEmail(ctx, "ada@test.local")
	require.NoError(t, err)
	grant := func(level string) *model.FileGrant {
		g, err := s.store.CreateFileGrant(ctx, &model.FileGrant{StorageID: s.st.ID, PathPrefix: "Team", IsDir: true, UserID: ada.ID, Level: level})
		require.NoError(t, err)
		return g
	}
	grant(model.GrantEditor)
	c := newAwayClient(t, s, s.login("ada@test.local", "AdaAdaPass!1"), "main://Team")
	c.run()

	// Only reading from now on.
	s.down.Store(true)
	require.True(t, c.do(`{"op":"move","path":"a.txt","to":"Sub/b.txt"}`).OK)
	s.down.Store(false)
	g := grant(model.GrantViewer)
	time.Sleep(20 * time.Millisecond)
	_, _ = c.sync("", "run", "--quiet")
	require.Equal(t, "a", c.here("a.txt"), "the old name is back")
	require.Contains(t, s.names("main://Team"), "a.txt")
	l := c.pending()
	require.Equal(t, 1, l.Total, "%+v", l)
	require.Equal(t, "refused_there", *l.Items[0].Problem)
	require.True(t, c.do(`{"op":"dismiss"}`).OK)
	require.Equal(t, "read_only", c.do(`{"op":"move","path":"a.txt","to":"b.txt"}`).Code)
	require.False(t, c.st.LoadAccess(c.pair).Refused)

	// And nothing at all.
	g = grant(model.GrantEditor)
	c.run()
	s.down.Store(true)
	require.True(t, c.do(`{"op":"move","path":"a.txt","to":"b.txt"}`).OK)
	require.NoError(t, os.WriteFile(filepath.Join(c.mirror, "new.txt"), []byte("n"), 0o600))
	s.down.Store(false)
	require.NoError(t, s.store.DeleteFileGrant(ctx, g.ID))
	moves, uploads := s.moves.Load(), s.uploads.Load()
	c.runFails()
	require.True(t, c.st.LoadAccess(c.pair).Refused)
	require.Equal(t, moves, s.moves.Load())
	require.Equal(t, uploads, s.uploads.Load())
	require.Equal(t, "a", c.here("b.txt"))
	require.Equal(t, "s", c.here("Sub/s.txt"))
	require.Contains(t, s.names("main://Team"), "a.txt")
	require.Equal(t, "server_refused", c.do(`{"op":"remove","path":"b.txt"}`).Code)
}

// A folder with something in it that the account may not move or delete: the
// server refuses the folder, and the list says why.
func TestOfflineOpsOnAFolderWithSomethingClosedInIt(t *testing.T) {
	s := newAwayServer(t)
	ctx := context.Background()
	s.folder("main://", "Team")
	for _, d := range []string{"Box", "Dest"} {
		s.folder("main://Team", d)
	}
	s.folder("main://Team/Box", "Closed")
	s.save("main://Team/Box/open.txt", "o")
	s.save("main://Team/Box/Closed/in.txt", "i")
	testutil.SeedRegularUser(t, s.store, "ada@test.local", "AdaAdaPass!1")
	ada, err := s.store.GetUserByEmail(ctx, "ada@test.local")
	require.NoError(t, err)
	_, err = s.store.CreateFileGrant(ctx, &model.FileGrant{StorageID: s.st.ID, PathPrefix: "Team", IsDir: true, UserID: ada.ID, Level: model.GrantEditor})
	require.NoError(t, err)
	role, err := s.store.CreatePermissionRule(ctx, &model.PermissionRule{Name: "Closed", Enabled: true, Permissions: perm.Standard.Strings(),
		Conditions: model.PermRuleConditions{StorageIDs: []int64{s.st.ID}, Paths: []string{"Team/Box/Closed"}},
		Effects:    map[string]string{string(perm.FilesMove): model.PermDeny, string(perm.FilesRename): model.PermDeny, string(perm.FilesDelete): model.PermDeny}})
	require.NoError(t, err)
	require.NoError(t, s.store.SetUserCustomRole(ctx, ada.ID, role.ID))
	perm.Invalidate()
	c := newAwayClient(t, s, s.login("ada@test.local", "AdaAdaPass!1"), "main://Team")
	c.run()
	require.Equal(t, "i", c.here("Box/Closed/in.txt"))
	id := s.names("main://Team")["Box"]

	said := func() []string {
		var out []string
		for _, i := range c.pending().Items {
			code := "waits"
			if i.Problem != nil {
				code = *i.Problem
			}
			out = append(out, i.Path+" "+code)
		}
		return out
	}
	for _, op := range []string{`{"op":"move","path":"Box","to":"Dest/Box"}`, `{"op":"move","path":"Box","to":"Crate"}`} {
		s.down.Store(true)
		require.True(t, c.do(op).OK)
		s.down.Store(false)
		c.run()
		require.Equal(t, []string{"Box refused_there"}, said(), op)
		require.Equal(t, "i", c.here("Box/Closed/in.txt"), op)
		require.Equal(t, id, s.names("main://Team")["Box"], op)
		require.True(t, c.do(`{"op":"dismiss"}`).OK)
		c.run()
		require.Empty(t, said(), op)
	}

	s.down.Store(true)
	done := c.do(`{"op":"remove","path":"Box"}`)
	require.True(t, done.OK)
	require.NoError(t, os.RemoveAll(done.Local))
	c.runFails()
	s.down.Store(false)
	c.run()
	c.run()
	require.Equal(t, "i", c.here("Box/Closed/in.txt"))
	require.NotContains(t, s.names("main://Team/Box"), "open.txt")
	require.Equal(t, []string{"Box/Closed/in.txt delete_refused"}, said())
}

// The refusal of a job whose turn came is a refusal, not something to try
// again for ever.
func TestAJobRefusedAtItsTurnIsRefused(t *testing.T) {
	denied := &cliclient.OpError{Op: &cliclient.Op{Status: "failed", ErrorCode: opDenied}}
	require.ErrorIs(t, refusedErr(denied), filesync.ErrRefused)
	require.ErrorIs(t, odErr(denied), ondemand.ErrRefused)
	require.NotErrorIs(t, odErr(denied), ondemand.ErrTaken)
	taken := &cliclient.OpError{Op: &cliclient.Op{Status: "failed", ErrorCode: "name_taken"}}
	require.ErrorIs(t, odErr(taken), ondemand.ErrTaken)
	require.ErrorIs(t, odErr(taken), ondemand.ErrRefused)
	require.NotErrorIs(t, refusedErr(taken), filesync.ErrRefused)
}

// What waits in a Files On-Demand folder: the queue, what Windows says is new
// or changed, and what the server refused.
func TestPendingInAnOnDemandFolder(t *testing.T) {
	s := newAwayServer(t)
	c := newAwayClient(t, s, s.token, "main://")
	pairs, err := c.st.LoadPairs()
	require.NoError(t, err)
	p := pairs[0]
	p.OnDemand = true
	raw, _ := json.Marshal([]filesync.Pair{p})
	require.NoError(t, os.WriteFile(filepath.Join(c.st.Dir, "pairs.json"), raw, 0o600))
	pairs, err = c.st.LoadPairs()
	require.NoError(t, err)
	require.True(t, pairs[0].OnDemand)
	q, err := ondemand.OpenQueue(odQueuePath(c.st, p.ID))
	require.NoError(t, err)
	require.NoError(t, q.Add(ondemand.Op{Kind: "move", From: "main://a.txt", To: "main://b.txt"}))
	require.NoError(t, q.Add(ondemand.Op{Kind: "remove", From: "main://binned.txt", IfGone: true}))
	require.NoError(t, q.Add(ondemand.Op{Kind: "remove", From: "main://binned.txt"}))
	was := odWaiting
	defer func() { odWaiting = was }()
	odWaiting = func(context.Context, filesync.Pair, func(string) bool) ([]ondemand.Waiting, error) {
		return []ondemand.Waiting{{Remote: "main://b.txt"}, {Remote: "main://Dir/e.txt"}, {Remote: "main://Dir/n.txt", New: true}}, nil
	}
	pr, ok := odProblem(p, ondemand.Event{Code: "ondemand.op_dropped", Err: ondemand.ErrTaken, Params: map[string]any{"kind": "move", "from": "main://x.txt", "to": "main://y.txt"}})
	require.True(t, ok)
	require.NoError(t, c.st.NoteProblem(context.Background(), p, pr))
	_, ok = odProblem(p, ondemand.Event{Code: "ondemand.op_dropped", Err: ondemand.ErrNotFound, Params: map[string]any{"kind": "remove", "from": "main://x.txt"}})
	require.False(t, ok, "gone already is what was wanted")

	var got []string
	for _, i := range c.pending().Items {
		code := ""
		if i.Problem != nil {
			code = *i.Problem
		}
		got = append(got, i.Kind+" "+i.Path+" "+code)
	}
	require.Equal(t, []string{" x.txt name_taken_undone", "move b.txt ", "remove binned.txt ", "changed Dir/e.txt ", "new Dir/n.txt "}, got)
	require.True(t, c.do(`{"op":"dismiss"}`).OK)
	require.Equal(t, 4, c.pending().Total)
}

// A token the server no longer accepts: nothing is sent, nothing goes here.
func TestOfflineOpsOfASignedOutAccount(t *testing.T) {
	s := newAwayServer(t)
	s.folder("main://", "proj")
	s.save("main://proj/a.txt", "a")
	c := newAwayClient(t, s, s.token, "main://proj")
	c.run()
	s.down.Store(true)
	require.True(t, c.do(`{"op":"move","path":"a.txt","to":"b.txt"}`).OK)
	s.down.Store(false)
	t.Setenv("FILEX_TOKEN", "no longer good")
	_, err := c.sync("", "run", "--quiet")
	require.Error(t, err)
	require.Zero(t, s.moves.Load())
	require.Equal(t, "a", c.here("b.txt"))
	require.Equal(t, 1, c.pending().Total)
	t.Setenv("FILEX_TOKEN", s.token)
	c.run()
	require.EqualValues(t, 1, s.moves.Load())
	require.Contains(t, s.names("main://proj"), "b.txt")
}

// The watcher that has the pair, and `sync do` beside it: sent by itself as
// soon as the line is back, whatever the poll interval.
func TestOfflineOpsBesideTheWatcher(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end")
	}
	s := newAwayServer(t)
	s.folder("main://", "proj")
	s.save("main://proj/a.txt", "a")
	id := s.names("main://proj")["a.txt"]
	c := newAwayClient(t, s, s.token, "main://proj")
	out := &syncBuffer{}
	cmd := syncCmd()
	cmd.SetArgs([]string{"run", "--account", "t", "--watch", "2s", "--watch-max", "1h", "--quiet"})
	cmd.SetOut(out)
	cmd.SetErr(out)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- cmd.ExecuteContext(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
		if t.Failed() {
			t.Logf("engine output:\n%s", out.String())
		}
	})
	waitUntil(t, 10*time.Second, "the first pass", func() bool { return c.here("a.txt") == "a" })
	waitUntil(t, 10*time.Second, "the stream", func() bool { return strings.Contains(out.String(), "live: connected") })

	// Online, the watcher holding the pair: the change goes at once.
	require.True(t, c.do(`{"op":"move","path":"a.txt","to":"b.txt"}`).OK)
	waitUntil(t, 10*time.Second, "the rename", func() bool { return s.names("main://proj")["b.txt"] == id })
	require.Equal(t, "a", c.here("b.txt"))

	// Away: the stream is cut too.
	s.down.Store(true)
	require.True(t, c.do(`{"op":"move","path":"b.txt","to":"c.txt"}`).OK)
	time.Sleep(3 * time.Second)
	require.Equal(t, 1, c.pending().Total)
	s.down.Store(false)
	took := waitUntil(t, 90*time.Second, "the rename after the line came back", func() bool { return s.names("main://proj")["c.txt"] == id })
	t.Logf("sent %s after the server was back", took.Round(time.Millisecond))
	require.Zero(t, s.uploads.Load())
}
