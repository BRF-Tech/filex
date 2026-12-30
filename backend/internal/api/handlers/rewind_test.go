package handlers_test

// Going back to an earlier moment over the real router: who may, whose files,
// and what the answers look like. What the preview says and the run does is
// internal/rewind's own test.

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/recovery"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/testutil/opswait"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

type rewindRig struct {
	t      *testing.T
	srv    *httptest.Server
	client *http.Client // the platform's administrator
	store  db.Store
	pw     string
	email  string
	roots  map[int64]string
	drvs   *sync.Map
}

func newRewindRig(t *testing.T, multiTenant bool) *rewindRig {
	t.Helper()
	g := &rewindRig{t: t, roots: map[int64]string{}, drvs: &sync.Map{}}
	g.srv, g.client, g.store = testutil.NewTestServerWith(t,
		func(c *config.Config) {
			c.MultiTenant = multiTenant
			c.DataDir = t.TempDir()
		},
		func(d *api.Deps) {
			d.StorageResolver = func(id int64) (storage.Driver, error) {
				if drv, ok := g.drvs.Load(id); ok {
					return drv.(storage.Driver), nil
				}
				return nil, fmt.Errorf("no storage %d", id)
			}
			d.ACL = acl.New(d.Store)
			d.ProtocolAuth = protocolauth.New(d.Store, d.ACL, d.Cfg.MultiTenant)
			d.Trash = trash.New(d.Store, d.StorageResolver, d.Quota)
			d.Versions = versioning.New(d.Store, d.StorageResolver)
			opsDB, _ := testutil.NewTestDB(t)
			d.Ops = ops.New(opsDB, d.StorageResolver)
			ctx, cancel := context.WithCancel(context.Background())
			over := make(chan struct{})
			go func() { defer close(over); d.Ops.Run(ctx) }()
			t.Cleanup(func() { cancel(); d.Ops.Stop(); <-over })
		})
	t.Cleanup(func() { writehook.ConfigureOverwriteGuard(nil); writehook.ConfigureKeepAsVersion(nil) })
	require.NoError(t, g.store.UpsertSetting(context.Background(), recovery.SettingKeySince,
		strconv.FormatInt(time.Now().Add(-240*time.Hour).UnixMilli(), 10)))
	g.email, g.pw = testutil.SeedAdmin(t, g.store)
	testutil.LoginAs(t, g.srv, g.client, g.email, g.pw)
	return g
}

// storage adds one, linked to tenants.
func (g *rewindRig) storage(name string, tenants ...int64) int64 {
	g.t.Helper()
	ctx, root := context.Background(), g.t.TempDir()
	st, err := g.store.CreateStorage(ctx, &model.Storage{Name: name, Driver: "local", MountPath: "/" + name, Enabled: true,
		SyncMode: model.SyncModeOnDemand, ConfigJSON: json.RawMessage(`{"root":"` + jsonEscape(root) + `"}`)})
	require.NoError(g.t, err)
	drv := &local.Driver{}
	require.NoError(g.t, drv.Init(ctx, map[string]any{"root": root}))
	g.drvs.Store(st.ID, storage.Driver(drv))
	g.roots[st.ID] = root
	for _, id := range tenants {
		require.NoError(g.t, g.store.LinkProviderStorage(ctx, id, st.ID))
	}
	return st.ID
}

func (g *rewindRig) token(email, scopes string) string {
	g.t.Helper()
	u, err := g.store.GetUserByEmail(context.Background(), email)
	require.NoError(g.t, err)
	return testutil.NewAPIToken(g.t, g.store, u.ID, scopes)
}

// write saves a file with an API key, as a script does.
func (g *rewindRig) write(tok, p, body string) {
	g.t.Helper()
	resp := aiReq(g.t, &http.Client{}, http.MethodPost, g.srv.URL+"/api/ai/upload", tok, map[string]any{"path": p, "content": body, "overwrite": true})
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	require.Less(g.t, resp.StatusCode, 300, "%s: %s", p, raw)
}

