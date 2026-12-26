package handlers_test

// A tenant's allowed email domains (GitHub #193, docs/TENANT-ADMIN.md
// "Allowed email domains"), over the real router with two tenants:
//
//   - the platform operator sets the list; it is stored in one spelling and
//     a wrong entry is refused by name; the tenant's administrator sees it and
//     cannot change it; another tenant's is never shown;
//   - EVERY door that makes an account of the tenant, or changes an account's
//     address, asks the one rule (handlers.emailProblem): the admin API, an
//     invitation, the admin API over a key, the MCP tool, a folder invitation
//     that makes an account, and a person's own profile;
//   - nobody else is bound: the platform operator (who is warned), an SSO
//     sign-in, an account that is already there, a tenant with no list.

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
)

// allowDomains sets a tenant's list as the platform operator and answers the
// list the API gave back.
func allowDomains(t *testing.T, f *mtFix, tenantID int64, domains ...string) []string {
	t.Helper()
	if domains == nil {
		domains = []string{}
	}
	status, body := sessionJSON(t, f.Super, http.MethodPatch, f.URL+"/api/admin/providers/"+idStr(tenantID),
		map[string]any{"allowed_email_domains": domains})
	require.Equal(t, http.StatusOK, status, body)
	return stringList(t, decode(t, body)["allowed_email_domains"])
}

func stringList(t *testing.T, v any) []string {
	t.Helper()
	items, ok := v.([]any)
	require.True(t, ok, "a list, never null: %#v", v)
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.(string))
	}
	return out
}

func noAccount(t *testing.T, f *mtFix, email, door string) {
	t.Helper()
	u, err := f.Store.GetUserByEmail(context.Background(), email)
	assert.True(t, err != nil || u == nil, "%s made an account for %s", door, email)
}

func TestTenantEmailDomains_TheOperatorSetsThemInOneSpelling(t *testing.T) {
	f := newMTFix(t, true)
	t.Cleanup(perm.Invalidate)
	url := f.URL + "/api/admin/providers/" + idStr(f.ProvA)

	// A tenant nobody gave a list: an empty one, never null.
	status, body := sessionJSON(t, f.Super, http.MethodGet, url, nil)
	require.Equal(t, http.StatusOK, status, body)
	assert.Empty(t, stringList(t, decode(t, body)["allowed_email_domains"]))

	// Every way a person writes a domain is one spelling; a repeat is one
	// entry; an internationalised name is shown the way it is read.
	got := allowDomains(t, f, f.ProvA, " @Alpha.TEST ", "alpha.co.uk.", "ALPHA.test", "xn--bcher-kva.example")
	assert.Equal(t, []string{"alpha.test", "alpha.co.uk", "bücher.example"}, got)

	// A field that is not sent leaves it as it is.
	status, body = sessionJSON(t, f.Super, http.MethodPatch, url, map[string]any{"name": "Alpha Inc"})
	require.Equal(t, http.StatusOK, status, body)
	assert.Len(t, stringList(t, decode(t, body)["allowed_email_domains"]), 3)

	// What is not a domain is refused by name, and nothing of the request is
	// written.
	for _, bad := range []string{"", "  ", "alpha", "*.alpha.test", ".alpha.test", "bob@alpha.test", "alpha test", "a.com, b.com", "10.0.0.1", "-x.test", "alpha..test"} {
		status, body = sessionJSON(t, f.Super, http.MethodPatch, url, map[string]any{"name": "Renamed", "allowed_email_domains": []string{"ok.test", bad}})
		require.Equal(t, http.StatusBadRequest, status, "%q: %s", bad, body)
		out := decode(t, body)
		assert.Equal(t, "email_domain_invalid", out["error"], bad)
		assert.Equal(t, "allowed_email_domains", out["field"], bad)
		if s := strings.TrimSpace(bad); s != "" {
			assert.Contains(t, out["message"], s, "the sentence names the entry")
		}
	}
	p, err := f.Store.GetProvider(context.Background(), f.ProvA)
	require.NoError(t, err)
	assert.Equal(t, "Alpha Inc", p.Name)

	// Cleared: every address again.
	assert.Empty(t, allowDomains(t, f, f.ProvA))

	// On a new tenant, in the same request; a wrong one creates nothing.
	status, body = sessionJSON(t, f.Super, http.MethodPost, f.URL+"/api/admin/providers", map[string]any{
		"slug": "charlie", "auth_type": "local", "allowed_email_domains": []string{"nope"}})
	require.Equal(t, http.StatusBadRequest, status, body)
	status, body = sessionJSON(t, f.Super, http.MethodPost, f.URL+"/api/admin/providers", map[string]any{
		"slug": "charlie", "auth_type": "local", "allowed_email_domains": []string{"Charlie.test"}})
	require.Equal(t, http.StatusCreated, status, body)
	assert.Equal(t, []string{"charlie.test"}, stringList(t, decode(t, body)["allowed_email_domains"]))

	// The platform's own tenant: its people are the operators, whom no list
	// binds, so a list there would promise something it does not do.
	super, err := f.Store.GetSupertenant(context.Background())
	require.NoError(t, err)
	status, body = sessionJSON(t, f.Super, http.MethodPatch, f.URL+"/api/admin/providers/"+idStr(super.ID), map[string]any{"allowed_email_domains": []string{"platform.test"}})
	require.Equal(t, http.StatusBadRequest, status, body)
	assert.Equal(t, "email_domains_platform", decode(t, body)["error"])
}

