package handlers_test

// An app in one tenant, over HTTP (handlers/tenant_apps.go): a tenant's
// administrator sees and changes their own tenant and nothing else, and an app
// that is off for a tenant answers through none of its people's doors.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

func tenantShortener(m map[string]any) {
	shortenerManifest(m)
	m["settings"] = []any{
		map[string]any{"key": "url", "type": "string", "label": map[string]any{"en": "Address", "tr": "Adres"}, "tenant_scoped": true},
		map[string]any{"key": "password", "type": "password", "label": "Password", "secret": true, "tenant_scoped": true},
		map[string]any{"key": "engine", "type": "string", "label": "Engine"},
	}
	m["setup"].(map[string]any)["tenant_scoped"] = true
}

func TestTenantApps_AnAdministratorRunsTheirOwnTenantOnly(t *testing.T) {
	f := newAppFixture(t, func(c *config.Config) { c.MultiTenant = true })
	ctx := context.Background()
	acme, _, _ := seedTenant(t, f.store, "acme", "admin@acme.test", false)
	beta, _, _ := seedTenant(t, f.store, "beta", "admin@beta.test", false)
	op := f.admin
	// This fixture's server is not testutil's, which would know the realms.
	signIn := func(realm string) *http.Client {
		c := browser(f.srv.URL)
		testutil.LoginAsIn(t, f.srv, c, realm, "admin@"+realm+".test", "TenantAdmin!1")
		return c
	}
	acmeAdmin, betaAdmin := signIn("acme"), signIn("beta")
	require.NoError(t, f.store.LinkProviderStorage(ctx, acme, f.st.ID))
	f.writeFile(t, "docs/note.txt", "hello")
	id := f.installEchoWith(t, tenantShortener)
	base := f.srv.URL
	opApp := base + fmt.Sprintf("/api/admin/app-plugins/%d", id)
	apps := base + "/api/admin/tenant/apps"

	// Until the operator has set it up there is nothing for a tenant.
	status, raw := doReq(t, acmeAdmin, http.MethodGet, apps, nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.JSONEq(t, `{"apps":[]}`, string(raw))
	for _, s := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/setup/view", map[string]any{"event": "action", "action_id": "finish"}},
		{http.MethodPost, "/setup/routes/go/bases", map[string]any{"prefix": "l", "default": true}},
		{http.MethodPost, "/setup/complete", nil},
		{http.MethodPut, "/settings", map[string]any{"values": map[string]string{"url": "https://op.example", "password": "op-secret", "engine": "op-engine"}}},
	} {
		status, raw = doReq(t, op, s.method, opApp+s.path, s.body)
		require.Less(t, status, 300, s.path+": "+string(raw))
	}

	// ── settings ──
	status, raw = doReq(t, acmeAdmin, http.MethodPut, apps+"/echo/settings", map[string]any{"values": map[string]any{"url": "https://acme.example", "password": "acme-secret"}})
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.NotContains(t, string(raw), "acme-secret", "a secret is never answered, not even to who typed it")
	assert.Contains(t, string(raw), `"value":"***"`)
	assert.NotContains(t, string(raw), "op-secret")
	assert.NotContains(t, string(raw), "engine", "a setting that is the operator's is not shown")

	status, raw = doReq(t, betaAdmin, http.MethodGet, apps+"/echo", nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.NotContains(t, string(raw), "acme")
	assert.Contains(t, string(raw), "https://op.example")
	var d struct {
		Fields []struct {
			Own          bool `json:"own"`
			InheritedSet bool `json:"inherited_set"`
		} `json:"fields"`
	}
	require.NoError(t, json.Unmarshal(raw, &d))
	require.Len(t, d.Fields, 2)
	assert.False(t, d.Fields[1].Own)
	assert.True(t, d.Fields[1].InheritedSet)

	// Another tenant, by name: the answer a tenant that is not there gets.
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, ""}, {http.MethodGet, "/echo"}, {http.MethodPut, "/echo/settings"},
		{http.MethodPut, "/echo/enabled"}, {http.MethodGet, "/echo/setup/view"}, {http.MethodPost, "/echo/setup/view"},
	} {
		status, raw = doReq(t, betaAdmin, c.method, apps+c.path+"?tenant="+itoa(acme), map[string]any{"values": map[string]any{"url": "x"}, "enabled": false})
		assert.Equal(t, http.StatusNotFound, status, c.method+" "+c.path+": "+string(raw))
	}
	// The operator's own doors are not a tenant administrator's.
	for _, c := range []struct {
		path string
		body any
	}{
		{"/setting-locks", map[string]any{"keys": []string{}}},
		{"/tenants/" + itoa(beta), map[string]any{"allowed": true}},
		{"/settings", map[string]any{"values": map[string]string{"url": "https://acme.example"}}},
	} {
		status, raw = doReq(t, acmeAdmin, http.MethodPut, opApp+c.path, c.body)
		assert.Equal(t, http.StatusForbidden, status, c.path+": "+string(raw))
	}

	status, raw = doReq(t, op, http.MethodPut, opApp+"/setting-locks", map[string]any{"keys": []string{"url"}})
	require.Equal(t, http.StatusOK, status, string(raw))
	status, raw = doReq(t, acmeAdmin, http.MethodPut, apps+"/echo/settings", map[string]any{"values": map[string]any{"url": "https://acme2.example"}})
	assert.Equal(t, http.StatusForbidden, status)
	assert.Contains(t, string(raw), "setting_locked")
	status, raw = doReq(t, acmeAdmin, http.MethodPut, apps+"/echo/settings", map[string]any{"values": map[string]any{"engine": "mine"}})
	assert.Equal(t, http.StatusForbidden, status)
	assert.Contains(t, string(raw), "not_tenant_setting")

	// ── on and off ──
	offers := func(c *http.Client) bool {
		t.Helper()
		status, raw := doReq(t, c, http.MethodGet, base+"/api/files/plugins/actions", nil)
		require.Equal(t, http.StatusOK, status, string(raw))
		var a struct {
			Actions []json.RawMessage `json:"actions"`
		}
		require.NoError(t, json.Unmarshal(raw, &a))
		return len(a.Actions) > 0
	}
	require.True(t, offers(acmeAdmin))
	run := func() (int, string) {
		status, raw := doReq(t, acmeAdmin, http.MethodPost, base+"/api/files/plugins/actions/echo/upper/run", map[string]any{"paths": []string{"main://docs/note.txt"}})
		return status, string(raw)
	}
	left := func() (jobs, queued, audit int) {
		t.Helper()
		require.NoError(t, f.sql.QueryRow("SELECT COUNT(*) FROM app_plugin_jobs").Scan(&jobs))
		require.NoError(t, f.sql.QueryRow("SELECT COUNT(*) FROM pending_ops").Scan(&queued))
		rows, err := f.store.ListAuditRecent(ctx, 500)
		require.NoError(t, err)
		for _, r := range rows {
			if r.Action == "app_plugin.action_run" {
				audit++
			}
		}
		return jobs, queued, audit
	}
	status, said := run()
	require.Equal(t, http.StatusAccepted, status, said)
	jobs, queued, audited := left()
	require.Equal(t, 1, jobs)
	require.Equal(t, 1, audited)
	status, raw = doReq(t, acmeAdmin, http.MethodPut, apps+"/echo/enabled", map[string]any{"enabled": false})
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.False(t, offers(acmeAdmin))
	assert.True(t, offers(betaAdmin))
	status, raw = doReq(t, acmeAdmin, http.MethodGet, base+"/api/files/plugins/views/echo/hello", nil)
	assert.Equal(t, http.StatusNotFound, status, "a screen: "+string(raw))
	status, said = run()
	assert.Equal(t, http.StatusNotFound, status, "a job: "+said)
	jobs2, queued2, audited2 := left()
	assert.Equal(t, []int{jobs, queued, audited}, []int{jobs2, queued2, audited2}, "a refused job leaves no job, no queue row and no audit row of a run")
	status, raw = doReq(t, acmeAdmin, http.MethodGet, base+"/api/files/plugins/users?plugin=echo&q=a", nil)
	assert.GreaterOrEqual(t, status, 400, "the people list: "+string(raw))
	status, raw = doReq(t, acmeAdmin, http.MethodGet, base+"/api/capabilities", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, string(raw), `"short_links":{"available":false}`)
	status, raw = doReq(t, betaAdmin, http.MethodGet, base+"/api/capabilities", nil)
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, string(raw), `"short_links":{"available":true}`)
	status, raw = doReq(t, acmeAdmin, http.MethodPut, apps+"/echo/enabled", map[string]any{"enabled": true})
	require.Equal(t, http.StatusOK, status, string(raw))

	status, raw = doReq(t, op, http.MethodPut, opApp+"/tenants/"+itoa(acme), map[string]any{"allowed": false})
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.False(t, offers(acmeAdmin))
	status, raw = doReq(t, acmeAdmin, http.MethodPut, apps+"/echo/enabled", map[string]any{"enabled": true})
	assert.Equal(t, http.StatusForbidden, status)
	assert.Contains(t, string(raw), "app_off_for_tenant")
	status, raw = doReq(t, op, http.MethodPut, opApp+"/tenants/99999", map[string]any{"allowed": false})
	assert.Equal(t, http.StatusNotFound, status, string(raw))
	status, raw = doReq(t, op, http.MethodPut, opApp+"/tenants/"+itoa(acme), map[string]any{"allowed": true})
	require.Equal(t, http.StatusOK, status, string(raw))

	// ── setup ──
	status, raw = doReq(t, acmeAdmin, http.MethodPost, apps+"/echo/setup/view", map[string]any{"event": "action", "action_id": "finish", "data": map[string]any{"answer": "ours"}})
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.Contains(t, string(raw), "done_at")
	status, raw = doReq(t, betaAdmin, http.MethodGet, apps, nil)
	require.Equal(t, http.StatusOK, status)
	assert.NotContains(t, string(raw), "done_at")

	// ── the audit trail names the tenant and the settings, never a value ──
	rows, err := f.store.ListAuditRecent(ctx, 200)
	require.NoError(t, err)
	seen := map[string]bool{}
	for _, r := range rows {
		seen[r.Action] = true
		meta, _ := json.Marshal(r.Metadata)
		assert.NotContains(t, string(meta), "acme-secret", r.Action)
	}
	for _, a := range []string{"tenant_app.settings_set", "tenant_app.enabled_set", "tenant_app.setup", "app_plugin.tenant_set", "app_plugin.setting_locks"} {
		assert.True(t, seen[a], a)
	}
}

func TestTenantApps_ASingleTenantInstallHasNone(t *testing.T) {
	f := newAppFixture(t, nil)
	id := f.installEchoWith(t, nil)
	status, raw := doReq(t, f.admin, http.MethodGet, f.srv.URL+"/api/admin/tenant/apps", nil)
	assert.Equal(t, http.StatusConflict, status, string(raw))
	status, raw = doReq(t, f.admin, http.MethodGet, f.srv.URL+fmt.Sprintf("/api/admin/app-plugins/%d/tenants", id), nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.Contains(t, string(raw), `"multi_tenant":false`)
}
