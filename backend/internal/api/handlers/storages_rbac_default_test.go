package handlers_test

// Task #381: a new storage is born with per-item access control on, from one
// default (model.RBACEnabledFor) on every way a storage is made - the panel's
// form and REST, the admin MCP tool, the CLI (cmd/filex) and the environment's
// seed (internal/server). An explicit false stays off, and a saved storage is
// never changed by it (internal/db/upgrade_rbac_kept_test.go).
//
// The other half: a storage with access control off, on an install where a
// sign-in provider opens an account for anybody at a first sign-in, is open to
// every newcomer with the access of their role. The administrator is told so
// on the storage list and page (`open_first_sign_in`) and on the Identity
// providers page (`open_storages`); a tenant's administrator is not told about
// providers it does not manage.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// Break: set st.RBACEnabled = said.RBACEnabled != nil && *said.RBACEnabled in
// Storages.Create (the zero value again) - the storage nobody chose for comes
// back open to every signed-in account.
func TestStorages_CreateTurnsPerItemAccessControlOnUnlessSaidOtherwise(t *testing.T) {
	srv, client, store := testutil.NewTestServer(t)
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)
	ctx := context.Background()

	for _, c := range []struct {
		name string
		said any // nil = rbac_enabled left out of the body
		want bool
	}{
		{"unsaid", nil, true},
		{"said-on", true, true},
		{"said-off", false, false},
	} {
		body := map[string]any{
			"name": c.name, "driver": "local", "enabled": false,
			"config": map[string]any{"path": t.TempDir()},
		}
		if c.said != nil {
			body["rbac_enabled"] = c.said
		}
		code, out := postStorage(t, client, srv.URL, body)
		require.Equal(t, http.StatusOK, code, "%s: %v", c.name, out)
		assert.Equal(t, c.want, out["rbac_enabled"], "%s: the answer", c.name)

		saved, err := store.GetStorage(ctx, int64(out["id"].(float64)))
		require.NoError(t, err)
		assert.Equal(t, c.want, saved.RBACEnabled, "%s: the saved row", c.name)
	}
}

// The new-storage form's switch starts from the descriptor, so it cannot
// disagree with the API about the default.
//
// Break: leave DefaultRBACEnabled unset in StorageDrivers.List.
func TestAdmin_StorageDrivers_SayTheirDefaultAccessControl(t *testing.T) {
	srv, client, store := testutil.NewTestServer(t)
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)

	resp, err := client.Get(srv.URL + "/api/admin/storage-drivers")
	require.NoError(t, err)
	defer resp.Body.Close()
	var got []storage.Descriptor
	testutil.ReadJSON(t, resp, &got)
	require.NotEmpty(t, got)
	for _, d := range got {
		assert.True(t, d.DefaultRBACEnabled, d.Driver)
		assert.Equal(t, model.RBACEnabledFor(nil), d.DefaultRBACEnabled, d.Driver)
	}
}

// The admin MCP tool runs the same handler, and so the same default.
//
// Break: as TestStorages_CreateTurnsPerItemAccessControlOnUnlessSaidOtherwise.
func TestAIAdmin_StoragesCreateTurnsPerItemAccessControlOn(t *testing.T) {
	f := newDoorFix(t)
	adm := testutil.NewAPIToken(t, f.Store, f.AdminID, "mcp,admin")

	tl, status, res := adminTool(t, f.URL, adm, "admin_storages_create", map[string]any{"body": map[string]any{
		"name": "ajan", "driver": "local", "enabled": false, "config": map[string]any{"path": t.TempDir()},
	}})
	require.False(t, tl.IsError, tl.Text)
	require.Equal(t, http.StatusOK, status, "%v", res)
	assert.Equal(t, true, res["rbac_enabled"], "an agent that says nothing makes a storage with access control on")

	tl, status, res = adminTool(t, f.URL, adm, "admin_storages_create", map[string]any{"body": map[string]any{
		"name": "ajan-acik", "driver": "local", "enabled": false, "rbac_enabled": false,
		"config": map[string]any{"path": t.TempDir()},
	}})
	require.False(t, tl.IsError, tl.Text)
	require.Equal(t, http.StatusOK, status, "%v", res)
	assert.Equal(t, false, res["rbac_enabled"], "an explicit false stays off")
}

