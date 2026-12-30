package handlers_test

import (
	"context"
	"database/sql"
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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth"
	apitoken "github.com/brf-tech/filex/backend/internal/auth/drivers/apitoken"
	authlocal "github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/capability"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/history"
	"github.com/brf-tech/filex/backend/internal/identitystore"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/recovery"
	"github.com/brf-tech/filex/backend/internal/rules"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	syncpkg "github.com/brf-tech/filex/backend/internal/sync"
	"github.com/brf-tech/filex/backend/internal/tenantstore"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
	"github.com/brf-tech/filex/backend/internal/trash"
)

// ruleFix is a running filex with two tenants, whose rules' clock the test
// moves.
//
// ⚠ The protection period is 0 in every one of these tests: the journal is
// then written for the rules alone.
type ruleFix struct {
	t            *testing.T
	URL          string
	Store        db.Store
	SQL          *sql.DB
	Ops          *ops.Service
	ACL          *acl.Resolver
	Drivers      func(int64) (storage.Driver, error)
	Worker       *syncpkg.Worker
	Engine       *rules.Service
	Switches     *rules.Switches
	St, St2, StB *model.Storage
	Root, Root2  string
	ProvA        int64
	User         int64
	A, B         *http.Client
	Admin, Super *http.Client

	offset time.Duration
	mu     sync.Mutex
	sent   []notify.Event
}

type ruleSink struct {
	notify.Service
	f *ruleFix
}

func (s *ruleSink) Send(ctx context.Context, ev notify.Event) (int64, error) {
	s.f.mu.Lock()
	s.f.sent = append(s.f.sent, ev)
	s.f.mu.Unlock()
	return s.Service.Send(ctx, ev)
}