func TestTenantEmailDomains_TheTenantsAdministratorSeesAndCannotChangeThem(t *testing.T) {
	f := newMTFix(t, true)
	t.Cleanup(perm.Invalidate)
	allowDomains(t, f, f.ProvA, "alpha.test")
	allowDomains(t, f, f.ProvB, "bravo-only.test")

	status, body := sessionJSON(t, f.AdminA, http.MethodGet, f.URL+"/api/admin/tenant/", nil)
	require.Equal(t, http.StatusOK, status, body)
	mine := decode(t, body)["tenant"].(map[string]any)
	assert.Equal(t, []string{"alpha.test"}, stringList(t, mine["allowed_email_domains"]))
	assert.NotContains(t, body, "bravo-only.test", "another tenant's list is not shown")

	status, body = sessionJSON(t, f.AdminA, http.MethodPatch, f.URL+"/api/admin/providers/"+idStr(f.ProvA), map[string]any{"allowed_email_domains": []string{}})
	require.Equal(t, http.StatusForbidden, status, body)
	assert.Contains(t, body, "supertenant_only")
	p, err := f.Store.GetProvider(context.Background(), f.ProvA)
	require.NoError(t, err)
	assert.Equal(t, []string{"alpha.test"}, p.AllowedEmailDomains, "unchanged")
}

// A change is in the audit row, with the list before and after.
func TestTenantEmailDomains_AChangeIsAudited(t *testing.T) {
	f := newMTFix(t, true)
	t.Cleanup(perm.Invalidate)
	allowDomains(t, f, f.ProvA, "alpha.test")
	allowDomains(t, f, f.ProvA, "alpha.test", "alpha.co.uk")
	allowDomains(t, f, f.ProvA, "alpha.test", "alpha.co.uk") // no change: nothing to say

	rows, _, err := f.Store.ListAuditFiltered(context.Background(), nil, "", nil, nil, 50, 0)
	require.NoError(t, err)
	var said [][2]any
	for _, r := range rows {
		if after, ok := r.Entry.Metadata["allowed_email_domains_after"]; ok {
			said = append(said, [2]any{r.Entry.Metadata["allowed_email_domains_before"], after})
		}
	}
	assert.Equal(t, [][2]any{
		{"alpha.test", "alpha.test, alpha.co.uk"},
		{"", "alpha.test"},
	}, said, "newest first")
}

