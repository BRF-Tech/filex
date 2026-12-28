package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// Where a storage points is the platform operator's (storages_location.go,
// GHSA-fq96-c5q8-9p75).

type locationFix struct {
	srv              string
	operator, tenant *http.Client
	store            db.Store
	id               int64 // acme's own storage, on acmeDir
	acmeDir, betaDir string
	tenantID         int64
}

func newLocationFix(t *testing.T) *locationFix {
	t.Helper()
	srv, client, store := testutil.NewTestServerCfg(t, func(c *config.Config) {
		c.MultiTenant = true
		c.SecretKey = liveTestKey
	})
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)
	root := t.TempDir()
	f := &locationFix{
		srv: srv.URL, operator: client, store: store,
		acmeDir: filepath.Join(root, "acme"), betaDir: filepath.Join(root, "beta"),
	}
	require.NoError(t, os.MkdirAll(f.acmeDir, 0o755))
	require.NoError(t, os.MkdirAll(f.betaDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(f.betaDir, "contract.txt"), []byte("x"), 0o644))

	code, out := postStorage(t, client, srv.URL, map[string]any{
		"name": "acme-files", "driver": "local", "enabled": false, "config": map[string]any{"path": f.acmeDir},
	})
	require.Equal(t, http.StatusOK, code, out)
	f.id = storageID(t, out)
	pid, tEmail, tPW := seedTenant(t, store, "acme", "boss@acme.test", false)
	code, raw := doReq(t, client, http.MethodPost,
		srv.URL+"/api/admin/providers/"+strconv.FormatInt(pid, 10)+"/storages", map[string]any{"storage_id": f.id})
	require.Less(t, code, 300, "link: %s", raw)
	u, err := store.GetUserByEmail(context.Background(), tEmail)
	require.NoError(t, err)
	f.tenantID = u.ID
	f.tenant = freshClient(t)
	testutil.LoginAs(t, srv, f.tenant, tEmail, tPW)
	return f
}

