package handlers_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// A public storage's pages on the S3 address (PR #187; the maintainer's
// decision of 2026-12-17, task #506): `public_active_content` in the storage's
// config, off by default, only on a public storage, turned on by the
// install's operator alone. storages_public_access.go holds the rule.

// auditWith finds the audit row of storage id whose details carry key,
// waiting briefly for the middleware's write.
func auditWith(t *testing.T, store db.Store, id int64, key string) *model.AuditEntry {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		rows, err := store.ListAuditRecent(context.Background(), 100)
		require.NoError(t, err)
		for _, row := range rows {
			if row.TargetID != strconv.FormatInt(id, 10) || row.Metadata == nil {
				continue
			}
			if _, ok := row.Metadata[key]; ok {
				return row
			}
		}
		if time.Now().After(deadline) {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// activeOn reads the switch as the S3 gateway reads it: from the stored row.
func activeOn(t *testing.T, store db.Store, id int64) bool {
	t.Helper()
	st, err := store.GetStorage(context.Background(), id)
	require.NoError(t, err)
	return storage.PublicActiveContentIn(st.ConfigJSON)
}

// Single-tenant: the administrator turns the switch on for a public storage,
// the Audit page records it, a value that is not true or false is refused, a
// private storage never keeps it, and making the storage private drops it, so
// making it public again starts inert.
//
// Break: drop settlePublicActiveContent from Update - the private storage
// keeps the switch, and "yes" is stored.
// Break: drop auditPublicActiveContent - no row carries public_active_content.
func TestStoragePublicActiveContent_SingleTenant(t *testing.T) {
	srv, client, store := testutil.NewTestServer(t)
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)
	dir := t.TempDir()

	code, out := postStorage(t, client, srv.URL, map[string]any{
		"name": "dersler", "driver": "local", "enabled": false,
		"config": map[string]any{"path": dir},
	})
	require.Equal(t, http.StatusOK, code, out)
	id := storageID(t, out)

	status, row := storageRow(t, client, srv.URL, id)
	require.Equal(t, http.StatusOK, status, row)
	assert.Equal(t, true, row["can_set_public_active_content"], "the administrator of a single-tenant install may")

	// On a private storage the switch is not kept: it would mean nothing,
	// and would come back unasked the day the storage turns public.
	status, out = patchStorage(t, client, srv.URL, id, map[string]any{
		"config": map[string]any{"path": dir, storage.PublicActiveContentKey: true},
	})
	require.Equal(t, http.StatusOK, status, out)
	assert.False(t, activeOn(t, store, id), "a private storage does not keep the switch")

	// A value that is not true or false is refused, not read as off.
	status, out = patchStorage(t, client, srv.URL, id, map[string]any{
		"public_access": "read",
		"config":        map[string]any{"path": dir, storage.PublicActiveContentKey: "yes"},
	})
	assert.Equal(t, http.StatusBadRequest, status, out)
	st, err := store.GetStorage(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, model.PublicAccessPrivate, st.PublicAccess, "the refused save changed nothing")

	// Public, with the switch on.
	status, out = patchStorage(t, client, srv.URL, id, map[string]any{
		"public_access": "read",
		"config":        map[string]any{"path": dir, storage.PublicActiveContentKey: true},
	})
	require.Equal(t, http.StatusOK, status, out)
	assert.True(t, activeOn(t, store, id))
	entry := auditWith(t, store, id, storage.PublicActiveContentKey)
	require.NotNil(t, entry, "turning it on is on the Audit page")
	change, ok := entry.Metadata[storage.PublicActiveContentKey].(map[string]any)
	require.True(t, ok, "detail: %v", entry.Metadata)
	assert.Equal(t, "off", change["before"])
	assert.Equal(t, "on", change["after"])

	// Saving the rest of the storage leaves it as it is.
	status, out = patchStorage(t, client, srv.URL, id, map[string]any{"name": "dersler-2"})
	require.Equal(t, http.StatusOK, status, out)
	assert.True(t, activeOn(t, store, id), "a save that does not touch it keeps it")

	// Private again: the switch goes with it.
	status, out = patchStorage(t, client, srv.URL, id, map[string]any{"public_access": ""})
	require.Equal(t, http.StatusOK, status, out)
	assert.False(t, activeOn(t, store, id), "a storage that stops being public loses the switch")

	// Public again: inert until somebody turns it on once more.
	status, out = patchStorage(t, client, srv.URL, id, map[string]any{"public_access": "read"})
	require.Equal(t, http.StatusOK, status, out)
	assert.False(t, activeOn(t, store, id), "a storage made public again starts inert")

	// Born public with the switch on, by the administrator.
	code, out = postStorage(t, client, srv.URL, map[string]any{
		"name": "dersler-yeni", "driver": "local", "enabled": false, "public_access": "read",
		"config": map[string]any{"path": t.TempDir(), storage.PublicActiveContentKey: true},
	})
	require.Equal(t, http.StatusOK, code, out)
	assert.True(t, activeOn(t, store, storageID(t, out)))
}

// Multi-tenant: a tenant's administrator may make the tenant's own storage
// public but may not let its pages run on the S3 address - that address is
// the install's, shared by every tenant - and may still turn the switch off
// and make the storage private. The platform's administrator may turn it on.
//
// Break: make refusePublicActiveContent answer false for every caller - beta's
// administrator turns the switch on (200).
// Break: refuse turning it off too - beta's administrator cannot make its own
// storage private again (403).
func TestStoragePublicActiveContent_MultiTenantOperatorOnly(t *testing.T) {
	srv, client, store := testutil.NewTestServerCfg(t, func(c *config.Config) {
		c.MultiTenant = true
		c.SecretKey = liveTestKey
	})
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)
	betaID, betaAdmin, betaPW := seedTenant(t, store, "beta", "admin@beta.test", false)

	dir := t.TempDir()
	code, out := postStorage(t, client, srv.URL, map[string]any{
		"name": "beta-dersler", "driver": "local", "enabled": false,
		"config": map[string]any{"path": dir},
	})
	require.Equal(t, http.StatusOK, code, out)
	id := storageID(t, out)
	linkStatus, raw := doReq(t, client, http.MethodPost,
		srv.URL+"/api/admin/providers/"+strconv.FormatInt(betaID, 10)+"/storages", map[string]any{"storage_id": id})
	require.Less(t, linkStatus, 300, "link: %s", raw)

	tenantAdmin := freshClient(t)
	testutil.LoginAs(t, srv, tenantAdmin, betaAdmin, betaPW)

	status, row := storageRow(t, tenantAdmin, srv.URL, id)
	require.Equal(t, http.StatusOK, status, row)
	assert.Equal(t, true, row["can_set_public_access"], "beta's own storage")
	assert.Equal(t, false, row["can_set_public_active_content"], "the S3 address is the operator's")

	status, out = patchStorage(t, tenantAdmin, srv.URL, id, map[string]any{
		"public_access": "read",
		"config":        map[string]any{"path": dir, storage.PublicActiveContentKey: true},
	})
	assert.Equal(t, http.StatusForbidden, status, out)
	assert.Equal(t, "supertenant_only", out["error"], out)
	st, err := store.GetStorage(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, model.PublicAccessPrivate, st.PublicAccess, "the refused save changed nothing")

	// Public without the switch: beta's administrator may.
	status, out = patchStorage(t, tenantAdmin, srv.URL, id, map[string]any{"public_access": "read"})
	require.Equal(t, http.StatusOK, status, out)

	// The platform's administrator turns it on.
	status, row = storageRow(t, client, srv.URL, id)
	require.Equal(t, http.StatusOK, status, row)
	assert.Equal(t, true, row["can_set_public_active_content"])
	status, out = patchStorage(t, client, srv.URL, id, map[string]any{
		"config": map[string]any{"path": dir, storage.PublicActiveContentKey: true},
	})
	require.Equal(t, http.StatusOK, status, out)
	assert.True(t, activeOn(t, store, id))

	// Beta's administrator saves the storage as the form sends it back: no
	// change, no refusal.
	status, out = patchStorage(t, tenantAdmin, srv.URL, id, map[string]any{
		"name":   "beta-dersler",
		"config": map[string]any{"path": dir, storage.PublicActiveContentKey: true},
	})
	require.Equal(t, http.StatusOK, status, out)

	// Off is never refused: the switch, then the storage's public access.
	status, out = patchStorage(t, tenantAdmin, srv.URL, id, map[string]any{
		"config": map[string]any{"path": dir},
	})
	require.Equal(t, http.StatusOK, status, out)
	assert.False(t, activeOn(t, store, id))
	status, out = patchStorage(t, client, srv.URL, id, map[string]any{
		"config": map[string]any{"path": dir, storage.PublicActiveContentKey: true},
	})
	require.Equal(t, http.StatusOK, status, out)
	status, out = patchStorage(t, tenantAdmin, srv.URL, id, map[string]any{"public_access": ""})
	require.Equal(t, http.StatusOK, status, "making its own storage private takes the switch with it: %v", out)
	assert.False(t, activeOn(t, store, id))
}