// Every door that makes an account of the tenant, or changes an address.
func TestTenantEmailDomains_EveryDoorOfTheTenantAsksTheRule(t *testing.T) {
	f := newMTFix(t, true)
	t.Cleanup(perm.Invalidate)
	ctx := context.Background()
	f.StA.RBACEnabled = true
	require.NoError(t, f.Store.UpdateStorage(ctx, f.StA))
	require.NoError(t, f.Store.SetProviderAllowedEmailDomains(ctx, f.ProvA, []string{"alpha.test", "alpha.co.uk"}))

	adminA, err := f.Store.GetUserByEmail(ctx, "admin@alpha.test")
	require.NoError(t, err)
	key := issueToken(t, f.Store, adminA.ID, "mcp,admin", nil)

	// refused: the code, the box, and a sentence that names the domains the
	// tenant accepts.
	refused := func(t *testing.T, door string, status int, body string) {
		t.Helper()
		require.Equal(t, http.StatusBadRequest, status, "%s: %s", door, body)
		out := decode(t, body)
		assert.Equal(t, "email_domain_not_allowed", out["error"], door)
		assert.Equal(t, "email", out["field"], door)
		assert.Contains(t, out["message"], "alpha.test, alpha.co.uk", "%s: the sentence says what is accepted", door)
	}

	create := func(extra map[string]any) map[string]any {
		b := map[string]any{"role": "user"}
		for k, v := range extra {
			b[k] = v
		}
		return b
	}

	t.Run("admin API", func(t *testing.T) {
		status, body := sessionJSON(t, f.AdminA, http.MethodPost, f.URL+"/api/admin/users", create(map[string]any{"email": "bob@elsewhere.test", "password": "ProbePass!1"}))
		refused(t, "POST /api/admin/users", status, body)
		noAccount(t, f, "bob@elsewhere.test", "POST /api/admin/users")
		// A subdomain is another domain.
		status, body = sessionJSON(t, f.AdminA, http.MethodPost, f.URL+"/api/admin/users", create(map[string]any{"email": "bob@mail.alpha.test"}))
		refused(t, "a subdomain", status, body)
		status, body = sessionJSON(t, f.AdminA, http.MethodPost, f.URL+"/api/admin/users", create(map[string]any{"email": "bob@notalpha.test"}))
		refused(t, "a domain that ends alike", status, body)
		// Named its own tenant in the body: the same.
		status, body = sessionJSON(t, f.AdminA, http.MethodPost, f.URL+"/api/admin/users", create(map[string]any{"email": "bob@elsewhere.test", "provider_id": f.ProvA}))
		refused(t, "with provider_id", status, body)
		status, body = sessionJSON(t, f.AdminA, http.MethodPost, f.URL+"/api/admin/users", create(map[string]any{"email": "Bob@ALPHA.co.uk"}))
		require.Equal(t, http.StatusOK, status, body)
	})

	t.Run("an address of another tenant is refused for its domain, not as taken", func(t *testing.T) {
		status, body := sessionJSON(t, f.AdminA, http.MethodPost, f.URL+"/api/admin/users", create(map[string]any{"email": "member@bravo.test"}))
		refused(t, "another tenant's address", status, body)
	})

	t.Run("invitation", func(t *testing.T) {
		status, body := sessionJSON(t, f.AdminA, http.MethodPost, f.URL+"/api/admin/users", create(map[string]any{"email": "invited@elsewhere.test", "send_invite": true}))
		refused(t, "send_invite", status, body)
		noAccount(t, f, "invited@elsewhere.test", "send_invite")
		status, body = sessionJSON(t, f.AdminA, http.MethodPost, f.URL+"/api/admin/users", create(map[string]any{"email": "invited@alpha.test", "send_invite": true}))
		require.Equal(t, http.StatusOK, status, body)
	})

	t.Run("a delegated administrator", func(t *testing.T) {
		require.NoError(t, f.Store.SetUserPermissionOverrides(ctx, f.UserA, map[string]string{"admin.users": model.PermAllow}, nil))
		perm.Invalidate()
		status, body := sessionJSON(t, f.A, http.MethodPost, f.URL+"/api/admin/users", map[string]any{"email": "dora@elsewhere.test", "role": "viewer"})
		refused(t, "a delegated administrator", status, body)
		status, body = sessionJSON(t, f.A, http.MethodPost, f.URL+"/api/admin/users", map[string]any{"email": "dora@alpha.test", "role": "viewer"})
		require.Equal(t, http.StatusOK, status, body)
		require.NoError(t, f.Store.SetUserPermissionOverrides(ctx, f.UserA, map[string]string{}, nil))
		perm.Invalidate()
	})

	t.Run("admin API with a key", func(t *testing.T) {
		status, body := fxJSON(t, http.MethodPost, f.URL+"/api/ai/admin/users", key, create(map[string]any{"email": "key@elsewhere.test"}))
		refused(t, "/api/ai/admin/users", status, body)
		noAccount(t, f, "key@elsewhere.test", "/api/ai/admin/users")
		status, body = fxJSON(t, http.MethodPost, f.URL+"/api/ai/admin/users", key, create(map[string]any{"email": "key@alpha.test"}))
		require.Equal(t, http.StatusOK, status, body)
	})

	t.Run("MCP tool", func(t *testing.T) {
		isErr, _, text := mcpToolCall(t, f.URL, key, "admin_users_create", map[string]any{"body": create(map[string]any{"email": "tool@elsewhere.test"})})
		assert.True(t, isErr, text)
		assert.Contains(t, text, "email_domain_not_allowed")
		assert.Contains(t, text, "alpha.test, alpha.co.uk")
		noAccount(t, f, "tool@elsewhere.test", "admin_users_create")
		isErr, _, text = mcpToolCall(t, f.URL, key, "admin_users_create", map[string]any{"body": create(map[string]any{"email": "tool@alpha.test"})})
		assert.False(t, isErr, text)
	})

	t.Run("a folder invitation that makes an account", func(t *testing.T) {
		invite := func(email string) (int, string) {
			return sessionJSON(t, f.AdminA, http.MethodPost, f.URL+"/api/files/permissions/invite", map[string]any{
				"path": "alpha://", "email": email, "level": model.GrantViewer, "create_user": true, "role": model.RoleViewer})
		}
		status, body := invite("guest@elsewhere.test")
		refused(t, "permissions/invite", status, body)
		noAccount(t, f, "guest@elsewhere.test", "permissions/invite")
		status, body = invite("guest@alpha.test")
		require.Equal(t, http.StatusOK, status, body)
		assert.Equal(t, "user_created", decode(t, body)["mode"])
	})

	t.Run("their own profile", func(t *testing.T) {
		status, body := sessionJSON(t, f.AdminA, http.MethodPatch, f.URL+"/api/auth/profile", map[string]any{"email": "admin@elsewhere.test", "current_password": "TenantAdmin!1"})
		refused(t, "the administrator's own profile", status, body)
		// Everybody of the tenant, or an administrator would make an account
		// with an accepted address and have it changed to another.
		status, body = sessionJSON(t, f.A, http.MethodPatch, f.URL+"/api/auth/profile", map[string]any{"email": "member@elsewhere.test", "current_password": mtUserPass})
		refused(t, "a member's own profile", status, body)
		status, body = sessionJSON(t, f.A, http.MethodPatch, f.URL+"/api/auth/profile", map[string]any{"email": "member@alpha.co.uk", "current_password": mtUserPass})
		require.Equal(t, http.StatusOK, status, body)
		waiting, gerr := f.Store.GetEmailChange(ctx, f.UserA)
		require.NoError(t, gerr)
		require.NotNil(t, waiting)
		assert.Equal(t, "member@alpha.co.uk", waiting.Email, "asked for; it is written once it is confirmed")
	})

	t.Run("moving an account between tenants", func(t *testing.T) {
		// Never a tenant administrator's, with or without a list.
		status, body := sessionJSON(t, f.AdminA, http.MethodPatch, f.URL+"/api/admin/users/"+idStr(f.UserB), map[string]any{"provider_id": f.ProvA})
		assert.Contains(t, []int{http.StatusForbidden, http.StatusNotFound}, status, body)
		assert.Equal(t, f.ProvB, providerOf(t, f.Store, f.UserB), "bravo's account stayed in bravo")
	})

	t.Run("the sentence in Turkish", func(t *testing.T) {
		require.NoError(t, f.Store.UpdateUserLocale(ctx, adminA.ID, "tr", "UTC"))
		status, body := sessionJSON(t, f.AdminA, http.MethodPost, f.URL+"/api/admin/users", create(map[string]any{"email": "bob@elsewhere.test"}))
		refused(t, "Turkish", status, body)
		assert.Contains(t, decode(t, body)["message"], "e-posta alan adları")
		require.NoError(t, f.Store.UpdateUserLocale(ctx, adminA.ID, "en", "UTC"))
	})
}