func (f *locationFix) post(t *testing.T, c *http.Client, path string, body map[string]any) (int, map[string]any) {
	t.Helper()
	code, raw := doReq(t, c, http.MethodPost, f.srv+path, body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return code, out
}

func (f *locationFix) savedPath(t *testing.T) string {
	t.Helper()
	st, err := f.store.GetStorage(context.Background(), f.id)
	require.NoError(t, err)
	require.Equal(t, "local", st.Driver)
	cfg := map[string]any{}
	require.NoError(t, json.Unmarshal(st.ConfigJSON, &cfg))
	return storage.ConfigString(cfg, "path", "root")
}

func assertOperatorOnly(t *testing.T, code int, out map[string]any) {
	t.Helper()
	assert.Equal(t, http.StatusForbidden, code, "%v", out)
	assert.Equal(t, "supertenant_only", out["error"], "%v", out)
}

// Break: return next unchanged from keepStorageLocation for every caller -
// the save answers 200 and the storage serves beta's folder.
func TestStorageLocation_TenantAdminCannotMoveTheirStorage(t *testing.T) {
	f := newLocationFix(t)
	for name, body := range map[string]map[string]any{
		"another path":     {"config": map[string]any{"path": f.betaDir}},
		"the parent":       {"config": map[string]any{"path": filepath.Dir(f.acmeDir)}},
		"the older key":    {"config": map[string]any{"root": f.betaDir}},
		"symlinks":         {"config": map[string]any{"path": f.acmeDir, "follow_symlinks": true}},
		"another driver":   {"driver": "sftp", "config": map[string]any{"host": "127.0.0.1", "user": "u", "root": "/x"}},
		"driver, same map": {"driver": "webdav"},
	} {
		t.Run(name, func(t *testing.T) {
			code, out := patchStorage(t, f.tenant, f.srv, f.id, body)
			assertOperatorOnly(t, code, out)
			assert.Equal(t, f.acmeDir, f.savedPath(t), "the refused save changed nothing")
		})
	}

	// The other key planted beside the unchanged one is not stored.
	code, out := patchStorage(t, f.tenant, f.srv, f.id, map[string]any{"config": map[string]any{"path": f.acmeDir, "root": f.betaDir}})
	require.Equal(t, http.StatusOK, code, out)
	st, err := f.store.GetStorage(context.Background(), f.id)
	require.NoError(t, err)
	assert.NotContains(t, string(st.ConfigJSON), `"root"`)
}

// The rest of the storage stays the tenant's, and the form sent back as it was
// shown is no change.
func TestStorageLocation_TenantAdminSavesTheRest(t *testing.T) {
	f := newLocationFix(t)
	code, row := storageRow(t, f.tenant, f.srv, f.id)
	require.Equal(t, http.StatusOK, code, row)

	code, out := patchStorage(t, f.tenant, f.srv, f.id, row)
	require.Equal(t, http.StatusOK, code, "saved as shown: %v", out)

	code, out = patchStorage(t, f.tenant, f.srv, f.id, map[string]any{
		"name": "acme-docs", "read_only": true, "rbac_enabled": false, "sync_interval_s": 1200,
		"config": map[string]any{"path": f.acmeDir + "/", "scan_exclude": "*.tmp"},
	})
	require.Equal(t, http.StatusOK, code, out)
	st, err := f.store.GetStorage(context.Background(), f.id)
	require.NoError(t, err)
	assert.Equal(t, "acme-docs", st.Name)
	assert.True(t, st.ReadOnly)
	assert.Contains(t, string(st.ConfigJSON), "*.tmp")
	assert.Equal(t, f.acmeDir, f.savedPath(t), "the path stays as the operator wrote it")
}

// A remote storage's credentials come back masked; saving them so, and typing
// a new password, are the tenant's. The user and the host are not.
func TestStorageLocation_MaskedCredentials(t *testing.T) {
	f := newLocationFix(t)
	code, out := patchStorage(t, f.operator, f.srv, f.id, map[string]any{"driver": "sftp", "sync_mode": "poll", "config": map[string]any{
		"host": "nas.invalid", "port": 22, "user": "acme", "password": "old", "root": "/srv/acme"}})
	require.Equal(t, http.StatusOK, code, out)

	cfg := func() map[string]any {
		st, err := f.store.GetStorage(context.Background(), f.id)
		require.NoError(t, err)
		m := map[string]any{}
		require.NoError(t, json.Unmarshal(st.ConfigJSON, &m))
		return m
	}
	code, row := storageRow(t, f.tenant, f.srv, f.id)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, storage.SecretMask, row["config"].(map[string]any)["password"])
	code, out = patchStorage(t, f.tenant, f.srv, f.id, row)
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, "old", cfg()["password"])

	next := row["config"].(map[string]any)
	next["password"] = "new"
	code, out = patchStorage(t, f.tenant, f.srv, f.id, map[string]any{"config": next})
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, "new", cfg()["password"])

	next["host"] = "127.0.0.1"
	code, out = patchStorage(t, f.tenant, f.srv, f.id, map[string]any{"config": next})
	assertOperatorOnly(t, code, out)
	assert.Equal(t, "nas.invalid", cfg()["host"])
}

// Create, Discover, and Test of anything but their own storage where it is.
func TestStorageLocation_TenantAdminOpensNothingElse(t *testing.T) {
	f := newLocationFix(t)
	other := map[string]any{"path": f.betaDir}

	code, out := f.post(t, f.tenant, "/api/admin/storages", map[string]any{"name": "mine", "driver": "local", "config": other})
	assertOperatorOnly(t, code, out)
	for _, body := range []map[string]any{
		{"driver": "local", "config": map[string]any{"path": filepath.Dir(f.betaDir)}},
		{"id": f.id, "driver": "local", "config": map[string]any{"path": f.acmeDir}},
	} {
		code, out = f.post(t, f.tenant, "/api/admin/storages/discover", body)
		assertOperatorOnly(t, code, out)
		assert.NotContains(t, out, "folders")
	}
	for _, body := range []map[string]any{
		{"driver": "local", "config": other},
		{"driver": "local", "config": map[string]any{"path": f.acmeDir}}, // names no saved storage
		{"id": f.id, "driver": "local", "config": other},
		{"id": f.id, "driver": "ftp", "config": map[string]any{"host": "127.0.0.1", "root": "/x"}},
	} {
		code, out = f.post(t, f.tenant, "/api/admin/storages/test", body)
		assertOperatorOnly(t, code, out)
		assert.NotContains(t, out, "sample_listing")
	}
	code, out = f.post(t, f.tenant, "/api/admin/storages/test",
		map[string]any{"id": f.id, "driver": "local", "config": map[string]any{"path": f.acmeDir}})
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, true, out["ok"], "their own storage, where it is: %v", out)
}

