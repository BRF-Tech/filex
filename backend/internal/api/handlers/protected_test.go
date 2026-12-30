package handlers_test

// The protection period over HTTP (GitHub #213): what a person or a program
// asks to delete for good is refused until the period is over, and only the
// platform's operator, signed in and with a reason, goes past it.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

type heldRig struct {
	srv    *httptest.Server
	client *http.Client
	store  db.Store
	f      *ownedFixture
}

func newHeldRig(t *testing.T, multiTenant bool) *heldRig {
	t.Helper()
	r := &heldRig{}
	r.srv, r.client, r.store = ownershipServer(t, multiTenant)
	r.f = seedFullTenant(t, r.store, "acme")
	return r
}

func (r *heldRig) operator(t *testing.T) {
	t.Helper()
	email, password := testutil.SeedAdmin(t, r.store)
	testutil.LoginAs(t, r.srv, r.client, email, password)
}

func (r *heldRig) ask(t *testing.T, method, path string, body any) (int, map[string]any) {
	t.Helper()
	return doJSON(t, r.client, method, r.srv.URL+path, body)
}

func (r *heldRig) stays(t *testing.T) {
	t.Helper()
	_, err := r.store.GetNode(context.Background(), r.f.trashed)
	require.NoError(t, err, "the trash entry was deleted")
	_, err = r.store.GetNodeVersion(context.Background(), r.f.version)
	require.NoError(t, err, "the version was deleted")
}

// overrides are the reasons the audit log has.
func (r *heldRig) overrides(t *testing.T) (out []string) {
	t.Helper()
	rows, err := r.store.ListAuditRecent(context.Background(), 100)
	require.NoError(t, err)
	for _, e := range rows {
		if s, ok := e.Metadata["protection_override"].(string); ok {
			out = append(out, e.Action+": "+s)
		}
	}
	return out
}

func TestProtected_ADeleteForGoodIsRefusedAndTheOperatorGoesPastItWithAReason(t *testing.T) {
	r := newHeldRig(t, false)
	r.operator(t)
	for _, path := range []string{
		fmt.Sprintf("/api/admin/trash/%d", r.f.trashed),
		fmt.Sprintf("/api/admin/trash/%d?queued=1", r.f.trashed),
		fmt.Sprintf("/api/admin/versions/%d", r.f.version),
		fmt.Sprintf("/api/admin/versions/%d?override_reason=%s", r.f.version, url.QueryEscape("  ")),
	} {
		code, body := r.ask(t, http.MethodDelete, path, nil)
		require.Equal(t, http.StatusConflict, code, "%s: %v", path, body)
		assert.Equal(t, "protected", body["error"])
		assert.Equal(t, "PROTECTED", body["code"])
		assert.Equal(t, true, body["can_override"])
		assert.NotEmpty(t, body["until"])
		assert.NotEmpty(t, body["message"])
	}
	r.stays(t)
	assert.Empty(t, r.overrides(t))

	why := url.QueryEscape("Yer açmak için")
	code, body := r.ask(t, http.MethodDelete, fmt.Sprintf("/api/admin/trash/%d?override_reason=%s", r.f.trashed, why), nil)
	require.Less(t, code, 300, "%v", body)
	code, body = r.ask(t, http.MethodDelete, fmt.Sprintf("/api/admin/versions/%d?override_reason=%s", r.f.version, why), nil)
	require.Less(t, code, 300, "%v", body)
	_, err := r.store.GetNode(context.Background(), r.f.trashed)
	assert.Error(t, err)
	_, err = r.store.GetNodeVersion(context.Background(), r.f.version)
	assert.Error(t, err)
	got := r.overrides(t)
	require.Len(t, got, 2, "the reason is not in the audit log")
	for _, s := range got {
		assert.Contains(t, s, "Yer açmak için")
	}
}

func TestProtected_ABatchAndTheWholeTrash(t *testing.T) {
	r := newHeldRig(t, false)
	r.operator(t)

	code, body := r.ask(t, http.MethodPost, "/api/admin/trash/purge", map[string]any{"node_ids": []int64{r.f.trashed}})
	require.Less(t, code, 500, "%v", body)
	assert.EqualValues(t, 0, body["done"], "%v", body)
	assert.EqualValues(t, 1, body["protected"], "%v", body)
	assert.Equal(t, "protected", body["reason_code"])
	assert.Equal(t, true, body["can_override"])

	code, body = r.ask(t, http.MethodGet, "/api/admin/trash/empty/preview", nil)
	require.Equal(t, http.StatusOK, code, "%v", body)
	assert.EqualValues(t, 0, body["count"])
	assert.EqualValues(t, 1, body["protected"])
	code, body = r.ask(t, http.MethodGet, "/api/admin/trash/empty/preview?include_protected=1", nil)
	require.Equal(t, http.StatusOK, code, "%v", body)
	assert.EqualValues(t, 1, body["count"])

	code, body = r.ask(t, http.MethodPost, "/api/admin/trash/empty", map[string]any{})
	require.Less(t, code, 300, "%v", body)
	assert.EqualValues(t, 0, body["purged"], "%v", body)
	r.stays(t)

	code, body = r.ask(t, http.MethodPost, "/api/admin/trash/empty", map[string]any{"override_reason": "disk full"})
	require.Less(t, code, 300, "%v", body)
	assert.EqualValues(t, 1, body["purged"], "%v", body)
	assert.Len(t, r.overrides(t), 1)
}