// An internationalised domain matches in either spelling, on either side.
func TestTenantEmailDomains_AnInternationalisedDomainIsOneDomain(t *testing.T) {
	f := newMTFix(t, true)
	t.Cleanup(perm.Invalidate)
	for i, set := range []string{"bücher.example", "xn--bcher-kva.example"} {
		allowDomains(t, f, f.ProvA, set)
		for j, at := range []string{"bücher.example", "BÜCHER.example", "xn--bcher-kva.example"} {
			email := "p" + idStr(int64(i)) + idStr(int64(j)) + "@" + at
			status, body := sessionJSON(t, f.AdminA, http.MethodPost, f.URL+"/api/admin/users", map[string]any{"email": email, "role": "viewer"})
			assert.Equal(t, http.StatusOK, status, "%s against %s: %s", email, set, body)
		}
		status, body := sessionJSON(t, f.AdminA, http.MethodPost, f.URL+"/api/admin/users", map[string]any{"email": "q" + idStr(int64(i)) + "@bucher.example", "role": "viewer"})
		assert.Equal(t, http.StatusBadRequest, status, body)
		assert.Contains(t, body, "bücher.example", "said the way it is read")
	}
}

// Who the list does not bind.
func TestTenantEmailDomains_NobodyElseIsBound(t *testing.T) {
	f := newMTFix(t, true)
	t.Cleanup(perm.Invalidate)
	allowDomains(t, f, f.ProvA, "only.test")

	// The platform operator, into that tenant, by creating and by moving.
	status, body := sessionJSON(t, f.Super, http.MethodPost, f.URL+"/api/admin/users", map[string]any{"email": "consultant@elsewhere.test", "role": "user", "provider_id": f.ProvA})
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, f.ProvA, providerOf(t, f.Store, int64(decode(t, body)["id"].(float64))))
	status, body = sessionJSON(t, f.Super, http.MethodPatch, f.URL+"/api/admin/users/"+idStr(f.UserB), map[string]any{"provider_id": f.ProvA})
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, f.ProvA, providerOf(t, f.Store, f.UserB))

	// An account already there with an address outside it: still signs in (a
	// new sign-in, not the session it had), and saves the rest of its profile
	// with the address it holds sent back, as the form does.
	again := mtLogin(t, f.Srv, "alpha", "member@alpha.test", mtUserPass)
	status, body = sessionJSON(t, again, http.MethodPatch, f.URL+"/api/auth/profile", map[string]any{"email": "member@alpha.test", "display_name": "Alice"})
	require.Equal(t, http.StatusOK, status, body)
	status, body = sessionJSON(t, f.AdminA, http.MethodPatch, f.URL+"/api/admin/users/"+idStr(f.UserA), map[string]any{"display_name": "Alice A."})
	require.Equal(t, http.StatusOK, status, body)

	// Another tenant, with no list of its own: every address.
	bravoAdmin := mtLogin(t, f.Srv, "bravo", "admin@bravo.test", "TenantAdmin!1")
	status, body = sessionJSON(t, bravoAdmin, http.MethodPost, f.URL+"/api/admin/users", map[string]any{"email": "any@where.test", "role": "user"})
	require.Equal(t, http.StatusOK, status, body)

	// A public link sent to an outside address makes no account.
	f.seedFile(t, f.StA, f.RootA, "brief.txt", "x")
	status, body = sessionJSON(t, f.AdminA, http.MethodPost, f.URL+"/api/files/permissions/invite", map[string]any{
		"path": "alpha://brief.txt", "email": "customer@elsewhere.test", "level": model.GrantViewer})
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, "shared", decode(t, body)["mode"])

}