// adminStorageRows reads the admin storage list, by name.
func adminStorageRows(t *testing.T, client *http.Client, base string) map[string]map[string]any {
	t.Helper()
	status, raw := doReq(t, client, http.MethodGet, base+"/api/admin/storages", nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	var rows []map[string]any
	require.NoError(t, json.Unmarshal(raw, &rows), string(raw))
	out := map[string]map[string]any{}
	for _, r := range rows {
		out[r["name"].(string)] = r
	}
	return out
}

// openDoorNames is a row's open_first_sign_in, as provider slugs (nil when the
// field is absent).
func openDoorNames(t *testing.T, row map[string]any) []string {
	t.Helper()
	require.NotNil(t, row, "no such storage in the list")
	doors, ok := row["open_first_sign_in"].([]any)
	if !ok {
		require.Nil(t, row["open_first_sign_in"], "open_first_sign_in is a list or absent: %v", row)
		return nil
	}
	var out []string
	for _, d := range doors {
		m := d.(map[string]any)
		out = append(out, m["name"].(string))
		assert.NotEmpty(t, m["driver"], "each provider says its kind: %v", m)
	}
	return out
}

// openStorageNames is the Identity providers page's open_storages, by name.
func openStorageNames(t *testing.T, client *http.Client, base string) []string {
	t.Helper()
	status, raw := doReq(t, client, http.MethodGet, base+"/api/admin/auth-providers", nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	var body struct {
		OpenStorages *[]struct {
			ID        int64            `json:"id"`
			Name      string           `json:"name"`
			Providers []map[string]any `json:"providers"`
		} `json:"open_storages"`
	}
	require.NoError(t, json.Unmarshal(raw, &body), string(raw))
	require.NotNil(t, body.OpenStorages, "open_storages is always said, [] when nothing is open: %s", raw)
	out := []string{}
	for _, s := range *body.OpenStorages {
		require.NotEmpty(t, s.Providers, "a listed storage names its providers: %s", raw)
		out = append(out, s.Name)
	}
	return out
}

// The owner's measurement, as a test: an SSO provider that opens an account
// for anybody, a new storage made without saying anything and one made with
// access control off. The newcomer opens only the second, and the warning is
// on it alone; it goes when the provider admits only some groups, and when the
// storage's access control is turned on.
//
// Break: make Storages.Create default rbac_enabled to false again - the
// newcomer opens `yeni` too. Or answer nil from openToFirstSignIn - no warning.
func TestFirstSignIn_ANewSSOAccountDoesNotSeeANewStorage(t *testing.T) {
	idp := newAdaIssuer(t, "right-secret")
	srv, client, _, _, _ := liveServer(t, nil)

	cfg := map[string]any{
		"issuer": idp.Issuer(), "client_id": "filex", "client_secret": "right-secret",
		"redirect_url": srv.URL + "/api/auth/oidc/callback",
	}
	status, body := patchProvider(t, client, srv.URL, "oidc", map[string]any{"enabled": true, "config": cfg})
	require.Equal(t, http.StatusOK, status, "%v", body)

	code, out := postStorage(t, client, srv.URL, map[string]any{
		"name": "yeni", "driver": "local", "enabled": true, "config": map[string]any{"path": t.TempDir()},
	})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, true, out["rbac_enabled"])
	code, out = postStorage(t, client, srv.URL, map[string]any{
		"name": "acik", "driver": "local", "enabled": true, "rbac_enabled": false,
		"config": map[string]any{"path": t.TempDir()},
	})
	require.Equal(t, http.StatusOK, code, out)
	acikID := strconv.FormatInt(int64(out["id"].(float64)), 10)

	// The warning: on the storage left open, on its page, and on the
	// Identity providers page.
	rows := adminStorageRows(t, client, srv.URL)
	assert.Nil(t, openDoorNames(t, rows["yeni"]), "access control on: nothing to warn about")
	assert.Equal(t, []string{"oidc"}, openDoorNames(t, rows["acik"]))
	status, raw := doReq(t, client, http.MethodGet, srv.URL+"/api/admin/storages/"+acikID, nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	var one map[string]any
	require.NoError(t, json.Unmarshal(raw, &one))
	assert.Equal(t, []string{"oidc"}, openDoorNames(t, one), "the storage page says it too")
	assert.Equal(t, []string{"acik"}, openStorageNames(t, client, srv.URL))

	// The newcomer: an account the provider opens at this sign-in.
	ada, ok, who := oidcBrowser(t, srv.URL)
	require.True(t, ok, "the provider opens an account for the newcomer")
	require.Equal(t, "ada@idp.example", who)
	status, raw = doReq(t, ada, http.MethodGet, srv.URL+"/api/files/quota/storages", nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	usage := readUsage(t, raw)
	_, _, seesNew := usage.byName("yeni")
	assert.False(t, seesNew, "a new storage is not open to a newcomer: %s", raw)
	_, _, seesOpen := usage.byName("acik")
	assert.True(t, seesOpen, "the storage left open is, as the warning says: %s", raw)

	// The provider admits only some groups: the warning goes.
	status, body = patchProvider(t, client, srv.URL, "oidc", map[string]any{"config": map[string]any{
		"allowed_groups": "staff", "role_claim": "groups",
	}})
	require.Equal(t, http.StatusOK, status, "%v", body)
	assert.Nil(t, openDoorNames(t, adminStorageRows(t, client, srv.URL)["acik"]))
	assert.Empty(t, openStorageNames(t, client, srv.URL))

	// Open to anybody again, then the storage's access control on: gone again.
	status, body = patchProvider(t, client, srv.URL, "oidc", map[string]any{"config": map[string]any{"allowed_groups": ""}})
	require.Equal(t, http.StatusOK, status, "%v", body)
	assert.Equal(t, []string{"oidc"}, openDoorNames(t, adminStorageRows(t, client, srv.URL)["acik"]))
	status, raw = doReq(t, client, http.MethodPatch, srv.URL+"/api/admin/storages/"+acikID, map[string]any{"rbac_enabled": true})
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.Nil(t, openDoorNames(t, adminStorageRows(t, client, srv.URL)["acik"]))
	assert.Empty(t, openStorageNames(t, client, srv.URL))
}

// Nothing to warn about where no provider opens accounts: the test harness
// signs in with passwords only (`local`, whose accounts an administrator
// makes), so a storage with access control off is no newcomer's.
//
// Break: count `local` among the providers that open accounts (drop the
// FirstLoginReporter check from authsetup.Entry.OpensToAnyone).
func TestOpenFirstSignIn_NotSaidWithoutAProviderThatOpensAccounts(t *testing.T) {
	srv, client, store := testutil.NewTestServer(t)
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)

	code, out := postStorage(t, client, srv.URL, map[string]any{
		"name": "acik", "driver": "local", "enabled": false, "rbac_enabled": false,
		"config": map[string]any{"path": t.TempDir()},
	})
	require.Equal(t, http.StatusOK, code, out)
	assert.Nil(t, openDoorNames(t, adminStorageRows(t, client, srv.URL)["acik"]))
	assert.Empty(t, openStorageNames(t, client, srv.URL))
}

// On a multi-tenant install a provider opens accounts in the tenants it is
// bound to, and a tenant's accounts reach the storages linked to it: a storage
// is warned about only with the providers whose newcomers would really open
// it. A tenant's administrator manages no provider and is told nothing.
//
// Break: warn about every storage with access control off with every open
// provider (ignore the tenant pairing in openToFirstSignIn) - `ana` is listed
// with corp-sso. Or drop callerSeesInstance - the tenant admin is told.
func TestOpenFirstSignIn_PerTenantAndNotToATenantAdmin(t *testing.T) {
	srv, client, store := testutil.NewTestServerCfg(t, func(c *config.Config) {
		c.MultiTenant = true
		c.SecretKey = liveTestKey
	})
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)
	betaID, betaAdmin, betaPW := seedTenant(t, store, "beta", "admin@beta.test", false)

	idp := newAdaIssuer(t, "corp-secret")
	status, raw := doReq(t, client, http.MethodPost, srv.URL+"/api/admin/auth-providers", map[string]any{
		"driver": "oidc", "slug": "corp-sso", "label": "Corp SSO", "enabled": true,
		"tenants": []int64{betaID},
		"config": map[string]any{"issuer": idp.Issuer(), "client_id": "filex", "client_secret": "corp-secret",
			"redirect_url": srv.URL + "/api/auth/oidc/callback", "role_claim": "groups"},
	})
	require.Equal(t, http.StatusCreated, status, string(raw))

	mk := func(name string, rbac, link bool) int64 {
		code, out := postStorage(t, client, srv.URL, map[string]any{
			"name": name, "driver": "local", "enabled": false, "rbac_enabled": rbac,
			"config": map[string]any{"path": t.TempDir()},
		})
		require.Equal(t, http.StatusOK, code, "%s: %v", name, out)
		id := int64(out["id"].(float64))
		if link {
			st, raw := doReq(t, client, http.MethodPost,
				srv.URL+"/api/admin/providers/"+strconv.FormatInt(betaID, 10)+"/storages", map[string]any{"storage_id": id})
			require.Less(t, st, 300, "link %s to beta: %s", name, raw)
		}
		return id
	}
	betaOpenID := mk("beta-acik", false, true)
	mk("beta-kapali", true, true)
	mk("ana", false, false)

	rows := adminStorageRows(t, client, srv.URL)
	assert.Equal(t, []string{"corp-sso"}, openDoorNames(t, rows["beta-acik"]),
		"beta's newcomers reach it, through beta's provider")
	assert.Nil(t, openDoorNames(t, rows["beta-kapali"]), "access control on")
	assert.Nil(t, openDoorNames(t, rows["ana"]),
		"corp-sso opens accounts in beta only, and beta's accounts do not reach this storage")
	assert.Equal(t, []string{"beta-acik"}, openStorageNames(t, client, srv.URL))

	// beta's administrator manages the storages linked to beta and no provider.
	jar, _ := cookiejar.New(nil)
	tenantAdmin := &http.Client{Jar: jar}
	testutil.LoginAs(t, srv, tenantAdmin, betaAdmin, betaPW)
	theirs := adminStorageRows(t, tenantAdmin, srv.URL)
	require.Contains(t, theirs, "beta-acik", "the test measures a storage the tenant admin does see")
	for name, row := range theirs {
		assert.NotContains(t, row, "open_first_sign_in", "%s: a tenant admin is not told about providers", name)
	}
	status, raw = doReq(t, tenantAdmin, http.MethodGet, srv.URL+"/api/admin/storages/"+strconv.FormatInt(betaOpenID, 10), nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.NotContains(t, string(raw), "open_first_sign_in")
	status, _ = doReq(t, tenantAdmin, http.MethodGet, srv.URL+"/api/admin/auth-providers", nil)
	assert.Equal(t, http.StatusForbidden, status, "nor on the Identity providers page, which is the platform's")
}