// A tenant's administrator and an API key may not, whatever they send.
func TestProtected_NobodyElseGoesPastIt(t *testing.T) {
	paths := func(f *ownedFixture) []struct {
		method, path string
		body         any
	} {
		return []struct {
			method, path string
			body         any
		}{
			{http.MethodDelete, fmt.Sprintf("/api/admin/trash/%d?override_reason=x", f.trashed), nil},
			{http.MethodDelete, fmt.Sprintf("/api/admin/versions/%d?override_reason=x", f.version), nil},
			{http.MethodPost, "/api/admin/trash/purge", map[string]any{"node_ids": []int64{f.trashed}, "override_reason": "x"}},
			{http.MethodPost, "/api/admin/trash/empty", map[string]any{"override_reason": "x"}},
			{http.MethodPost, "/api/admin/trash/strays/delete", map[string]any{"storage_id": f.storage.ID, "keys": []string{".filex-trash/1-a__x"}, "override_reason": "x"}},
		}
	}
	t.Run("a tenant's administrator", func(t *testing.T) {
		r := newHeldRig(t, true)
		testutil.LoginAs(t, r.srv, r.client, r.f.adminEmail, r.f.adminPass)
		for _, c := range paths(r.f) {
			code, body := r.ask(t, c.method, c.path, c.body)
			assert.Equal(t, http.StatusForbidden, code, "%s %s: %v", c.method, c.path, body)
		}
		code, body := r.ask(t, http.MethodDelete, fmt.Sprintf("/api/admin/trash/%d", r.f.trashed), nil)
		assert.Equal(t, http.StatusConflict, code)
		assert.Equal(t, false, body["can_override"])
		r.stays(t)
	})
	t.Run("an API key of the operator", func(t *testing.T) {
		r := newHeldRig(t, false)
		id, _ := testutil.SeedAdminUser(t, r.store)
		key := testutil.NewAPIToken(t, r.store, id, "read,write,delete,admin")
		ask := func(method, path string, body any) (int, map[string]any) {
			c := &http.Client{Transport: apiKeyDoor(key)}
			return doJSON(t, c, method, r.srv.URL+path, body)
		}
		for _, c := range paths(r.f) {
			code, body := ask(c.method, c.path, c.body)
			assert.Equal(t, http.StatusForbidden, code, "%s %s: %v", c.method, c.path, body)
			assert.Equal(t, "session_required", body["error"], "%s", c.path)
		}
		code, body := ask(http.MethodDelete, fmt.Sprintf("/api/admin/trash/%d", r.f.trashed), nil)
		assert.Equal(t, http.StatusConflict, code, "%v", body)
		assert.Equal(t, false, body["can_override"])
		r.stays(t)
	})
}

type apiKeyDoor string

func (b apiKeyDoor) RoundTrip(r *http.Request) (*http.Response, error) {
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func TestProtection_ThePeriodIsOneOfItsChoices(t *testing.T) {
	r := newHeldRig(t, false)
	r.operator(t)
	code, body := r.ask(t, http.MethodGet, "/api/admin/protection", nil)
	require.Equal(t, http.StatusOK, code)
	assert.EqualValues(t, 30, body["recovery_days"])
	assert.Equal(t, []any{30.0, 14.0, 0.0}, body["recovery_days_choices"])

	code, body = r.ask(t, http.MethodPatch, "/api/admin/protection", map[string]any{"recovery_days": 7})
	require.Equal(t, http.StatusBadRequest, code, "%v", body)
	assert.Equal(t, "recovery_days", body["field"])
	assert.NotEmpty(t, body["message"])

	code, body = r.ask(t, http.MethodPatch, "/api/admin/protection", map[string]any{"recovery_days": 0})
	require.Equal(t, http.StatusOK, code, "%v", body)
	assert.EqualValues(t, 0, body["recovery_days"])
	code, body = r.ask(t, http.MethodDelete, fmt.Sprintf("/api/admin/trash/%d", r.f.trashed), nil)
	assert.Less(t, code, 300, "off, a delete is a delete: %v", body)
}

// The switch of a storage: a value that is not true or false is refused, and
// turning it on or off is in the audit log.
func TestStorage_ProtocolVersionsIsAStorageSetting(t *testing.T) {
	r := newHeldRig(t, false)
	r.operator(t)
	at := fmt.Sprintf("/api/admin/storages/%d", r.f.storage.ID)
	with := func(v any) map[string]any {
		return map[string]any{"name": r.f.storage.Name, "driver": "local", "mount_path": r.f.storage.MountPath, "enabled": true,
			"config": map[string]any{"root": "/tmp/acme-store", "protocol_versions": v}}
	}
	code, body := r.ask(t, http.MethodPatch, at, with("yes"))
	require.Equal(t, http.StatusBadRequest, code, "%v", body)
	code, body = r.ask(t, http.MethodPatch, at, with(true))
	require.Equal(t, http.StatusOK, code, "%v", body)
	code, body = r.ask(t, http.MethodGet, at, nil)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, true, body["config"].(map[string]any)["protocol_versions"], "%v", body)

	rows, err := r.store.ListAuditRecent(context.Background(), 20)
	require.NoError(t, err)
	found := false
	for _, e := range rows {
		if e.Action == "storage.update" && fmt.Sprint(e.Metadata) != "" {
			found = found || containsKey(e.Metadata, "protocol_versions")
		}
	}
	assert.True(t, found, "the switch is not in the audit log")
}

func containsKey(m map[string]any, key string) bool {
	for k, v := range m {
		if k == key {
			return true
		}
		if sub, ok := v.(map[string]any); ok && containsKey(sub, key) {
			return true
		}
	}
	return false
}