func (g *rewindRig) read(st int64, p string) string {
	g.t.Helper()
	b, err := os.ReadFile(filepath.Join(g.roots[st], filepath.FromSlash(p)))
	if os.IsNotExist(err) {
		return "(none)"
	}
	require.NoError(g.t, err)
	return string(b)
}

func (g *rewindRig) ask(c *http.Client, method, path string, body any) (int, map[string]any) {
	g.t.Helper()
	code, raw := doReq(g.t, c, method, g.srv.URL+path, body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return code, out
}

// until waits for a state that is not on the way to another.
func (g *rewindRig) until(c *http.Client, id int64) map[string]any {
	g.t.Helper()
	for deadline := time.Now().Add(opswait.Budget); ; time.Sleep(10 * time.Millisecond) {
		code, x := g.ask(c, http.MethodGet, fmt.Sprintf("/api/admin/rewinds/%d", id), nil)
		require.Equal(g.t, http.StatusOK, code, x)
		if x["state"] != "preparing" && x["state"] != "running" {
			return x
		}
		require.True(g.t, time.Now().Before(deadline), "still %v", x["state"])
	}
}

func (g *rewindRig) preview(c *http.Client, st int64, at time.Time) (int64, map[string]any) {
	g.t.Helper()
	code, out := g.ask(c, http.MethodPost, "/api/admin/rewinds", map[string]any{"storage_id": st, "at": at.UTC().Format(time.RFC3339Nano), "new_files": "trash"})
	require.Equal(g.t, http.StatusAccepted, code, out)
	id := int64(out["id"].(float64))
	return id, g.until(c, id)
}

func rewindMoment() string {
	time.Sleep(5 * time.Millisecond)
	defer time.Sleep(5 * time.Millisecond)
	return time.Now().UTC().Format(time.RFC3339Nano)
}

// Every door a file is changed through ends in the record, and a run brings
// back what each of them replaced.
func TestRewinds_WhateverWroteIt(t *testing.T) {
	g := newRewindRig(t, false)
	st := g.storage("main")
	tok := g.token(g.email, "read,write,delete")
	doors := map[string]func(p, body string){
		"api": func(p, body string) { g.write(tok, "main://"+p, body) },
		"dav": func(p, body string) {
			req, err := http.NewRequest(http.MethodPut, g.srv.URL+"/dav/main/"+p, strings.NewReader(body))
			require.NoError(t, err)
			req.SetBasicAuth(g.email, g.pw)
			resp, err := g.client.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
			require.Less(t, resp.StatusCode, 300, p)
		},
		"browser": func(p, body string) {
			var buf bytes.Buffer
			mw := multipart.NewWriter(&buf)
			require.NoError(t, mw.WriteField("path", "main://"))
			require.NoError(t, mw.WriteField("overwrite", "1"))
			fw, err := mw.CreateFormFile("file", p)
			require.NoError(t, err)
			_, _ = fw.Write([]byte(body))
			require.NoError(t, mw.Close())
			req, err := http.NewRequest(http.MethodPost, g.srv.URL+"/api/files/manager?action=upload&path=main://&overwrite=1", &buf)
			require.NoError(t, err)
			req.Header.Set("Content-Type", mw.FormDataContentType())
			resp, err := g.client.Do(req)
			require.NoError(t, err)
			raw, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			require.Less(t, resp.StatusCode, 300, "%s: %s", p, raw)
		},
	}
	for name, save := range doors {
		save(name+".txt", "good "+name)
	}
	at, err := time.Parse(time.RFC3339Nano, rewindMoment())
	require.NoError(t, err)
	for name, save := range doors {
		save(name+".txt", "broken "+name)
		save(name+"-new.txt", "new")
		require.Equal(t, "broken "+name, g.read(st, name+".txt"))
	}
	code, out := g.ask(g.client, http.MethodPost, "/api/files/manager?action=delete",
		map[string]any{"path": "main://", "items": []map[string]any{{"path": "main://api.txt", "type": "file"}}})
	require.Less(t, code, 300, out)

	id, x := g.preview(g.client, st, at)
	require.Equal(t, "ready", x["state"], x)
	require.EqualValues(t, map[string]any{"restore": 2.0, "from_trash": 1.0, "created": 3.0, "uncertain": 0.0, "impossible": 0.0, "skipped": 0.0, "conflict": 0.0},
		x["counts"], x)
	code, out = g.ask(g.client, http.MethodPost, fmt.Sprintf("/api/admin/rewinds/%d/start", id), nil)
	require.Equal(t, http.StatusOK, code, out)
	x = g.until(g.client, id)
	require.Equal(t, "done", x["state"], x)
	for name := range doors {
		assert.Equal(t, "good "+name, g.read(st, name+".txt"), name)
		assert.Equal(t, "(none)", g.read(st, name+"-new.txt"), name)
	}

	// Who did it is in the audit log, the end of the run too.
	rows, err := g.store.ListAuditRecent(context.Background(), 200)
	require.NoError(t, err)
	seen := map[string]int{}
	for _, r := range rows {
		seen[r.Action]++
	}
	for _, a := range []string{"rewind.preview", "rewind.start", "rewind.finish"} {
		assert.Equal(t, 1, seen[a], "%s: %v", a, seen)
	}
}

// The answers have the fields the page reads, and what cannot be done says so.
func TestRewinds_TheAnswers(t *testing.T) {
	g := newRewindRig(t, false)
	st := g.storage("main")
	tok := g.token(g.email, "read,write,delete")
	g.write(tok, "main://docs/a.txt", "one")
	at := rewindMoment()
	g.write(tok, "main://docs/a.txt", "three")
	g.write(tok, "main://docs/new.txt", "n")
	body := func(more map[string]any) map[string]any {
		b := map[string]any{"storage_id": st, "path": "docs", "at": at, "account_ids": []int64{}, "new_files": "trash"}
		for k, v := range more {
			b[k] = v
		}
		return b
	}
	for code, more := range map[string]map[string]any{
		"rewind_folder_required":   {"new_files": "folder"},
		"rewind_folder_invalid":    {"new_files": "folder", "new_files_folder": ".filex-trash/x"},
		"rewind_new_files_invalid": {"new_files": "burn"},
		"rewind_moment_invalid":    {"at": "yesterday"},
		"rewind_path_invalid":      {"path": ".versions"},
		"rewind_accounts_invalid":  {"account_ids": []int64{0}},
	} {
		status, out := g.ask(g.client, http.MethodPost, "/api/admin/rewinds", body(more))
		assert.Equal(t, http.StatusBadRequest, status, code)
		assert.Equal(t, code, out["error"], "%v", out)
		assert.NotEmpty(t, out["message"], code)
	}
	status, out := g.ask(g.client, http.MethodPost, "/api/admin/rewinds", body(map[string]any{"at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}))
	assert.Equal(t, http.StatusBadRequest, status, "a moment to come: %v", out)
	status, out = g.ask(g.client, http.MethodPost, "/api/admin/rewinds", body(map[string]any{"storage_id": 999}))
	assert.Equal(t, http.StatusNotFound, status, "%v", out)

	status, out = g.ask(g.client, http.MethodPost, "/api/admin/rewinds", body(nil))
	require.Equal(t, http.StatusAccepted, status, out)
	id := int64(out["id"].(float64))
	x := g.until(g.client, id)
	for _, k := range []string{"id", "storage_id", "storage_name", "path", "at", "account_ids", "new_files", "new_files_folder", "state", "created_by",
		"created_at", "ready_at", "started_at", "finished_at", "error", "record_since", "counts", "selected_count", "selected_counts", "selected_new_files",
		"bytes_needed", "bytes_free", "progress", "op_id"} {
		assert.Contains(t, x, k)
	}
	assert.NotNil(t, x["ready_at"])
	assert.Equal(t, "/docs", x["path"])
	assert.Equal(t, []any{}, x["account_ids"])
	assert.EqualValues(t, 2, x["selected_count"])
	assert.Contains(t, x["created_by"], "name")

	items := fmt.Sprintf("/api/admin/rewinds/%d/items", id)
	status, page := g.ask(g.client, http.MethodGet, items+"?limit=1", nil)
	require.Equal(t, http.StatusOK, status)
	require.Len(t, page["items"], 1)
	require.NotNil(t, page["next_cursor"], "there is another page")
	first := page["items"].([]any)[0].(map[string]any)
	for _, k := range []string{"id", "node_id", "path", "kind", "status", "reason", "reason_text", "version_at", "size_now", "size_then", "changed_by",
		"last_changed_at", "moved_from", "selected", "new_files", "result", "result_text"} {
		assert.Contains(t, first, k)
	}
	status, page = g.ask(g.client, http.MethodGet, items+"?limit=1&cursor="+page["next_cursor"].(string), nil)
	require.Equal(t, http.StatusOK, status)
	require.Len(t, page["items"], 1)
	assert.Nil(t, page["next_cursor"], "that was the last")
	status, _ = g.ask(g.client, http.MethodGet, items+"?status=nonsense", nil)
	assert.Equal(t, http.StatusBadRequest, status)
	status, _ = g.ask(g.client, http.MethodGet, items+"?result=nonsense", nil)
	assert.Equal(t, http.StatusBadRequest, status)

	// Selecting.
	for _, bad := range []map[string]any{{"selected": false}, {"ids": []int64{1}, "filter": map[string]any{}, "selected": true}, {"filter": map[string]any{}}} {
		status, out = g.ask(g.client, http.MethodPatch, items, bad)
		assert.Equal(t, http.StatusBadRequest, status, "%v: %v", bad, out)
	}
	status, out = g.ask(g.client, http.MethodPatch, items, map[string]any{"filter": map[string]any{"status": "created"}, "new_files": "folder"})
	assert.Equal(t, http.StatusBadRequest, status, "no folder was named: %v", out)
	status, out = g.ask(g.client, http.MethodPatch, items, map[string]any{"filter": map[string]any{"status": "created"}, "selected": false})
	require.Equal(t, http.StatusOK, status, out)
	assert.EqualValues(t, 1, out["changed"])
	status, page = g.ask(g.client, http.MethodGet, items+"?selected=true", nil)
	require.Equal(t, http.StatusOK, status)
	require.Len(t, page["items"], 1)
	assert.Equal(t, "/docs/a.txt", page["items"].([]any)[0].(map[string]any)["path"])

	status, x = g.ask(g.client, http.MethodPost, fmt.Sprintf("/api/admin/rewinds/%d/start", id), nil)
	require.Equal(t, http.StatusOK, status, x)
	require.Equal(t, "done", g.until(g.client, id)["state"])
	assert.Equal(t, "one", g.read(st, "docs/a.txt"))
	assert.Equal(t, "n", g.read(st, "docs/new.txt"), "not selected")
	status, page = g.ask(g.client, http.MethodGet, items+"?result=done", nil)
	require.Equal(t, http.StatusOK, status)
	require.Len(t, page["items"], 1)
	for path, method := range map[string]string{"/start": http.MethodPost, "/stop": http.MethodPost, "/resume": http.MethodPost, "": http.MethodDelete} {
		status, out = g.ask(g.client, method, fmt.Sprintf("/api/admin/rewinds/%d%s", id, path), nil)
		assert.Equal(t, http.StatusConflict, status, "%s of a finished one: %v", path, out)
	}

	status, raw := doReq(t, g.client, http.MethodGet, g.srv.URL+fmt.Sprintf("/api/admin/rewinds/%d/report.csv", id), nil)
	require.Equal(t, http.StatusOK, status)
	rows, err := csv.NewReader(bytes.NewReader(raw)).ReadAll()
	require.NoError(t, err)
	assert.Len(t, rows, 3, "a heading and two files: %s", raw)

	q := fmt.Sprintf("?storage_id=%d&path=docs", st)
	status, out = g.ask(g.client, http.MethodGet, "/api/admin/rewinds/timeline"+q, nil)
	require.Equal(t, http.StatusOK, status, out)
	require.NotEmpty(t, out["hours"])
	assert.NotNil(t, out["record_since"])
	assert.Equal(t, []any{}, out["gaps"])
	status, out = g.ask(g.client, http.MethodGet, "/api/admin/rewinds/accounts"+q+"&at="+at, nil)
	require.Equal(t, http.StatusOK, status, out)
	require.Len(t, out["items"], 1)
	assert.Equal(t, g.email, out["items"].([]any)[0].(map[string]any)["email"])

	// A preview nobody wants is deleted.
	status, out = g.ask(g.client, http.MethodPost, "/api/admin/rewinds", body(nil))
	require.Equal(t, http.StatusAccepted, status, out)
	id = int64(out["id"].(float64))
	g.until(g.client, id)
	status, out = g.ask(g.client, http.MethodDelete, fmt.Sprintf("/api/admin/rewinds/%d", id), nil)
	assert.Equal(t, http.StatusOK, status, out)
	status, _ = g.ask(g.client, http.MethodGet, fmt.Sprintf("/api/admin/rewinds/%d", id), nil)
	assert.Equal(t, http.StatusNotFound, status)
}

// A conflict says who else changed the file and on which day, on the clock the
// page was set to.
func TestRewinds_SaysWhoElse(t *testing.T) {
	g := newRewindRig(t, true)
	ctx := context.Background()
	beta, admin, _ := seedTenant(t, g.store, "beta", "admin@beta.test", false)
	st := g.storage("beta-own", beta)
	theirs, ours := g.token(admin, "read,write"), g.token(g.email, "read,write")
	g.write(theirs, "beta-own://f.txt", "then")
	at := rewindMoment()
	g.write(theirs, "beta-own://f.txt", "their work")
	g.write(ours, "beta-own://f.txt", "broken over it")
	me, err := g.store.GetUserByEmail(ctx, g.email)
	require.NoError(t, err)
	status, out := g.ask(g.client, http.MethodPost, "/api/admin/rewinds", map[string]any{"storage_id": st, "at": at, "account_ids": []int64{me.ID}})
	require.Equal(t, http.StatusAccepted, status, out)
	id := int64(out["id"].(float64))
	g.until(g.client, id)
	for tz, zone := range map[string]string{"Pacific/Kiritimati": "Pacific/Kiritimati", "Asia/Kolkata": "Asia/Kolkata", "": "UTC", "nowhere": "UTC"} {
		_, page := g.ask(g.client, http.MethodGet, fmt.Sprintf("/api/admin/rewinds/%d/items?tz=%s", id, tz), nil)
		require.Len(t, page["items"], 1)
		i := page["items"].([]any)[0].(map[string]any)
		require.Equal(t, "conflict", i["status"])
		last, err := time.Parse(time.RFC3339Nano, i["last_changed_at"].(string))
		require.NoError(t, err)
		loc, err := time.LoadLocation(zone)
		require.NoError(t, err)
		assert.Contains(t, i["reason_text"], last.In(loc).Format("2006-01-02 15:04"), tz)
		var who string
		for _, p := range i["changed_by"].([]any) {
			if p := p.(map[string]any); int64(p["id"].(float64)) != me.ID {
				who = p["name"].(string)
			}
		}
		require.NotEmpty(t, who)
		assert.Contains(t, i["reason_text"], who)
	}
}

// An API key looks and does not act; one confined to a folder does not get in,
// and an ordinary account has nothing here.
func TestRewinds_KeysAndOrdinaryAccounts(t *testing.T) {
	g := newRewindRig(t, false)
	st := g.storage("main")
	g.write(g.token(g.email, "read,write"), "main://a.txt", "one")
	at := rewindMoment()
	g.write(g.token(g.email, "read,write"), "main://a.txt", "three")

	key := g.token(g.email, "admin")
	call := func(tok, method, path string, body any) (int, map[string]any) {
		resp := aiReq(t, &http.Client{}, method, g.srv.URL+path, tok, body)
		defer resp.Body.Close()
		out := map[string]any{}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	status, out := call(key, http.MethodPost, "/api/admin/rewinds", map[string]any{"storage_id": st, "at": at})
	require.Equal(t, http.StatusAccepted, status, out)
	id := int64(out["id"].(float64))
	require.Equal(t, "ready", g.until(g.client, id)["state"])
	one := fmt.Sprintf("/api/admin/rewinds/%d", id)
	q := fmt.Sprintf("?storage_id=%d&at=%s", st, at)
	looks := []string{"/api/admin/rewinds", one, one + "/items", one + "/report.csv", "/api/admin/rewinds/timeline" + q, "/api/admin/rewinds/accounts" + q}
	acts := [][2]string{{http.MethodPost, one + "/start"}, {http.MethodPost, one + "/stop"}, {http.MethodPost, one + "/resume"},
		{http.MethodPatch, one + "/items"}, {http.MethodDelete, one}}
	for _, p := range looks {
		status, _ = call(key, http.MethodGet, p, nil)
		assert.Equal(t, http.StatusOK, status, p)
	}
	for _, a := range acts {
		status, out = call(key, a[0], a[1], map[string]any{"filter": map[string]any{}, "selected": true})
		assert.Equal(t, http.StatusForbidden, status, "%v", a)
		assert.Equal(t, "rewind_session_only", out["error"], "%v: %v", a, out)
	}
	assert.Equal(t, "three", g.read(st, "a.txt"))

	testutil.SeedRegularUser(t, g.store, "member@example.com", "Member!12345")
	member := freshClient(t)
	testutil.LoginAs(t, g.srv, member, "member@example.com", "Member!12345")
	for _, tok := range []string{g.token(g.email, "admin,root:main://docs"), g.token("member@example.com", "read,write"), g.token(g.email, "read,write")} {
		for _, p := range looks {
			status, _ = call(tok, http.MethodGet, p, nil)
			assert.Contains(t, []int{http.StatusForbidden, http.StatusUnauthorized}, status, p)
		}
		status, _ = call(tok, http.MethodPost, "/api/admin/rewinds", map[string]any{"storage_id": st, "at": at})
		assert.Contains(t, []int{http.StatusForbidden, http.StatusUnauthorized}, status)
	}
	for _, p := range looks {
		status, _ = g.ask(member, http.MethodGet, p, nil)
		assert.Equal(t, http.StatusForbidden, status, p)
	}
	for _, a := range acts {
		status, _ = g.ask(member, a[0], a[1], map[string]any{})
		assert.Equal(t, http.StatusForbidden, status, "%v", a)
	}
}

// A tenant's administrator goes back on the tenant's own storage; every other
// one, and everything about it, is not there. Going back on one changes no byte
// of another.
//
// Break: ownsAlone answering ownedAlone for a foreign storage: beta reads
// gamma's list of files.
func TestRewinds_TenantsStayApart(t *testing.T) {
	g := newRewindRig(t, true)
	ctx := context.Background()
	beta, betaAdmin, betaPW := seedTenant(t, g.store, "beta", "admin@beta.test", false)
	gamma, gammaAdmin, _ := seedTenant(t, g.store, "gamma", "admin@gamma.test", false)
	mine, theirs, shared, nobodys := g.storage("beta-own", beta), g.storage("gamma-own", gamma), g.storage("shared", beta, gamma), g.storage("unlinked")
	betaTok, gammaTok, opTok := g.token(betaAdmin, "read,write,delete"), g.token(gammaAdmin, "read,write,delete"), g.token(g.email, "read,write,delete")
	save := func(body string) {
		g.write(betaTok, "beta-own://f.txt", body)
		g.write(gammaTok, "gamma-own://f.txt", body)
		g.write(gammaTok, "shared://f.txt", body)
		g.write(opTok, "unlinked://f.txt", body)
	}
	save("then")
	atText := rewindMoment()
	at, err := time.Parse(time.RFC3339Nano, atText)
	require.NoError(t, err)
	save("later")

	tenant := freshClient(t)
	testutil.LoginAs(t, g.srv, tenant, betaAdmin, betaPW)
	foreign, x := g.preview(g.client, theirs, at)
	require.Equal(t, "ready", x["state"], "the platform's administrator may on every storage")

	for name, c := range map[string]struct {
		storage int64
		status  int
		code    string
	}{
		"another tenant's":    {theirs, http.StatusNotFound, "rewind_storage_not_found"},
		"no tenant's":         {nobodys, http.StatusNotFound, "rewind_storage_not_found"},
		"one that is not":     {9999, http.StatusNotFound, "rewind_storage_not_found"},
		"shared with another": {shared, http.StatusForbidden, "rewind_shared_storage"},
	} {
		q := fmt.Sprintf("?storage_id=%d&at=%s", c.storage, atText)
		for path, method := range map[string]string{"/api/admin/rewinds": http.MethodPost, "/api/admin/rewinds/timeline" + q: http.MethodGet, "/api/admin/rewinds/accounts" + q: http.MethodGet} {
			var body any
			if method == http.MethodPost {
				body = map[string]any{"storage_id": c.storage, "at": atText}
			}
			status, out := g.ask(tenant, method, path, body)
			assert.Equal(t, c.status, status, "%s %s: %v", name, path, out)
			assert.Equal(t, c.code, out["error"], "%s %s", name, path)
		}
	}
	// The rewind of another tenant's storage answers as one that never was.
	for _, a := range [][2]string{{http.MethodGet, ""}, {http.MethodGet, "/items"}, {http.MethodGet, "/report.csv"}, {http.MethodPatch, "/items"},
		{http.MethodPost, "/start"}, {http.MethodPost, "/stop"}, {http.MethodPost, "/resume"}, {http.MethodDelete, ""}} {
		s1, r1 := doReq(t, tenant, a[0], g.srv.URL+fmt.Sprintf("/api/admin/rewinds/%d%s", foreign, a[1]), map[string]any{})
		s2, r2 := doReq(t, tenant, a[0], g.srv.URL+"/api/admin/rewinds/99999"+a[1], map[string]any{})
		assert.Equal(t, http.StatusNotFound, s1, "%v: %s", a, r1)
		assert.Equal(t, s2, s1, "%v", a)
		assert.Equal(t, string(r2), string(r1), "%v", a)
	}
	status, list := g.ask(tenant, http.MethodGet, "/api/admin/rewinds", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Empty(t, list["items"], "beta has none yet")

	id, x := g.preview(tenant, mine, at)
	require.Equal(t, "ready", x["state"], x)
	status, list = g.ask(tenant, http.MethodGet, "/api/admin/rewinds", nil)
	require.Equal(t, http.StatusOK, status)
	require.Len(t, list["items"], 1)
	status, list = g.ask(g.client, http.MethodGet, "/api/admin/rewinds", nil)
	require.Equal(t, http.StatusOK, status)
	require.Len(t, list["items"], 2, "the platform's administrator sees both")

	status, out := g.ask(tenant, http.MethodPost, fmt.Sprintf("/api/admin/rewinds/%d/start", id), nil)
	require.Equal(t, http.StatusOK, status, out)
	require.Equal(t, "done", g.until(tenant, id)["state"])
	assert.Equal(t, "then", g.read(mine, "f.txt"))
	for _, st := range []int64{theirs, shared, nobodys} {
		assert.Equal(t, "later", g.read(st, "f.txt"), "storage %d is not beta's", st)
	}

	// The storage is shared between the preview and the start: the run asks
	// again and does nothing.
	g.write(betaTok, "beta-own://f.txt", "later again")
	id, x = g.preview(tenant, mine, at)
	require.Equal(t, "ready", x["state"], x)
	require.NoError(t, g.store.LinkProviderStorage(ctx, gamma, mine))
	status, out = g.ask(tenant, http.MethodPost, fmt.Sprintf("/api/admin/rewinds/%d/start", id), nil)
	assert.Equal(t, http.StatusForbidden, status, out)
	assert.Equal(t, "later again", g.read(mine, "f.txt"))
}

// Permission rules are about what a person may do with a file; a tenant's
// administrator is bound by none, and a rewind is only ever theirs. So files a
// rule closes inside a folder come back with it, out of the trash and over
// what was written, and a rule on the administrator's own account changes
// nothing.
func TestRewinds_RulesInsideAFolderHoldNothingBack(t *testing.T) {
	g := newRewindRig(t, true)
	ctx := context.Background()
	beta, betaAdmin, betaPW := seedTenant(t, g.store, "beta", "admin@beta.test", false)
	st := g.storage("beta-own", beta)
	row, err := g.store.GetStorage(ctx, st)
	require.NoError(t, err)
	row.RBACEnabled = true
	require.NoError(t, g.store.UpdateStorage(ctx, row))
	tok := g.token(betaAdmin, "read,write,delete")
	files := []string{"box/ok.txt", "box/Closed/in.txt", "box/Closed/deep/run.exe", "over/Closed/in.txt"}
	for _, f := range files {
		g.write(tok, "beta-own://"+f, "then "+f)
	}
	at, err := time.Parse(time.RFC3339Nano, rewindMoment())
	require.NoError(t, err)
	g.write(tok, "beta-own://over/Closed/in.txt", "broken")
	resp := aiReq(t, &http.Client{}, http.MethodPost, g.srv.URL+"/api/ai/delete", tok, map[string]any{"path": "beta-own://box"})
	resp.Body.Close()
	require.Less(t, resp.StatusCode, 300)
	require.Equal(t, "(none)", g.read(st, "box/Closed/in.txt"))

	rule, err := g.store.CreatePermissionRule(ctx, &model.PermissionRule{Name: "Closed", Enabled: true, Permissions: perm.Standard.Strings(),
		Conditions: model.PermRuleConditions{StorageIDs: []int64{st}, Paths: []string{"**/Closed", "**/Closed/**"}},
		Effects:    map[string]string{string(perm.FilesCreate): model.PermDeny, string(perm.FilesModify): model.PermDeny, string(perm.FilesDelete): model.PermDeny},
		Settings:   model.PermRuleSettings{BlockedExtensions: []string{"exe"}}})
	require.NoError(t, err)
	u, err := g.store.GetUserByEmail(ctx, betaAdmin)
	require.NoError(t, err)
	require.NoError(t, g.store.SetUserCustomRole(ctx, u.ID, rule.ID))
	perm.Invalidate()
	t.Cleanup(perm.Invalidate)

	c := freshClient(t)
	testutil.LoginAs(t, g.srv, c, betaAdmin, betaPW)
	id, x := g.preview(c, st, at)
	require.Equal(t, "ready", x["state"], x)
	status, out := g.ask(c, http.MethodPost, fmt.Sprintf("/api/admin/rewinds/%d/start", id), nil)
	require.Equal(t, http.StatusOK, status, out)
	x = g.until(c, id)
	require.Equal(t, "done", x["state"], x)
	for _, f := range files {
		assert.Equal(t, "then "+f, g.read(st, f), f)
	}
	progress := x["progress"].(map[string]any)
	assert.EqualValues(t, 0, progress["failed"], x)
	assert.EqualValues(t, 0, progress["skipped"], x)
}