func newRuleFix(t *testing.T, tweak ...func(*config.Config)) *ruleFix {
	t.Helper()
	ctx := context.Background()
	sqlDB, raw := testutil.NewTestDB(t)
	accounting := quotastore.New(history.New(raw))
	store := db.Store(identitystore.New(accounting))
	f := &ruleFix{t: t, Store: store, SQL: sqlDB, Root: t.TempDir(), Root2: t.TempDir(), Switches: &rules.Switches{}}
	require.NoError(t, store.UpsertSetting(ctx, recovery.SettingKey, "0"))

	drvs := map[int64]storage.Driver{}
	mk := func(name, root string) *model.Storage {
		drv := &local.Driver{}
		require.NoError(t, drv.Init(ctx, map[string]any{"root": root}))
		st, err := store.CreateStorage(ctx, &model.Storage{Name: name, Driver: "local", MountPath: "/" + name, Enabled: true,
			ConfigJSON: json.RawMessage(`{"root":"` + strings.ReplaceAll(root, `\`, `\\`) + `"}`)})
		require.NoError(t, err)
		drvs[st.ID] = drv
		return st
	}
	f.St, f.St2, f.StB = mk("alpha", f.Root), mk("archive", f.Root2), mk("bravo", t.TempDir())
	resolver := func(id int64) (storage.Driver, error) {
		if d := drvs[id]; d != nil {
			return d, nil
		}
		return nil, fmt.Errorf("unknown storage id %d", id)
	}
	provA, adminEmail, adminPass := seedTenant(t, store, "alpha", "admin@alpha.test", false)
	provB, _, _ := seedTenant(t, store, "bravo", "admin@bravo.test", false)
	_, superEmail, superPass := seedTenant(t, store, "platform", "super@platform.test", true)
	f.ProvA = provA
	require.NoError(t, store.LinkProviderStorage(ctx, provA, f.St.ID))
	require.NoError(t, store.LinkProviderStorage(ctx, provA, f.St2.ID))
	require.NoError(t, store.LinkProviderStorage(ctx, provB, f.StB.ID))
	f.User = seedUserIn(t, store, provA, "member@alpha.test")
	seedUserIn(t, store, provB, "member@bravo.test")

	f.Ops, f.Drivers = ops.New(sqlDB, resolver), resolver
	require.NoError(t, f.Ops.Migrate(ctx))
	f.Ops.SetSync(handlers.NewManager(store, resolver))
	localDrv := authlocal.New(store)
	require.NoError(t, localDrv.Init(ctx, nil))
	auth.SetEnabled([]auth.Driver{localDrv})
	cfg := config.Default()
	cfg.PublicURL = "http://test.local"
	cfg.MultiTenant = true
	for _, x := range tweak {
		x(&cfg)
	}
	scoped := tenantstore.New(store)
	f.Worker = syncpkg.New(store)
	notifSvc := notify.New(store, notify.Config{})
	t.Cleanup(notifSvc.Stop)
	deps := &api.Deps{
		Cfg: cfg, Store: scoped, Quota: accounting.Quota(), ACL: acl.New(scoped),
		Worker: f.Worker, Caps: capability.New(store), Share: share.NewService(store),
		StorageResolver: resolver, Ops: f.Ops, LocalAuth: localDrv, RuleSwitches: f.Switches,
		Trash: trash.New(store, resolver, accounting.Quota()), Notify: &ruleSink{Service: notifSvc, f: f},
	}
	srv := httptest.NewServer(api.BuildRouter(deps))
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); f.Ops.Run(runCtx) }()
	t.Cleanup(func() {
		cancel()
		f.Ops.Stop()
		<-done
		srv.Close()
	})
	f.URL, f.ACL = srv.URL, deps.ACL
	f.Engine = deps.RuleEngine.Twin(f.now)
	f.A = mtLogin(t, srv, "alpha", "member@alpha.test", mtUserPass)
	f.B = mtLogin(t, srv, "bravo", "member@bravo.test", mtUserPass)
	f.Admin = mtLogin(t, srv, "alpha", adminEmail, adminPass)
	f.Super = mtLogin(t, srv, "", superEmail, superPass)
	for _, dir := range []string{"Inbox", "Done"} {
		f.mkdir("alpha://", dir)
	}
	f.mkdir("archive://", "In")
	return f
}

func (f *ruleFix) now() time.Time { return time.Now().Add(f.offset) }

func (f *ruleFix) mkdir(at, name string) {
	f.t.Helper()
	code, raw := doReq(f.t, f.A, http.MethodPost, f.URL+"/api/files/manager?action=newfolder", map[string]any{"path": at, "name": name})
	require.Equal(f.t, http.StatusOK, code, string(raw))
}

func (f *ruleFix) upload(dir, name, content string) {
	f.t.Helper()
	code, raw := uploadMultipart(f.t, f.A, f.URL+"/api/files/manager?action=upload", dir, name, content)
	require.Equal(f.t, http.StatusOK, code, string(raw))
}

// tick moves the clock and lets the engine look and work, once.
func (f *ruleFix) tick(by time.Duration) {
	f.t.Helper()
	f.offset += by
	f.pass(f.Engine)
}

func (f *ruleFix) pass(e *rules.Service) {
	f.t.Helper()
	require.NoError(f.t, e.Collect(context.Background()))
	_, err := e.Work(context.Background())
	require.NoError(f.t, err)
	f.jobs()
}

// jobs waits for the queue to be empty.
func (f *ruleFix) jobs() {
	f.t.Helper()
	require.Eventually(f.t, func() bool {
		return f.count(`SELECT COUNT(*) FROM pending_ops WHERE status IN ('pending','running')`) == 0
	}, 20*time.Second, 10*time.Millisecond, "the queue is not empty")
}

func (f *ruleFix) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	require.NoError(f.t, f.SQL.QueryRow(q, args...).Scan(&n))
	return n
}

// settle runs the engine until nothing is open: from now, half a minute at a
// time.
func (f *ruleFix) settle() {
	f.t.Helper()
	f.offset = 0
	f.tick(0)
	for i := 0; i < 15 && f.count(`SELECT COUNT(*) FROM file_rule_runs WHERE state IN ('waiting','running')`) > 0; i++ {
		f.tick(31 * time.Second)
	}
}

type ruleAns struct {
	Error   string    `json:"error"`
	Code    string    `json:"code"`
	Message string    `json:"message"`
	Rule    ruleOut   `json:"rule"`
	Rules   []ruleOut `json:"rules"`
	Allowed bool      `json:"allowed"`
	Enabled bool      `json:"enabled"`
	Waiting int       `json:"waiting"`
	Total   int       `json:"total"`
	Size    int64     `json:"size"`
	Hidden  int       `json:"hidden"`
	Capped  bool      `json:"capped"`
	Matches []struct {
		Path    string `json:"path"`
		Actions []struct {
			Type string `json:"type"`
			Dest string `json:"dest"`
		} `json:"actions"`
	} `json:"matches"`
	Runs []ruleRunOut `json:"runs"`
	Next int64        `json:"next"`
}

type ruleRunOut struct {
	Path, State, Code, Message, Dest string
}

type ruleOut struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Status   string `json:"status"`
	Enabled  bool   `json:"enabled"`
	Revision int    `json:"revision"`
	Deletes  bool   `json:"deletes"`
	Trigger  struct {
		Folder string `json:"folder"`
	} `json:"trigger"`
	Paused *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"paused"`
	Approval *struct {
		State     string `json:"state"`
		Note      string `json:"note"`
		DecidedBy string `json:"decided_by"`
	} `json:"approval"`
	Runs    int64  `json:"runs"`
	Files   int64  `json:"files"`
	Failed  int64  `json:"failed"`
	NextRun string `json:"next_run"`
	LastRun *struct {
		State string `json:"state"`
	} `json:"last_run"`
	Owner *struct {
		Name   string `json:"name"`
		Tenant string `json:"tenant"`
	} `json:"owner"`
	Decidable bool `json:"decidable"`
}

func (f *ruleFix) ask(c *http.Client, status int, method, p string, body any) ruleAns {
	f.t.Helper()
	got, raw := doReq(f.t, c, method, f.URL+p, body)
	require.Equal(f.t, status, got, "%s %s: %s", method, p, raw)
	var a ruleAns
	if len(raw) > 0 {
		require.NoError(f.t, json.Unmarshal(raw, &a), string(raw))
	}
	if status >= 400 {
		assert.NotEmpty(f.t, a.Message, "a refusal says why: %s", raw)
	}
	return a
}

type obj = map[string]any

func arriveIn(folder string, acts ...obj) obj {
	return obj{"name": "Rule", "trigger": obj{"type": "arrive", "folder": folder}, "actions": acts}
}

func everyDay(folder string, acts ...obj) obj {
	return obj{"name": "Nightly", "trigger": obj{"type": "schedule", "folder": folder, "every": "day", "at": "03:00", "time_zone": "Europe/Istanbul"}, "actions": acts}
}

func with(rule obj, k string, v any) obj {
	out := obj{}
	for a, b := range rule {
		out[a] = b
	}
	out[k] = v
	return out
}

var (
	toTrash   = obj{"type": "trash"}
	tellMe    = obj{"type": "notify"}
	copyDone  = obj{"type": "copy", "folder": "alpha://Done"}
	moveDone  = obj{"type": "move", "folder": "alpha://Done"}
	tagUrgent = obj{"type": "tag", "tags": []obj{{"name": "urgent", "kind": "team"}}}
)

func (f *ruleFix) create(rule obj) ruleOut {
	f.t.Helper()
	return f.ask(f.A, http.StatusCreated, http.MethodPost, "/api/files/rules", rule).Rule
}

func (f *ruleFix) mine(id int64) ruleOut {
	f.t.Helper()
	for _, r := range f.ask(f.A, http.StatusOK, http.MethodGet, "/api/files/rules", nil).Rules {
		if r.ID == id {
			return r
		}
	}
	f.t.Fatalf("no rule %d", id)
	return ruleOut{}
}

func (f *ruleFix) runs(id int64) []ruleRunOut {
	f.t.Helper()
	return f.ask(f.A, http.StatusOK, http.MethodGet, fmt.Sprintf("/api/files/rules/%d/runs", id), nil).Runs
}

func (f *ruleFix) approve(r ruleOut) ruleOut {
	f.t.Helper()
	return f.ask(f.Admin, http.StatusOK, http.MethodPost, fmt.Sprintf("/api/admin/rules/%d/approve", r.ID), obj{"revision": r.Revision}).Rule
}

func (f *ruleFix) act(r ruleOut, what string) ruleOut {
	f.t.Helper()
	return f.ask(f.A, http.StatusOK, http.MethodPost, fmt.Sprintf("/api/files/rules/%d/%s", r.ID, what), nil).Rule
}

func (f *ruleFix) events(what notify.EventType) []notify.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []notify.Event
	for _, ev := range f.sent {
		if ev.Event == what {
			out = append(out, ev)
		}
	}
	return out
}

func ruleFiles(t *testing.T, root, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(filepath.Join(root, dir))
	require.NoError(t, err)
	out := []string{}
	for _, e := range list {
		if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	return out
}

// ── the four traps ───────────────────────────────────────────────────────────

// Trap 1. The protection period is off in this fixture, so the journal would
// not be written, and every way in passes the journal.
func TestRules_EveryWayInStartsARuleOnce_WithTheProtectionPeriodOff(t *testing.T) {
	f := newRuleFix(t)
	ctx := context.Background()
	require.Zero(t, recovery.Days(ctx, f.Store))
	f.upload("alpha://Inbox", "before.txt", "was here first")
	require.Zero(t, f.count(`SELECT COUNT(*) FROM file_changes`), "fixture check: nothing is journalled without a rule")

	r := f.create(arriveIn("alpha://Inbox", copyDone))
	require.Equal(t, "on", r.Status)

	f.upload("alpha://Inbox", "web.txt", "web")
	req, err := http.NewRequest(http.MethodPut, f.URL+"/dav/alpha/Inbox/dav.txt", strings.NewReader("dav"))
	require.NoError(t, err)
	tok := issueToken(t, f.Store, f.User, fullScopes, nil)
	req.SetBasicAuth("member@alpha.test", tok)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	mcpTool(t, f.URL, tok, "file_write", `{"path":"alpha://Inbox/ai.txt","content":"ai"}`)

	f.settle()
	assert.ElementsMatch(t, []string{"web.txt", "dav.txt", "ai.txt"}, ruleFiles(t, f.Root, "Done"), "each once, and not what was there before the rule")
	assert.Len(t, ruleFiles(t, f.Root, "Inbox"), 4)
	f.settle()
	assert.Len(t, ruleFiles(t, f.Root, "Done"), 3, "read again, they are not taken again")
	got := f.mine(r.ID)
	assert.EqualValues(t, 3, got.Files)
	assert.Equal(t, "done", got.LastRun.State)
}

// A file put on the storage itself, found by the scan.
func TestRules_AFileTheScanFindsIsAnArrival(t *testing.T) {
	f := newRuleFix(t)
	ctx := context.Background()
	st, err := f.Store.GetStorage(ctx, f.St.ID)
	require.NoError(t, err)
	st.SyncMode = model.SyncModeOnDemand
	require.NoError(t, f.Store.UpdateStorage(ctx, st))
	require.NoError(t, f.Worker.AddStorage(ctx, st))
	t.Cleanup(f.Worker.Stop)
	scan := func() {
		t.Helper()
		before := f.count(`SELECT COUNT(*) FROM sync_runs WHERE status <> 'running'`)
		require.NoError(t, f.Worker.Trigger(ctx, st.ID))
		require.Eventually(t, func() bool { return f.count(`SELECT COUNT(*) FROM sync_runs WHERE status <> 'running'`) > before }, 10*time.Second, 10*time.Millisecond)
	}
	put := func(name string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(f.Root, "Inbox", name), []byte(name), 0o644))
	}
	put("old.txt")
	r := f.create(arriveIn("alpha://Inbox", moveDone))
	scan()
	f.settle()
	require.Empty(t, f.runs(r.ID), "the first scan of a storage finds what was there")
	put("new.txt")
	scan()
	scan()
	f.settle()
	assert.Equal(t, []string{"new.txt"}, ruleFiles(t, f.Root, "Done"))
	assert.Len(t, f.runs(r.ID), 1)
}

// Trap 2. ops.SubmitTo asks nobody: what the owner may not do any more, the
// rule does not do, though it is saved.
func TestRules_ARuleHasThePermissionItsOwnerHasNow(t *testing.T) {
	deny := func(perms ...string) func(f *ruleFix) {
		return func(f *ruleFix) {
			m := map[string]string{}
			for _, p := range perms {
				m[p] = model.PermDeny
			}
			require.NoError(f.t, f.Store.SetUserPermissionOverrides(context.Background(), f.User, m, nil))
		}
	}
	storageSet := func(change func(*model.Storage)) func(f *ruleFix) {
		return func(f *ruleFix) {
			st, err := f.Store.GetStorage(context.Background(), f.St.ID)
			require.NoError(f.t, err)
			change(st)
			require.NoError(f.t, f.Store.UpdateStorage(context.Background(), st))
		}
	}
	for _, c := range []struct {
		name   string
		act    obj
		lose   func(f *ruleFix)
		code   string
		paused bool
	}{
		{"a move without the right to move", moveDone, deny("files.move"), rules.CodeNoAccess, false},
		{"a copy without the right to create", copyDone, deny("files.create"), rules.CodeNoAccess, false},
		{"tags without the right to tag", tagUrgent, deny("files.tag"), rules.CodeNoAccess, false},
		{"a storage taken from the tenant", copyDone, func(f *ruleFix) {
			require.NoError(f.t, f.Store.UnlinkProviderStorage(context.Background(), f.ProvA, f.St.ID))
		}, rules.CodeNoAccess, true},
		{"a storage with grants, and none for the owner", copyDone, storageSet(func(s *model.Storage) { s.RBACEnabled = true }), rules.CodeNoAccess, true},
		{"a storage switched off", copyDone, storageSet(func(s *model.Storage) { s.Enabled = false }), rules.CodeNoAccess, true},
		{"a storage made read-only", copyDone, storageSet(func(s *model.Storage) { s.ReadOnly = true }), rules.CodeReadOnly, false},
		{"an account switched off", copyDone, func(f *ruleFix) {
			require.NoError(f.t, f.Store.SetUserEnabled(context.Background(), f.User, false))
		}, rules.CodeOwnerInactive, true},
		{"an account deleted", copyDone, func(f *ruleFix) {
			require.NoError(f.t, f.Store.DeleteUser(context.Background(), f.User))
		}, rules.CodeOwnerInactive, true},
		{"an account of another tenant now", copyDone, func(f *ruleFix) {
			p, err := f.Store.GetProviderBySlug(context.Background(), "bravo")
			require.NoError(f.t, err)
			require.NoError(f.t, f.Store.SetUserProvider(context.Background(), f.User, p.ID, ""))
		}, rules.CodeNoAccess, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newRuleFix(t)
			r := f.create(arriveIn("alpha://Inbox", c.act))
			f.upload("alpha://Inbox", "a.txt", "a")
			f.tick(0) // taken up
			require.Equal(t, 1, f.count(`SELECT COUNT(*) FROM file_rule_runs`))
			c.lose(f)
			for i := 0; i < 4; i++ {
				f.tick(31 * time.Second)
			}
			assert.Empty(t, ruleFiles(t, f.Root, "Done"))
			assert.Equal(t, []string{"a.txt"}, ruleFiles(t, f.Root, "Inbox"))
			assert.Zero(t, f.count(`SELECT COUNT(*) FROM pending_ops`), "nothing was put on the queue")
			row, err := f.Store.GetFileRule(context.Background(), r.ID)
			require.NoError(t, err)
			runs, err := f.Store.ListFileRuleRuns(context.Background(), r.ID, 0, 10)
			require.NoError(t, err)
			require.Len(t, runs, 1)
			assert.Equal(t, c.code, runs[0].Code)
			if !c.paused {
				assert.Equal(t, model.RuleRunFailed, runs[0].State)
				assert.Empty(t, row.PausedCode)
				return
			}
			assert.Equal(t, c.code, row.PausedCode, "a rule nobody stands behind stops")
			if ev := f.events(notify.EventRulePaused); assert.Len(t, ev, 1, "and its owner is told") {
				assert.Equal(t, r.ID, ev[0].Meta["rule_id"])
			}
			// Where the administrators see it.
			seen := f.ask(f.Super, http.StatusOK, http.MethodGet, "/api/admin/rules", nil).Rules
			require.Len(t, seen, 1)
			assert.Equal(t, "paused", seen[0].Status)
			require.NotNil(t, seen[0].Paused)
			assert.Equal(t, c.code, seen[0].Paused.Code)
			assert.NotEmpty(t, seen[0].Paused.Message)
			assert.NotEmpty(t, seen[0].Owner.Name)
		})
	}
}

// Trap 3. Two rules that hand each other files do it once, and a rule whose
// destination it watches is not saved.
// The right goes between the queueing and the job's turn: the queue asks again
// (JobGuard), and the history says what is missing, not "it failed".
func TestRules_ARightLostWhileTheJobWaits(t *testing.T) {
	f := newRuleFix(t)
	guard := handlers.JobGuard(f.ACL, f.Store, f.Drivers)
	f.Ops.SetPermissionGuard(func(ctx context.Context, op *ops.Op) func(src, dst string) error {
		assert.NoError(t, f.Store.SetUserPermissionOverrides(ctx, f.User, map[string]string{"files.move": model.PermDeny}, nil))
		return guard(ctx, op)
	})
	r := f.create(arriveIn("alpha://Inbox", obj{"type": "move", "folder": "archive://In"}))
	f.upload("alpha://Inbox", "a.txt", "a")
	for i := 0; i < 8; i++ {
		f.tick(31 * time.Second)
	}
	assert.Equal(t, []string{"a.txt"}, ruleFiles(t, f.Root, "Inbox"))
	assert.Empty(t, ruleFiles(t, f.Root2, "In"))
	require.Equal(t, 1, f.count(`SELECT COUNT(*) FROM pending_ops WHERE status = 'failed'`))
	if runs := f.runs(r.ID); assert.Len(t, runs, 1) {
		assert.Equal(t, "failed", runs[0].State)
		assert.Equal(t, rules.CodeNoAccess, runs[0].Code)
	}
}

func TestRules_WhatARuleDoesStartsNoRule(t *testing.T) {
	f := newRuleFix(t)
	there := f.create(arriveIn("alpha://Inbox", moveDone))
	back := f.create(arriveIn("alpha://Done", obj{"type": "move", "folder": "alpha://Inbox"}))
	f.upload("alpha://Inbox", "ball.txt", "ball")
	for i := 0; i < 3; i++ {
		f.settle()
	}
	assert.Equal(t, []string{"ball.txt"}, ruleFiles(t, f.Root, "Done"))
	assert.Len(t, f.runs(there.ID), 1)
	assert.Empty(t, f.runs(back.ID))
	assert.Equal(t, 1, f.count(`SELECT COUNT(*) FROM file_changes WHERE rule_id = ? AND rule_run_id > 0`, there.ID), "the journal says whose change it was")

	// A person's move does start one.
	code, raw := doReq(t, f.A, http.MethodPost, f.URL+"/api/files/ops", obj{"kind": "move", "storage_id": f.St.ID, "sources": []string{"Done/ball.txt"}, "dest": "/"})
	require.Less(t, code, 300, string(raw))
	f.jobs()
	code, raw = doReq(t, f.A, http.MethodPost, f.URL+"/api/files/ops", obj{"kind": "move", "storage_id": f.St.ID, "sources": []string{"ball.txt"}, "dest": "Done/"})
	require.Less(t, code, 300, string(raw))
	f.jobs()
	f.settle()
	assert.Len(t, f.runs(back.ID), 1)
	assert.Equal(t, []string{"ball.txt"}, ruleFiles(t, f.Root, "Inbox"))

	f.mkdir("alpha://Inbox", "Sub")
	deep := arriveIn("alpha://Inbox", obj{"type": "copy", "folder": "alpha://Inbox/Sub"})
	deep["trigger"].(obj)["subfolders"] = true
	assert.Equal(t, "file_rule_dest_inside_source", f.ask(f.A, http.StatusBadRequest, http.MethodPost, "/api/files/rules", deep).Error)
	assert.Equal(t, "file_rule_dest_inside_source", f.ask(f.A, http.StatusBadRequest, http.MethodPost, "/api/files/rules",
		arriveIn("alpha://Inbox", obj{"type": "copy", "folder": "alpha://Inbox"})).Error)
}

// A folder moved so that a rule's destination comes to lie in what it watches.
func TestRules_ADestinationMovedIntoTheFolderStopsTheRule(t *testing.T) {
	f := newRuleFix(t)
	rule := arriveIn("alpha://Inbox", copyDone)
	rule["trigger"].(obj)["subfolders"] = true
	r := f.create(rule)
	code, raw := doReq(t, f.A, http.MethodPost, f.URL+"/api/files/ops", obj{"kind": "move", "storage_id": f.St.ID, "sources": []string{"Done"}, "dest": "Inbox/"})
	require.Less(t, code, 300, string(raw))
	f.jobs()
	f.upload("alpha://Inbox", "a.txt", "a")
	f.settle()
	assert.Empty(t, ruleFiles(t, f.Root, "Inbox/Done"))
	assert.Equal(t, rules.CodeDestInside, f.mine(r.ID).Paused.Code)
}

// Trap 4: two servers, one database.
func TestRules_TwoServersRunAnArrivalAndADueTimeOnce(t *testing.T) {
	f := newRuleFix(t)
	arrive := f.create(arriveIn("alpha://Inbox", copyDone))
	due := f.create(everyDay("archive://In", obj{"type": "copy", "folder": "archive://"}))
	code, raw := uploadMultipart(t, f.A, f.URL+"/api/files/manager?action=upload", "archive://In", "old.txt", "old")
	require.Equal(t, http.StatusOK, code, string(raw))
	f.upload("alpha://Inbox", "a.txt", "a")
	f.act(due, "run")
	other := f.Engine.Twin(f.now)
	for i := 0; i < 5; i++ {
		f.offset += 31 * time.Second
		var wg sync.WaitGroup
		for _, e := range []*rules.Service{f.Engine, other} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				assert.NoError(t, e.Collect(context.Background()))
				_, err := e.Work(context.Background())
				assert.NoError(t, err)
			}()
		}
		wg.Wait()
		f.jobs()
	}
	assert.Equal(t, []string{"a.txt"}, ruleFiles(t, f.Root, "Done"))
	assert.Equal(t, []string{"old.txt"}, ruleFiles(t, f.Root2, ""))
	assert.Len(t, f.runs(arrive.ID), 1)
	assert.Len(t, f.runs(due.ID), 1)
	assert.Equal(t, 2, f.count(`SELECT COUNT(*) FROM pending_ops`), "one job each")
}

// Trap 4 again: the server died between asking for the copy and writing down
// the job's number.
func TestRules_AServerThatDiedHalfwayDoesNotCopyTwice(t *testing.T) {
	f := newRuleFix(t)
	r := f.create(arriveIn("alpha://Inbox", copyDone))
	f.upload("alpha://Inbox", "a.txt", "a")
	f.tick(0)
	f.tick(31 * time.Second)
	require.Equal(t, 1, f.count(`SELECT COUNT(*) FROM pending_ops`))
	res, err := f.SQL.Exec(`UPDATE file_rule_runs SET op_id = 0, state = 'running', claimed_by = 'gone', lease_until_ms = ? WHERE rule_id = ? AND state = 'running'`,
		f.now().UnixMilli()+1000, r.ID)
	require.NoError(t, err)
	n, _ := res.RowsAffected()
	require.EqualValues(t, 1, n, "fixture check: the run was under way")

	other := f.Engine.Twin(f.now)
	f.pass(other)
	assert.Equal(t, "running", f.runs(r.ID)[0].State, "somebody still holds it")
	for i := 0; i < 3; i++ {
		f.offset += 31 * time.Second
		f.pass(other)
	}
	assert.Equal(t, 1, f.count(`SELECT COUNT(*) FROM pending_ops`))
	assert.Equal(t, []string{"a.txt"}, ruleFiles(t, f.Root, "Done"))
	assert.Equal(t, "done", f.runs(r.ID)[0].State)
	assert.Equal(t, "alpha://Done/a.txt", f.runs(r.ID)[0].Dest)
}

// A line of the journal that becomes visible after one with a higher number.
func TestRules_AChangeThatShowsUpLateIsNotSkipped(t *testing.T) {
	f := newRuleFix(t)
	r := f.create(arriveIn("alpha://Inbox", tagUrgent))
	f.upload("alpha://Inbox", "late.txt", "late")
	f.upload("alpha://Inbox", "soon.txt", "soon")
	_, err := f.SQL.Exec(`CREATE TABLE held AS SELECT * FROM file_changes WHERE path LIKE '%late.txt'`)
	require.NoError(t, err)
	_, err = f.SQL.Exec(`DELETE FROM file_changes WHERE path LIKE '%late.txt'`)
	require.NoError(t, err)
	f.settle()
	require.Len(t, f.runs(r.ID), 1)
	_, err = f.SQL.Exec(`INSERT INTO file_changes SELECT * FROM held`)
	require.NoError(t, err)
	f.settle()
	f.pass(f.Engine.Twin(f.now)) // one that remembers nothing of the last minutes
	assert.Len(t, f.runs(r.ID), 2, "each once")
}

// ── approval ─────────────────────────────────────────────────────────────────

// ⚠⚠ A rule that deletes runs without an administrator's yes by no door.
func TestRules_ADeletingRuleNeverRunsUnapproved(t *testing.T) {
	f := newRuleFix(t)
	ctx := context.Background()
	alive := func(what string) {
		t.Helper()
		f.settle()
		assert.Equal(t, []string{"a.txt"}, ruleFiles(t, f.Root, "Inbox"), what)
		assert.Zero(t, f.count(`SELECT COUNT(*) FROM pending_ops`), what)
	}
	rule := everyDay("alpha://Inbox", toTrash)
	r := f.create(rule)
	assert.Equal(t, "awaiting_approval", r.Status)
	f.upload("alpha://Inbox", "a.txt", "a")
	path := fmt.Sprintf("/api/files/rules/%d", r.ID)

	assert.Equal(t, "file_rule_awaiting_approval", f.ask(f.A, http.StatusConflict, http.MethodPost, path+"/run", nil).Error)
	alive("run now")
	_, err := f.SQL.Exec(`UPDATE file_rules SET next_due_ms = 1 WHERE id = ?`, r.ID)
	require.NoError(t, err)
	alive("a due time")
	r = f.act(r, "pause")
	r = f.act(r, "enable")
	assert.Equal(t, "awaiting_approval", r.Status)
	alive("off and on again")

	// Written past the surface, as a restored backup or another program would.
	_, err = f.SQL.Exec(`UPDATE file_rules SET approval = 'approved', approved_digest = 'x', next_due_ms = 1 WHERE id = ?`, r.ID)
	require.NoError(t, err)
	alive("a row that says approved of something else")
	assert.Equal(t, "awaiting_approval", f.mine(r.ID).Status)
	_, err = f.SQL.Exec(`UPDATE file_rules SET approval = 'none', approved_digest = '' WHERE id = ?`, r.ID)
	require.NoError(t, err)
	_, err = f.Store.AddFileRuleRun(ctx, &model.FileRuleRun{RuleID: r.ID, RuleRevision: r.Revision, TriggerKey: "x", NodeID: f.node("Inbox/a.txt").ID,
		State: model.RuleRunWaiting, CreatedMs: time.Now().UnixMilli()})
	require.NoError(t, err)
	alive("a run put in by hand")

	// The owner is no administrator, and a key is no session.
	r = f.act(f.act(r, "pause"), "enable")
	admin := fmt.Sprintf("/api/admin/rules/%d", r.ID)
	code, _ := doReq(t, f.A, http.MethodPost, f.URL+admin+"/approve", obj{"revision": r.Revision})
	assert.Equal(t, http.StatusForbidden, code)
	adminUser, err := f.Store.GetUserByEmail(ctx, "admin@alpha.test")
	require.NoError(t, err)
	code, _ = callWithToken(t, http.MethodPost, f.URL+admin+"/approve", issueToken(t, f.Store, adminUser.ID, fullScopes, nil), fmt.Sprintf(`{"revision":%d}`, r.Revision))
	assert.Equal(t, http.StatusForbidden, code)
	// Nor is what was read before a change what is said yes to.
	assert.Equal(t, "CHANGED_MEANWHILE", f.ask(f.Admin, http.StatusConflict, http.MethodPost, admin+"/approve", obj{"revision": r.Revision - 1}).Code)
	assert.Equal(t, "file_rule_bad_note", f.ask(f.Admin, http.StatusBadRequest, http.MethodPost, admin+"/reject", obj{"revision": r.Revision}).Error)
	alive("nobody has said yes")

	r = f.ask(f.Admin, http.StatusOK, http.MethodPost, admin+"/reject", obj{"revision": r.Revision, "note": "Not this folder"}).Rule
	assert.Equal(t, "rejected", r.Status)
	assert.Equal(t, "Not this folder", f.mine(r.ID).Approval.Note)
	assert.Equal(t, "file_rule_awaiting_approval", f.ask(f.A, http.StatusConflict, http.MethodPost, path+"/run", nil).Error)
	alive("rejected")

	r = f.act(r, "enable") // asks again
	r = f.approve(r)
	assert.Equal(t, "on", r.Status)
	r = f.act(r, "run")
	f.settle()
	assert.Empty(t, ruleFiles(t, f.Root, "Inbox"))
	assert.Equal(t, 1, f.count(`SELECT COUNT(*) FROM nodes WHERE deleted_at IS NOT NULL AND name LIKE '%__a.txt'`), "in the trash, not gone")
	run := f.runs(r.ID)[0]
	assert.Equal(t, "done", run.State)
}

func (f *ruleFix) node(rel string) *model.Node {
	f.t.Helper()
	n, err := f.Store.GetNodeByPath(context.Background(), f.St.ID, pathkey.Hash(f.St.ID, rel))
	require.NoError(f.t, err)
	return n
}

// What an administrator said yes to is the folder, the time, the conditions
// and the actions; a change of any asks again, and stops what is under way.
func TestRules_AnyChangeOfWhatADeletingRuleDoesDropsTheApproval(t *testing.T) {
	f := newRuleFix(t)
	f.mkdir("alpha://", "Other")
	base := with(everyDay("alpha://Inbox", toTrash), "conditions", obj{"extensions": []string{"log"}})
	r := f.approve(f.create(base))
	trig := func(k string, v any) obj {
		out := with(base, "trigger", with(base["trigger"].(obj), k, v))
		return out
	}
	for name, c := range map[string]struct {
		rule obj
		want string
	}{
		"the name alone":     {with(base, "name", "Another name"), "on"},
		"the folder":         {trig("folder", "alpha://Other"), "awaiting_approval"},
		"the subfolders":     {trig("subfolders", true), "awaiting_approval"},
		"the time":           {trig("at", "04:00"), "awaiting_approval"},
		"the zone":           {trig("time_zone", "UTC"), "awaiting_approval"},
		"the conditions":     {with(base, "conditions", obj{}), "awaiting_approval"},
		"the actions":        {with(base, "actions", []obj{tellMe, toTrash}), "awaiting_approval"},
		"kept, switched off": {with(trig("at", "05:00"), "enabled", false), "off"},
	} {
		t.Run(name, func(t *testing.T) {
			if r.Status != "on" {
				r = f.ask(f.A, http.StatusOK, http.MethodPut, fmt.Sprintf("/api/files/rules/%d", r.ID), with(with(base, "revision", r.Revision), "enabled", true)).Rule
				if r.Status != "on" {
					r = f.approve(r)
				}
			}
			require.Equal(t, "on", r.Status)
			r = f.ask(f.A, http.StatusOK, http.MethodPut, fmt.Sprintf("/api/files/rules/%d", r.ID), with(c.rule, "revision", r.Revision)).Rule
			assert.Equal(t, c.want, r.Status)
		})
	}

	// Taken up while approved, changed before its turn: not carried out.
	f2 := newRuleFix(t)
	arrive := arriveIn("alpha://Inbox", toTrash)
	r = f2.approve(f2.create(arrive))
	f2.upload("alpha://Inbox", "a.txt", "a")
	f2.tick(0)
	require.Equal(t, 1, f2.count(`SELECT COUNT(*) FROM file_rule_runs WHERE state = 'waiting'`))
	f2.ask(f2.A, http.StatusOK, http.MethodPut, fmt.Sprintf("/api/files/rules/%d", r.ID),
		with(with(arrive, "revision", r.Revision), "conditions", obj{"name": "*"}))
	f2.settle()
	assert.Equal(t, []string{"a.txt"}, ruleFiles(t, f2.Root, "Inbox"))
	assert.Equal(t, rules.CodeApproval, f2.runs(r.ID)[0].Code)
}

// The administrators hear of a request, the owner of the answer, and the log
// of both.
func TestRules_ApprovalIsAnnouncedAnsweredAndLogged(t *testing.T) {
	f := newRuleFix(t)
	r := f.create(arriveIn("alpha://Inbox", toTrash))
	admin, err := f.Store.GetUserByEmail(context.Background(), "admin@alpha.test")
	require.NoError(t, err)
	asked := f.events(notify.EventRuleApprovalRequested)
	require.Len(t, asked, 1, "one administrator of the tenant, and no other tenant's")
	assert.Equal(t, admin.ID, *asked[0].UserID)
	list := f.ask(f.Admin, http.StatusOK, http.MethodGet, "/api/admin/rules", nil)
	assert.Equal(t, 1, list.Waiting)
	assert.True(t, list.Rules[0].Decidable)

	f.approve(r)
	f.ask(f.Admin, http.StatusOK, http.MethodPost, fmt.Sprintf("/api/admin/rules/%d/pause", r.ID), nil)
	said := f.events(notify.EventRuleApprovalDecided)
	require.Len(t, said, 1)
	assert.Equal(t, f.User, *said[0].UserID)
	assert.Equal(t, "approved", said[0].Meta["decision"])
	assert.Equal(t, "file_rule_admin_off", f.ask(f.A, http.StatusForbidden, http.MethodPost, fmt.Sprintf("/api/files/rules/%d/enable", r.ID), nil).Error,
		"what an administrator stopped its owner does not start")
	upd := f.ask(f.A, http.StatusOK, http.MethodPut, fmt.Sprintf("/api/files/rules/%d", r.ID),
		with(arriveIn("alpha://Inbox", tellMe), "revision", f.mine(r.ID).Revision)).Rule
	assert.Equal(t, "paused", upd.Status, "not by changing it either")
	f.ask(f.Admin, http.StatusOK, http.MethodPost, fmt.Sprintf("/api/admin/rules/%d/resume", r.ID), nil)
	assert.Equal(t, "on", f.mine(r.ID).Status)
	f.ask(f.Admin, http.StatusNoContent, http.MethodDelete, fmt.Sprintf("/api/admin/rules/%d", r.ID), nil)

	require.Eventually(t, func() bool { return f.count(`SELECT COUNT(*) FROM audit_log WHERE action LIKE 'file_rule.%'`) >= 6 }, 5*time.Second, 20*time.Millisecond)
	rows, err := f.Store.ListAuditRecent(context.Background(), 50)
	require.NoError(t, err)
	seen := map[string]int{}
	for _, x := range rows {
		if strings.HasPrefix(x.Action, "file_rule.") {
			seen[x.Action]++
			assert.Equal(t, rules.AuditTarget, x.TargetType)
			assert.Equal(t, fmt.Sprint(r.ID), x.TargetID)
		}
	}
	assert.Equal(t, map[string]int{"file_rule.create": 1, "file_rule.approve": 1, "file_rule.pause": 1, "file_rule.update": 1, "file_rule.enable": 1, "file_rule.delete": 1}, seen)
}

// ── whose rules ──────────────────────────────────────────────────────────────

func TestRules_AreOnlyTheirOwnersAndTheirTenants(t *testing.T) {
	f := newRuleFix(t)
	r := f.create(arriveIn("alpha://Inbox", toTrash))
	own := fmt.Sprintf("/api/files/rules/%d", r.ID)
	assert.Empty(t, f.ask(f.B, http.StatusOK, http.MethodGet, "/api/files/rules", nil).Rules)
	for _, c := range []struct{ method, path string }{
		{http.MethodDelete, own}, {http.MethodPost, own + "/enable"}, {http.MethodPost, own + "/pause"}, {http.MethodPost, own + "/run"}, {http.MethodGet, own + "/runs"},
	} {
		assert.Equal(t, "file_rule_not_found", f.ask(f.B, http.StatusNotFound, c.method, c.path, nil).Error, c.path)
		assert.Equal(t, "file_rule_not_found", f.ask(f.Admin, http.StatusNotFound, c.method, c.path, nil).Error, "an administrator's is the other page: %s", c.path)
	}
	assert.Equal(t, http.StatusNotFound, func() int {
		c, _ := doReq(t, f.B, http.MethodPut, f.URL+own, with(arriveIn("bravo://", tellMe), "revision", 1))
		return c
	}())
	// A folder of another tenant, to watch or to fill.
	for _, rule := range []obj{arriveIn("bravo://", tellMe), arriveIn("alpha://Inbox", obj{"type": "copy", "folder": "bravo://"}), arriveIn("alpha://Nowhere", tellMe)} {
		assert.Equal(t, "file_rule_no_access", f.ask(f.A, http.StatusBadRequest, http.MethodPost, "/api/files/rules", rule).Error)
	}

	hash, err := dbtest.HashPassword(mtUserPass)
	require.NoError(t, err)
	p, err := f.Store.GetProviderBySlug(context.Background(), "bravo")
	require.NoError(t, err)
	u, err := f.Store.CreateUser(context.Background(), "second@bravo.test", hash, model.RoleAdmin, "en", "UTC")
	require.NoError(t, err)
	require.NoError(t, f.Store.SetUserProvider(context.Background(), u.ID, p.ID, ""))
	jar := freshClient(t)
	testutil.LoginAsIn(t, &httptest.Server{URL: f.URL}, jar, "bravo", "second@bravo.test", mtUserPass)
	assert.Empty(t, f.ask(jar, http.StatusOK, http.MethodGet, "/api/admin/rules", nil).Rules)
	adm := fmt.Sprintf("/api/admin/rules/%d", r.ID)
	for _, c := range []struct{ method, path string }{
		{http.MethodDelete, adm}, {http.MethodPost, adm + "/pause"}, {http.MethodPost, adm + "/resume"}, {http.MethodPost, adm + "/approve"}, {http.MethodPost, adm + "/reject"}, {http.MethodGet, adm + "/runs"}, {http.MethodGet, adm + "/preview"},
	} {
		assert.Equal(t, "file_rule_not_found", f.ask(jar, http.StatusNotFound, c.method, c.path, obj{"revision": 1, "note": "x"}).Error, c.path)
		code, _ := doReq(t, f.A, c.method, f.URL+c.path, nil)
		assert.Equal(t, http.StatusForbidden, code, "a member: %s", c.path)
	}
	// The operator sees it and may stop it, and leaves the tenant's decision to
	// the tenant.
	all := f.ask(f.Super, http.StatusOK, http.MethodGet, "/api/admin/rules", nil)
	require.Len(t, all.Rules, 1)
	assert.Equal(t, "alpha", all.Rules[0].Owner.Tenant)
	assert.False(t, all.Rules[0].Decidable)
	assert.Zero(t, all.Waiting)
	assert.Equal(t, "file_rule_not_decidable", f.ask(f.Super, http.StatusForbidden, http.MethodPost, adm+"/approve", obj{"revision": r.Revision}).Error)
}

// Within a tenant: a person has their own rules and no others', the
// administrator everybody's, with the same runs and files the owner reads.
func TestRules_AnAdministratorReadsEverybodysRunsAPersonTheirOwn(t *testing.T) {
	f := newRuleFix(t)
	seedUserIn(t, f.Store, f.ProvA, "second@alpha.test")
	jar := freshClient(t)
	testutil.LoginAsIn(t, &httptest.Server{URL: f.URL}, jar, "alpha", "second@alpha.test", mtUserPass)
	r := f.create(arriveIn("alpha://Inbox", copyDone))
	theirs := f.ask(jar, http.StatusCreated, http.MethodPost, "/api/files/rules", arriveIn("alpha://Done", tellMe)).Rule
	f.upload("alpha://Inbox", "a.txt", "a")
	f.settle()

	for _, c := range []struct {
		who  *http.Client
		id   int64
		what string
	}{{f.A, r.ID, "the owner"}, {jar, theirs.ID, "a colleague"}} {
		mine := f.ask(c.who, http.StatusOK, http.MethodGet, "/api/files/rules", nil).Rules
		if assert.Len(t, mine, 1, c.what) {
			assert.Equal(t, c.id, mine[0].ID, c.what)
		}
	}
	assert.Empty(t, f.ask(f.Admin, http.StatusOK, http.MethodGet, "/api/files/rules", nil).Rules, "an administrator's own")
	f.ask(jar, http.StatusNotFound, http.MethodGet, fmt.Sprintf("/api/files/rules/%d/runs", r.ID), nil)

	all := map[int64]ruleOut{}
	for _, x := range f.ask(f.Admin, http.StatusOK, http.MethodGet, "/api/admin/rules", nil).Rules {
		all[x.ID] = x
	}
	require.Len(t, all, 2)
	assert.Equal(t, int64(1), all[r.ID].Files)
	assert.Equal(t, int64(1), all[r.ID].Runs)
	require.NotNil(t, all[r.ID].LastRun)
	seen := f.ask(f.Admin, http.StatusOK, http.MethodGet, fmt.Sprintf("/api/admin/rules/%d/runs", r.ID), nil).Runs
	require.Len(t, seen, 1)
	assert.Equal(t, f.runs(r.ID), seen, "what the owner reads")
	assert.Equal(t, "alpha://Done/a.txt", seen[0].Dest)
}

// Before an administrator says yes to a rule that deletes they see what it
// would take: the files its owner would see, and no other.
func TestRules_AnAdministratorSeesWhatADeletingRuleWouldTake(t *testing.T) {
	f := newRuleFix(t)
	f.mkdir("alpha://Inbox", "Sealed")
	for name, text := range map[string]string{"a.log": "123", "b.log": "12345", "keep.txt": "x"} {
		f.upload("alpha://Inbox", name, text)
	}
	f.upload("alpha://Inbox/Sealed", "ciphertext-name.log", "1234567")
	sealed := f.node("Inbox/Sealed").ID
	_, err := f.Store.CreateNode(context.Background(), &model.Node{StorageID: f.St.ID, ParentID: &sealed, Name: ".filex-e2e.json", Path: "/Inbox/Sealed/.filex-e2e.json",
		PathHash: pathkey.Hash(f.St.ID, "Inbox/Sealed/.filex-e2e.json"), Type: model.NodeTypeFile, Size: 7})
	require.NoError(t, err)
	rule := with(everyDay("alpha://Inbox", toTrash), "conditions", obj{"extensions": []string{"log"}})
	rule["trigger"].(obj)["subfolders"] = true
	r := f.create(rule)
	at := fmt.Sprintf("/api/admin/rules/%d/preview", r.ID)

	got := f.ask(f.Admin, http.StatusOK, http.MethodGet, at, nil)
	assert.Equal(t, f.ask(f.A, http.StatusOK, http.MethodPost, "/api/files/rules/preview", rule), got, "what its owner sees")
	assert.Equal(t, 2, got.Total, "nothing of the encrypted folder, not even the count")
	assert.EqualValues(t, 8, got.Size)
	assert.False(t, got.Capped)
	var names []string
	for _, m := range got.Matches {
		names = append(names, m.Path)
		assert.Equal(t, "trash", m.Actions[0].Type)
	}
	assert.ElementsMatch(t, []string{"alpha://Inbox/a.log", "alpha://Inbox/b.log"}, names)

	// Whose it is not to decide: a colleague, another tenant, the operator.
	code, raw := doReq(t, f.A, http.MethodGet, f.URL+at, nil)
	assert.Equal(t, http.StatusForbidden, code, string(raw))
	code, raw = doReq(t, f.B, http.MethodGet, f.URL+at, nil)
	assert.Equal(t, http.StatusForbidden, code, string(raw))
	code, raw = doReq(t, f.Super, http.MethodGet, f.URL+at, nil)
	assert.Equal(t, http.StatusForbidden, code, string(raw))
	assert.NotContains(t, string(raw), "a.log")
	assert.Contains(t, string(raw), "file_rule_not_decidable")

	// The folder where it is now, by the owner's rights as they are now.
	code, raw = doReq(t, f.A, http.MethodPost, f.URL+"/api/files/manager?action=rename", obj{"path": "alpha://", "item": "alpha://Inbox", "name": "Incoming"})
	require.Equal(t, http.StatusOK, code, string(raw))
	got = f.ask(f.Admin, http.StatusOK, http.MethodGet, at, nil)
	if assert.Equal(t, 2, got.Total) {
		assert.True(t, strings.HasPrefix(got.Matches[0].Path, "alpha://Incoming/"), got.Matches[0].Path)
	}
	st, err := f.Store.GetStorage(context.Background(), f.St.ID)
	require.NoError(t, err)
	st.RBACEnabled = true
	require.NoError(t, f.Store.UpdateStorage(context.Background(), st))
	assert.Equal(t, "file_rule_no_access", f.ask(f.Admin, http.StatusBadRequest, http.MethodGet, at, nil).Error, "the owner's rights, not the administrator's")
	require.NoError(t, f.Store.SetUserEnabled(context.Background(), f.User, false))
	assert.Equal(t, "file_rule_owner_inactive", f.ask(f.Admin, http.StatusBadRequest, http.MethodGet, at, nil).Error)
	assert.Zero(t, f.count(`SELECT COUNT(*) FROM pending_ops`), "looking changes nothing")
}

// A key does no more than it may: one that may not delete makes no rule that
// does, a limited one makes none, an app's has no person.
func TestRules_KeysStayInTheirScope(t *testing.T) {
	f := newRuleFix(t)
	call := func(tok, method, path string, body any) (int, ruleAns, string) {
		t.Helper()
		b, _ := json.Marshal(body)
		if body == nil {
			b = nil
		}
		code, raw := callWithToken(t, method, f.URL+path, tok, string(b))
		var a ruleAns
		_ = json.Unmarshal([]byte(fmt.Sprint(raw)), &a)
		return code, a, fmt.Sprint(raw)
	}
	own := func(scopes string) string {
		t.Helper()
		plain := issueToken(t, f.Store, f.User, scopes, nil)
		_, err := f.SQL.Exec(`UPDATE api_tokens SET kind = 'user' WHERE token_hash = ?`, apitoken.HashToken(plain))
		require.NoError(t, err)
		return plain
	}
	write, full, read := own("read,write,mcp"), own("read,write,delete,mcp"), own("read,mcp")
	rooted := own("read,write,delete,mcp,root:alpha://Inbox")
	app := issueToken(t, f.Store, f.User, fullScopes, nil)
	del, tell := arriveIn("alpha://Inbox", toTrash), arriveIn("alpha://Inbox", tellMe)
	for _, base := range []struct {
		path string
		body func(obj) obj
	}{{"/api/files/rules", func(r obj) obj { return r }}, {"/api/ai/rules", func(r obj) obj { return obj{"rule": r} }}} {
		code, _, raw := call(write, http.MethodPost, base.path, base.body(del))
		assert.Equal(t, http.StatusForbidden, code, "%s, no delete: %s", base.path, raw)
		code, _, raw = call(read, http.MethodPost, base.path, base.body(tell))
		assert.Equal(t, http.StatusForbidden, code, "%s, read only: %s", base.path, raw)
		code, _, raw = call(rooted, http.MethodPost, base.path, base.body(tell))
		assert.Equal(t, http.StatusForbidden, code, "%s, limited to a folder: %s", base.path, raw)
		code, a, raw := call(app, http.MethodPost, base.path, base.body(tell))
		assert.Equal(t, http.StatusForbidden, code, "%s, an app: %s", base.path, raw)
		if base.path == "/api/ai/rules" { // the other has the gate of every personal route in front
			assert.Equal(t, "file_rule_no_person", a.Error, raw)
		}
		code, _, raw = call(rooted, http.MethodGet, base.path, nil)
		assert.Equal(t, http.StatusForbidden, code, "%s, limited to a folder: %s", base.path, raw)
	}
	require.Zero(t, f.count(`SELECT COUNT(*) FROM file_rules`))

	code, a, raw := call(full, http.MethodPost, "/api/ai/rules", obj{"rule": del})
	require.Less(t, code, 300, raw)
	id := a.Rule.ID
	assert.Equal(t, "awaiting_approval", a.Rule.Status, raw)
	code, a, raw = call(full, http.MethodPost, fmt.Sprintf("/api/ai/rules/%d/state", id), obj{"state": "run"})
	assert.GreaterOrEqual(t, code, 400, raw)
	// With write alone it is not switched on, changed into a harmless one, or
	// turned into one that deletes.
	code, _, raw = call(write, http.MethodPost, fmt.Sprintf("/api/ai/rules/%d/state", id), obj{"state": "enable"})
	assert.Equal(t, http.StatusForbidden, code, raw)
	code, a, raw = call(write, http.MethodPost, "/api/ai/rules/preview", obj{"rule": tell})
	assert.Equal(t, http.StatusOK, code, raw)
	assert.Zero(t, a.Total)

	list := mcpTool(t, f.URL, read, "rules_list", `{}`)
	assert.Contains(t, list, "awaiting_approval")
	out := mcpTool(t, f.URL, full, "rule_save", `{"rule":{"name":"By an agent","trigger":{"type":"arrive","folder":"alpha://Inbox"},"conditions":{},"actions":[{"type":"notify"}]}}`)
	assert.Contains(t, out, "By an agent")
	assert.Equal(t, 2, f.count(`SELECT COUNT(*) FROM file_rules`))
	assert.Contains(t, mcpTool(t, f.URL, full, "rule_runs", fmt.Sprintf(`{"id":%d}`, id)), "runs")
	mcpTool(t, f.URL, full, "rule_delete", fmt.Sprintf(`{"id":%d}`, id))
	assert.Equal(t, 1, f.count(`SELECT COUNT(*) FROM file_rules`))
}

// The administrator's switch, and the demo's.
func TestRules_SwitchedOff(t *testing.T) {
	f := newRuleFix(t)
	r := f.create(arriveIn("alpha://Inbox", copyDone))
	f.settle()
	// As another server leaves it: in the database.
	require.NoError(t, f.Store.UpsertSetting(context.Background(), rules.SettingKey, "false"))
	f.upload("alpha://Inbox", "off.txt", "x")
	f.settle()
	a := f.ask(f.A, http.StatusOK, http.MethodGet, "/api/files/rules", nil)
	assert.False(t, a.Allowed)
	assert.Len(t, a.Rules, 1, "still there to be seen, and deleted")
	assert.Equal(t, "file_rule_rules_off", f.ask(f.A, http.StatusForbidden, http.MethodPost, "/api/files/rules", arriveIn("alpha://Inbox", tellMe)).Error)
	require.NoError(t, f.Store.UpsertSetting(context.Background(), rules.SettingKey, "true"))
	f.settle()
	assert.Empty(t, ruleFiles(t, f.Root, "Done"), "what came while rules were off is left alone")
	f.upload("alpha://Inbox", "on.txt", "x")
	f.settle()
	assert.Equal(t, []string{"on.txt"}, ruleFiles(t, f.Root, "Done"))
	assert.Len(t, f.runs(r.ID), 1)

	demo := newRuleFix(t, func(c *config.Config) { c.Demo.Mode = true })
	assert.False(t, demo.ask(demo.Admin, http.StatusOK, http.MethodGet, "/api/admin/rules", nil).Enabled)
}