// An SSO sign-in opens its account whatever the list says: there the identity
// provider decides (its own rules are on the sign-in method).
func TestTenantEmailDomains_AnSSOSignInIsNotBound(t *testing.T) {
	base, client, store, _, beta := ssoTenantSetup(t, nil)
	status, raw := doReq(t, client, http.MethodPatch, base+"/api/admin/providers/"+itoa(beta.ID), map[string]any{"allowed_email_domains": []string{"beta.test"}})
	require.Equal(t, http.StatusOK, status, string(raw))
	require.Contains(t, string(raw), `"allowed_email_domains":["beta.test"]`)

	c := person()
	got := ssoRun(t, c, base, betaStart, false)
	require.Equal(t, http.StatusOK, got.status, got.location)
	assert.Equal(t, "ada@idp.example", signedInAs(t, c, base))
	u, err := store.GetUserByEmail(context.Background(), "ada@idp.example")
	require.NoError(t, err)
	assert.Equal(t, beta.ID, providerOf(t, store, u.ID))
}

// POST /api/auth/account/check, asked while the address is typed: the tenant's
// administrator is told the refusal the save would give, the platform operator
// a warning about the tenant they picked, and neither learns another tenant's
// list.
func TestTenantEmailDomains_TheFormIsToldWhileTyping(t *testing.T) {
	f := newMTFix(t, true)
	t.Cleanup(perm.Invalidate)
	allowDomains(t, f, f.ProvA, "alpha.test")
	allowDomains(t, f, f.ProvB, "bravo-only.test")
	check := func(c *http.Client, body map[string]any) map[string]any {
		t.Helper()
		status, raw := sessionJSON(t, c, http.MethodPost, f.URL+"/api/auth/account/check", body)
		require.Equal(t, http.StatusOK, status, raw)
		return decode(t, raw)
	}
	code := func(v any) any {
		if m, ok := v.(map[string]any); ok {
			return m["error"]
		}
		return nil
	}
	said := func(v any) any {
		if m, ok := v.(map[string]any); ok {
			return m["message"]
		}
		return ""
	}

	out := check(f.AdminA, map[string]any{"email": "bob@elsewhere.test", "for": "new"})
	assert.Equal(t, "email_domain_not_allowed", code(out["email"]))
	assert.Contains(t, said(out["email"]), "alpha.test")
	assert.Nil(t, out["warnings"], "refused, not warned")
	assert.Empty(t, check(f.AdminA, map[string]any{"email": "bob@alpha.test", "for": "new"}))
	// A tenant named by someone who may not choose one changes nothing.
	out = check(f.AdminA, map[string]any{"email": "bob@alpha.test", "for": "new", "tenant": f.ProvB})
	assert.Empty(t, out, "bravo's list is not told to alpha's administrator")
	// Their own address: what it is now is no change, another is refused.
	assert.Empty(t, check(f.A, map[string]any{"email": "member@alpha.test"}))
	assert.Equal(t, "email_domain_not_allowed", code(check(f.A, map[string]any{"email": "member@elsewhere.test"})["email"]))

	// The operator: a warning about the tenant picked, nothing refused.
	out = check(f.Super, map[string]any{"email": "bob@elsewhere.test", "for": "new", "tenant": f.ProvA})
	assert.Nil(t, out["email"])
	warnings, _ := out["warnings"].(map[string]any)
	assert.Equal(t, "email_domain_outside", code(warnings["email"]))
	assert.Contains(t, said(warnings["email"]), "alpha.test")
	assert.NotContains(t, said(warnings["email"]), "bravo-only.test")
	assert.Empty(t, check(f.Super, map[string]any{"email": "bob@alpha.test", "for": "new", "tenant": f.ProvA}))
	assert.Empty(t, check(f.Super, map[string]any{"email": "bob@elsewhere.test", "for": "new"}), "no tenant picked")
	// Not an address yet: the refusal alone.
	out = check(f.Super, map[string]any{"email": "bob@", "for": "new", "tenant": f.ProvA})
	assert.Equal(t, "email_invalid", code(out["email"]))
	assert.Nil(t, out["warnings"])
}