// The agent API and the MCP tools are the same doors.
func TestStorageLocation_AgentDoors(t *testing.T) {
	f := newLocationFix(t)
	tok := testutil.NewAPIToken(t, f.store, f.tenantID, "mcp,admin")
	other := map[string]any{"path": f.betaDir}
	idPath := "/api/ai/admin/storages/" + strconv.FormatInt(f.id, 10)

	for _, c := range []struct {
		method, path string
		body         map[string]any
	}{
		{http.MethodPatch, idPath, map[string]any{"config": other}},
		{http.MethodPost, "/api/ai/admin/storages", map[string]any{"name": "mine", "driver": "local", "config": other}},
		{http.MethodPost, "/api/ai/admin/storages/test", map[string]any{"driver": "local", "config": other}},
	} {
		resp := aiReq(t, http.DefaultClient, c.method, f.srv+c.path, tok, c.body)
		out := map[string]any{}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		_ = resp.Body.Close()
		assertOperatorOnly(t, resp.StatusCode, out)
	}
	for tool, args := range map[string]map[string]any{
		"admin_storages_update": {"id": f.id, "body": map[string]any{"config": other}},
		"admin_storages_create": {"body": map[string]any{"name": "mine", "driver": "local", "config": other}},
		"admin_storages_test":   {"body": map[string]any{"driver": "local", "config": other}},
	} {
		tl := doorCall(t, f.srv, tok, tool, args)
		assert.Contains(t, tl.Raw, "supertenant_only", tool)
	}
	assert.Equal(t, f.acmeDir, f.savedPath(t))
}

// opensAndMovesAnything is what the operator, and every administrator of a
// single-tenant install, could always do.
func opensAndMovesAnything(t *testing.T, f *locationFix, c *http.Client) {
	t.Helper()
	code, out := f.post(t, c, "/api/admin/storages/discover",
		map[string]any{"driver": "local", "config": map[string]any{"path": filepath.Dir(f.acmeDir)}})
	require.Equal(t, http.StatusOK, code, out)
	assert.Len(t, out["folders"], 2)
	code, out = f.post(t, c, "/api/admin/storages/test",
		map[string]any{"driver": "local", "config": map[string]any{"path": f.betaDir}})
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, true, out["ok"])
	code, out = patchStorage(t, c, f.srv, f.id, map[string]any{
		"config": map[string]any{"path": f.betaDir, "follow_symlinks": true}})
	require.Equal(t, http.StatusOK, code, out)
	got := out["config"].(map[string]any)
	assert.Equal(t, f.betaDir, got["path"])
	assert.Equal(t, true, got["follow_symlinks"])
}

func TestStorageLocation_OperatorMovesStorages(t *testing.T) {
	f := newLocationFix(t)
	opensAndMovesAnything(t, f, f.operator)
}

func TestStorageLocation_SingleTenantUnchanged(t *testing.T) {
	srv, client, store := testutil.NewTestServer(t)
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)
	root := t.TempDir()
	f := &locationFix{srv: srv.URL, store: store, acmeDir: filepath.Join(root, "acme"), betaDir: filepath.Join(root, "beta")}
	require.NoError(t, os.MkdirAll(f.acmeDir, 0o755))
	require.NoError(t, os.MkdirAll(f.betaDir, 0o755))
	code, out := postStorage(t, client, srv.URL, map[string]any{
		"name": "files", "driver": "local", "enabled": false, "config": map[string]any{"path": f.acmeDir}})
	require.Equal(t, http.StatusOK, code, out)
	f.id = storageID(t, out)
	opensAndMovesAnything(t, f, client)
}
