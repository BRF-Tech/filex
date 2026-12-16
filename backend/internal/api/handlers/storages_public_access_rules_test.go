package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// Who may make a storage public (PR #185; the maintainer's decision of
// 2026-12-16, task #487): the top administrator of the files concerned and
// nobody else. storages_public_access.go holds the rule.

// patchStorage sends a partial storage save, the way the form's switch does.
func patchStorage(t *testing.T, client *http.Client, base string, id int64, body map[string]any) (int, map[string]any) {
	t.Helper()
	status, raw := doReq(t, client, http.MethodPatch, base+"/api/admin/storages/"+strconv.FormatInt(id, 10), body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return status, out
}

// storageRow is GET /api/admin/storages/{id} as the caller sees it.
func storageRow(t *testing.T, client *http.Client, base string, id int64) (int, map[string]any) {
	t.Helper()
	status, raw := doReq(t, client, http.MethodGet, base+"/api/admin/storages/"+strconv.FormatInt(id, 10), nil)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return status, out
}

// publicAccessAudit finds the audit row of storage id that records a change
// of public_access, waiting briefly for the middleware's write.
func publicAccessAudit(t *testing.T, store db.Store, id int64) *model.AuditEntry {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		rows, err := store.ListAuditRecent(context.Background(), 100)
		require.NoError(t, err)
		for _, row := range rows {
			if row.TargetID != strconv.FormatInt(id, 10) || row.Metadata == nil {
				continue
			}
			if _, ok := row.Metadata["public_access"]; ok {
				return row
			}
		}
		if time.Now().After(deadline) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func storageID(t *testing.T, out map[string]any) int64 {
	t.Helper()
	f, ok := out["id"].(float64)
	require.True(t, ok, "no id in %v", out)
	return int64(f)
}

// Single-tenant: the administrator turns a storage public and back, the
// Audit page records who, which storage and the value before and after; an
// ordinary account and an account with delegated admin permissions are
// refused and change nothing.
//
// Break: drop RequireAdmin from the storage routes, or skip
// refusePublicAccessChange - the delegated administrator's save answers 200.
// Break: drop auditPublicAccess from Update - no row carries public_access.
func TestStoragePublicAccess_SingleTenantTopAdminOnly(t *testing.T) {
	srv, client, store := testutil.NewTestServer(t)
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)
	ctx := context.Background()

	code, out := postStorage(t, client, srv.URL, map[string]any{
		"name": "ders", "driver": "local", "enabled": false,
		"config": map[string]any{"path": t.TempDir()},
	})
	require.Equal(t, http.StatusOK, code, out)
	id := storageID(t, out)
	assert.Empty(t, out["public_access"], "a storage is born private")

	status, row := storageRow(t, client, srv.URL, id)
	require.Equal(t, http.StatusOK, status, row)
	assert.Equal(t, true, row["can_set_public_access"], "the administrator may")

	status, out = patchStorage(t, client, srv.URL, id, map[string]any{"public_access": "read"})
	require.Equal(t, http.StatusOK, status, out)
	st, err := store.GetStorage(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, model.PublicAccessRead, st.PublicAccess)

	entry := publicAccessAudit(t, store, id)
	require.NotNil(t, entry, "turning a storage public is on the Audit page")
	assert.Contains(t, entry.Action, "storage.")
	require.NotNil(t, entry.UserID, "the row names who did it")
	admin, err := store.GetUserByEmail(ctx, email)
	require.NoError(t, err)
	assert.Equal(t, admin.ID, *entry.UserID)
	assert.Equal(t, "ders", entry.Metadata["target_name"])
	change, ok := entry.Metadata["public_access"].(map[string]any)
	require.True(t, ok, "public_access detail: %v", entry.Metadata)
	assert.Equal(t, "private", change["before"])
	assert.Equal(t, "public", change["after"])

	// Saving the rest of the form leaves it as it is.
	status, out = patchStorage(t, client, srv.URL, id, map[string]any{"name": "ders-2"})
	require.Equal(t, http.StatusOK, status, out)
	st, err = store.GetStorage(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, model.PublicAccessRead, st.PublicAccess, "a save that does not name it keeps it")

	// An ordinary account.
	testutil.SeedRegularUser(t, store, "user@example.com", "Str0ng!Pass-user")
	plain := freshClient(t)
	testutil.LoginAs(t, srv, plain, "user@example.com", "Str0ng!Pass-user")
	status, _ = patchStorage(t, plain, srv.URL, id, map[string]any{"public_access": ""})
	assert.Equal(t, http.StatusForbidden, status, "an ordinary account")

	// An account with delegated admin permissions (admin.users) is not the
	// top administrator.
	testutil.SeedRegularUser(t, store, "helper@example.com", "Str0ng!Pass-help")
	helper, err := store.GetUserByEmail(ctx, "helper@example.com")
	require.NoError(t, err)
	require.NoError(t, store.SetUserPermissionOverrides(ctx, helper.ID, map[string]string{
		string(perm.AdminUsers): model.PermAllow, string(perm.AdminGrants): model.PermAllow,
	}, nil))
	perm.Invalidate()
	t.Cleanup(perm.Invalidate)
	delegated := freshClient(t)
	testutil.LoginAs(t, srv, delegated, "helper@example.com", "Str0ng!Pass-help")
	status, _ = patchStorage(t, delegated, srv.URL, id, map[string]any{"public_access": ""})
	assert.Equal(t, http.StatusForbidden, status, "a delegated administrator")
	code, _ = postStorage(t, delegated, srv.URL, map[string]any{
		"name": "acik-yeni", "driver": "local", "public_access": "read",
		"config": map[string]any{"path": t.TempDir()},
	})
	assert.Equal(t, http.StatusForbidden, code, "a delegated administrator creating a public storage")

	st, err = store.GetStorage(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, model.PublicAccessRead, st.PublicAccess, "the refused saves changed nothing")

	// And back to private, by the administrator.
	status, out = patchStorage(t, client, srv.URL, id, map[string]any{"public_access": ""})
	require.Equal(t, http.StatusOK, status, out)
	st, err = store.GetStorage(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, model.PublicAccessPrivate, st.PublicAccess)
}

// Multi-tenant: a tenant's administrator may turn public only the tenant's
// own storage (linked to it and to no other tenant); another tenant's storage
// is not theirs to see (404), a storage shared with another tenant and a
// storage being created are refused (403) - and saving the rest of a shared
// storage is not. The platform's administrator may on every storage.
//
// Break: return "" from publicAccessRefusal for every scoped caller - beta's
// administrator publishes the storage gamma shares (200).
// Break: refuse every non-supertenant caller - beta's own storage answers 403.
func TestStoragePublicAccess_MultiTenantOwnStorageOnly(t *testing.T) {
	srv, client, store := testutil.NewTestServerCfg(t, func(c *config.Config) {
		c.MultiTenant = true
		c.SecretKey = liveTestKey
	})
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)
	ctx := context.Background()
	betaID, betaAdmin, betaPW := seedTenant(t, store, "beta", "admin@beta.test", false)
	gammaID, _, _ := seedTenant(t, store, "gamma", "admin@gamma.test", false)

	mk := func(name string, tenants ...int64) int64 {
		t.Helper()
		code, out := postStorage(t, client, srv.URL, map[string]any{
			"name": name, "driver": "local", "enabled": false,
			"config": map[string]any{"path": t.TempDir()},
		})
		require.Equal(t, http.StatusOK, code, "%s: %v", name, out)
		id := storageID(t, out)
		for _, tid := range tenants {
			st, raw := doReq(t, client, http.MethodPost,
				srv.URL+"/api/admin/providers/"+strconv.FormatInt(tid, 10)+"/storages", map[string]any{"storage_id": id})
			require.Less(t, st, 300, "link %s: %s", name, raw)
		}
		return id
	}
	betaOwn := mk("beta-own", betaID)
	gammaOwn := mk("gamma-own", gammaID)
	shared := mk("shared", betaID, gammaID)
	unlinked := mk("unlinked")

	tenantAdmin := freshClient(t)
	testutil.LoginAs(t, srv, tenantAdmin, betaAdmin, betaPW)

	status, row := storageRow(t, tenantAdmin, srv.URL, betaOwn)
	require.Equal(t, http.StatusOK, status, row)
	assert.Equal(t, true, row["can_set_public_access"], "beta's own storage")
	status, row = storageRow(t, tenantAdmin, srv.URL, shared)
	require.Equal(t, http.StatusOK, status, row)
	assert.Equal(t, false, row["can_set_public_access"], "a storage gamma shares")

	status, out := patchStorage(t, tenantAdmin, srv.URL, betaOwn, map[string]any{"public_access": "read"})
	require.Equal(t, http.StatusOK, status, "beta's administrator on beta's own storage: %v", out)

	status, out = patchStorage(t, tenantAdmin, srv.URL, gammaOwn, map[string]any{"public_access": "read"})
	assert.Equal(t, http.StatusNotFound, status, "another tenant's storage is not there for beta: %v", out)

	status, out = patchStorage(t, tenantAdmin, srv.URL, shared, map[string]any{"public_access": "read"})
	assert.Equal(t, http.StatusForbidden, status, "a storage gamma shares: %v", out)
	assert.Equal(t, "public_access_shared", out["error"], out)
	assert.NotEmpty(t, out["message"], "the refusal says why")

	status, out = patchStorage(t, tenantAdmin, srv.URL, shared, map[string]any{"public_access": ""})
	assert.Equal(t, http.StatusOK, status, "saving a shared storage without changing it is not refused: %v", out)

	code, out := postStorage(t, tenantAdmin, srv.URL, map[string]any{
		"name": "beta-new", "driver": "local", "public_access": "read",
		"config": map[string]any{"path": t.TempDir()},
	})
	assert.Equal(t, http.StatusForbidden, code, "a storage being made is linked to no tenant yet: %v", out)

	for _, id := range []int64{gammaOwn, shared, unlinked} {
		st, err := store.GetStorage(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, model.PublicAccessPrivate, st.PublicAccess, "%s stays private", st.Name)
	}
	st, err := store.GetStorage(ctx, betaOwn)
	require.NoError(t, err)
	assert.Equal(t, model.PublicAccessRead, st.PublicAccess)
	entry := publicAccessAudit(t, store, betaOwn)
	require.NotNil(t, entry, "the tenant administrator's change is on the Audit page")
	betaUser, err := store.GetUserByEmail(ctx, betaAdmin)
	require.NoError(t, err)
	require.NotNil(t, entry.UserID)
	assert.Equal(t, betaUser.ID, *entry.UserID)

	// The platform's administrator: every storage, a new one included.
	for _, id := range []int64{shared, unlinked, gammaOwn} {
		status, out = patchStorage(t, client, srv.URL, id, map[string]any{"public_access": "read"})
		assert.Equal(t, http.StatusOK, status, "the platform's administrator on %d: %v", id, out)
	}
	status, row = storageRow(t, client, srv.URL, shared)
	require.Equal(t, http.StatusOK, status, row)
	assert.Equal(t, true, row["can_set_public_access"])
	code, out = postStorage(t, client, srv.URL, map[string]any{
		"name": "platform-public", "driver": "local", "enabled": false, "public_access": "read",
		"config": map[string]any{"path": t.TempDir()},
	})
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, "read", out["public_access"])
}