// Multi-tenant mode off: a list saved while it was on binds nobody.
func TestTenantEmailDomains_ASingleTenantInstallIsUntouched(t *testing.T) {
	f := newMTFix(t, false)
	t.Cleanup(perm.Invalidate)
	require.NoError(t, f.Store.SetProviderAllowedEmailDomains(context.Background(), f.ProvA, []string{"only.test"}))
	status, body := sessionJSON(t, f.AdminA, http.MethodPost, f.URL+"/api/admin/users", map[string]any{"email": "any@where.test", "role": "user"})
	require.Equal(t, http.StatusOK, status, body)
	status, body = sessionJSON(t, f.A, http.MethodPatch, f.URL+"/api/auth/profile", map[string]any{"email": "member@where.test", "current_password": mtUserPass})
	require.Equal(t, http.StatusOK, status, body)
}

// The tools of the tenant lifecycle carry the list too.
func TestTenantEmailDomains_TheMCPTenantTools(t *testing.T) {
	f := newMTFix(t, true)
	t.Cleanup(perm.Invalidate)
	super, err := f.Store.GetUserByEmail(context.Background(), "super@platform.test")
	require.NoError(t, err)
	key := issueToken(t, f.Store, super.ID, "mcp,admin", nil)

	isErr, sc, text := mcpToolCall(t, f.URL, key, "admin_tenants_update", map[string]any{"id": f.ProvA, "allowed_email_domains": []string{"@Alpha.test"}})
	require.False(t, isErr, text)
	assert.Equal(t, []string{"alpha.test"}, stringList(t, toolResult(t, sc)["allowed_email_domains"]))
	// Another field alone leaves it; an empty list clears it.
	isErr, sc, text = mcpToolCall(t, f.URL, key, "admin_tenants_update", map[string]any{"id": f.ProvA, "name": "Alpha"})
	require.False(t, isErr, text)
	assert.Len(t, stringList(t, toolResult(t, sc)["allowed_email_domains"]), 1)
	isErr, sc, text = mcpToolCall(t, f.URL, key, "admin_tenants_update", map[string]any{"id": f.ProvA, "allowed_email_domains": []string{}})
	require.False(t, isErr, text)
	assert.Empty(t, stringList(t, toolResult(t, sc)["allowed_email_domains"]))
	isErr, _, text = mcpToolCall(t, f.URL, key, "admin_tenants_update", map[string]any{"id": f.ProvA, "allowed_email_domains": []string{"nope"}})
	assert.True(t, isErr, text)
	assert.Contains(t, text, "email_domain_invalid")
}

// The Groups page's Tenant column (GitHub #193) reads provider_id from the
// list: the operator's says whose each group is and leaves an install-wide one
// without a tenant; a tenant's administrator is sent their own tenant's only.
func TestGroupsList_SaysWhoseEachGroupIs(t *testing.T) {
	f := newMTFix(t, true)
	t.Cleanup(perm.Invalidate)
	for name, tenant := range map[string]any{"Alpha team": f.ProvA, "Bravo team": f.ProvB, "Everyone": nil} {
		b := map[string]any{"name": name}
		if tenant != nil {
			b["provider_id"] = tenant
		}
		status, body := sessionJSON(t, f.Super, http.MethodPost, f.URL+"/api/admin/groups", b)
		require.Equal(t, http.StatusCreated, status, body)
	}
	owners := func(c *http.Client) map[string]any {
		status, body := sessionJSON(t, c, http.MethodGet, f.URL+"/api/admin/groups", nil)
		require.Equal(t, http.StatusOK, status, body)
		out := map[string]any{}
		for _, g := range decode(t, body)["groups"].([]any) {
			m := g.(map[string]any)
			out[m["name"].(string)] = m["provider_id"]
		}
		return out
	}
	assert.Equal(t, map[string]any{"Alpha team": float64(f.ProvA), "Bravo team": float64(f.ProvB), "Everyone": nil}, owners(f.Super))
	assert.Equal(t, map[string]any{"Alpha team": float64(f.ProvA)}, owners(f.AdminA))
}
