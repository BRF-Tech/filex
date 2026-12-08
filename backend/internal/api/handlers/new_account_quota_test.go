package handlers_test

// The storage quota a new account starts with (GitHub #152, filex Roadmap
// #419), at the API: Admin → Settings → New accounts saves it (one value, and
// a value of its own for any role; 0 unlimited) and refuses what it cannot
// hold beside the field; the Add user form's default comes from
// GET /api/admin/users/starting-quota; an account an administrator makes -
// on the Users page, by the admin API, or by a folder invitation - starts
// with it unless the request names a quota of its own.
//
// RED PROOF (before #419): the PUT ignored quota_bytes and role_quotas, the
// GET had neither, /api/admin/users/starting-quota did not exist (404 from
// the router; the handler method did not compile), and every account
// POST /api/admin/users made was unlimited (quota_bytes 0) whatever the
// setting.

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

const (
	quota5GB = int64(5_000_000_000)
	quota1GB = int64(1_000_000_000)
)

type quotaAnswer struct {
	QuotaBytes int64                      `json:"quota_bytes"`
	RoleQuotas []auth.NewAccountRoleQuota `json:"role_quotas"`
	Summary    struct {
		Quota struct {
			Bytes int64 `json:"bytes"`
			Roles []struct {
				Role struct {
					Kind  string `json:"kind"`
					Value string `json:"value"`
					Name  string `json:"name"`
				} `json:"role"`
				Bytes int64 `json:"bytes"`
			} `json:"roles"`
		} `json:"quota"`
	} `json:"summary"`
}

type quotaRefusal struct {
	Field, Code, Message string
	Index                *int
}

func TestNewAccounts_SavesTheStartingQuota(t *testing.T) {
	_, store := testutil.NewTestDB(t)
	ctx := context.Background()
	h := handlers.NewNewAccounts(store, handlers.NewRegistration(store))
	auditors, err := store.CreatePermissionRule(ctx, &model.PermissionRule{Name: "Auditors", Enabled: true, Permissions: perm.ReadOnly.Strings()})
	require.NoError(t, err)

	var got quotaAnswer
	rec := callNewAccounts(t, h, http.MethodGet, "", ctx)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Zero(t, got.QuotaBytes, "unlimited until it is chosen")
	assert.NotNil(t, got.RoleQuotas, "an empty list, not null")
	assert.Empty(t, got.RoleQuotas)

	rec = callNewAccounts(t, h, http.MethodPut, `{"quota_bytes":5000000000,"role_quotas":[`+
		`{"role":"viewer","quota_bytes":1000000000},{"role":"custom:`+itoa64(auditors.ID)+`","quota_bytes":0},{"role":"admin","quota_bytes":0}]}`, ctx)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got = quotaAnswer{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, quota5GB, got.QuotaBytes)
	assert.Equal(t, []auth.NewAccountRoleQuota{
		{Role: "viewer", QuotaBytes: quota1GB}, {Role: "custom:" + itoa64(auditors.ID), QuotaBytes: 0}, {Role: "admin", QuotaBytes: 0},
	}, got.RoleQuotas)
	assert.Equal(t, quota5GB, got.Summary.Quota.Bytes)
	require.Len(t, got.Summary.Quota.Roles, 3)
	assert.Equal(t, "viewer", got.Summary.Quota.Roles[0].Role.Value)
	assert.Equal(t, quota1GB, got.Summary.Quota.Roles[0].Bytes)
	assert.Equal(t, "custom", got.Summary.Quota.Roles[1].Role.Kind)
	assert.Equal(t, "Auditors", got.Summary.Quota.Roles[1].Role.Name, "a custom role by its name")
	assert.Equal(t, "admin", got.Summary.Quota.Roles[2].Role.Value)
	assert.Equal(t, quota1GB, auth.StartingQuota(ctx, store, model.RoleViewer), "the setting the accounts are given")

	// A part left out of the body keeps what is stored.
	rec = callNewAccounts(t, h, http.MethodPut, `{"role":"viewer"}`, ctx)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got = quotaAnswer{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, quota5GB, got.QuotaBytes)
	assert.Len(t, got.RoleQuotas, 3)

	// Unlimited, chosen: 0. An empty list takes the roles' own values away.
	rec = callNewAccounts(t, h, http.MethodPut, `{"quota_bytes":0,"role_quotas":[]}`, ctx)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	got = quotaAnswer{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Zero(t, got.QuotaBytes)
	assert.Empty(t, got.RoleQuotas)
	assert.Zero(t, auth.StartingQuota(ctx, store, model.RoleViewer))
}

func TestNewAccounts_RefusesAQuotaItCannotHold(t *testing.T) {
	_, store := testutil.NewTestDB(t)
	ctx := context.Background()
	h := handlers.NewNewAccounts(store, handlers.NewRegistration(store))
	rec := callNewAccounts(t, h, http.MethodPut, `{"quota_bytes":5000000000}`, ctx)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	refused := func(body string) quotaRefusal {
		t.Helper()
		rec := callNewAccounts(t, h, http.MethodPut, body, ctx)
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		var r quotaRefusal
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &r))
		return r
	}

	r := refused(`{"quota_bytes":-1}`)
	assert.Equal(t, "quota", r.Field)
	assert.Equal(t, "bad_quota", r.Code)
	assert.Nil(t, r.Index, "the one field, no row")
	assert.Equal(t, "Kota 0 (sınırsız) ya da daha büyük bir boyut olmalı.", r.Message, "in the reader's language")

	r = refused(`{"role_quotas":[{"role":"viewer","quota_bytes":1},{"role":"boss","quota_bytes":1}]}`)
	assert.Equal(t, "role_quotas", r.Field)
	assert.Equal(t, "unknown_role", r.Code)
	require.NotNil(t, r.Index)
	assert.Equal(t, 1, *r.Index, "the row the page marks")
	assert.Equal(t, "Bu rol artık yok. Başka bir rol seçin.", r.Message)

	r = refused(`{"role_quotas":[{"role":"custom:99999","quota_bytes":1}]}`)
	assert.Equal(t, "unknown_role", r.Code)

	r = refused(`{"role_quotas":[{"role":"viewer","quota_bytes":1},{"role":"viewer","quota_bytes":2}]}`)
	assert.Equal(t, "duplicate_role", r.Code)
	require.NotNil(t, r.Index)
	assert.Equal(t, 1, *r.Index)

	r = refused(`{"role_quotas":[{"role":"admin","quota_bytes":-3}]}`)
	assert.Equal(t, "role_quotas", r.Field)
	assert.Equal(t, "bad_quota", r.Code)

	assert.Equal(t, quota5GB, auth.StartingQuota(ctx, store, model.RoleUser), "a refused save writes nothing")
}

func saveQuotaSetting(t *testing.T, store db.Store, general int64, roles ...auth.NewAccountRoleQuota) {
	t.Helper()
	ctx := context.Background()
	sa := auth.ReadStartingAccess(ctx, store)
	sa.Quota = general
	sa.RoleQuotas = roles
	clean, bad := auth.CleanStartingAccess(ctx, store, sa)
	require.Nil(t, bad)
	require.NoError(t, auth.WriteStartingAccess(ctx, store, clean))
}

func postNewUser(t *testing.T, h *handlers.Users, admin *model.User, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/users", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.Create(rec, req.WithContext(auth.WithUser(req.Context(), admin)))
	return rec
}

func storedQuota(t *testing.T, store db.Store, email string) int64 {
	t.Helper()
	u, err := store.GetUserByEmail(context.Background(), email)
	require.NoError(t, err)
	_, limit, err := store.GetUserUsage(context.Background(), u.ID)
	require.NoError(t, err)
	return limit
}

// An account made on the Users page (or by the admin API) starts with the
// setting's quota for its role when the request names none, and with the one
// it names when it does - unlimited (0) included.
func TestUsersCreate_StartsWithTheStartingQuota(t *testing.T) {
	t.Cleanup(perm.Invalidate)
	_, store := testutil.NewTestDB(t)
	ctx := context.Background()
	admin, err := store.CreateUser(ctx, "admin@example.test", "x", model.RoleAdmin, "en", "")
	require.NoError(t, err)
	saveQuotaSetting(t, store, quota5GB, auth.NewAccountRoleQuota{Role: model.RoleViewer, QuotaBytes: quota1GB})
	h := handlers.NewUsers(store)

	rec := postNewUser(t, h, admin, `{"email":"viewer@example.test","role":"viewer"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var made struct {
		QuotaBytes int64 `json:"quota_bytes"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &made))
	assert.Equal(t, quota1GB, made.QuotaBytes, "the answer says the quota it was given")
	assert.Equal(t, quota1GB, storedQuota(t, store, "viewer@example.test"), "the Viewer's own value")

	rec = postNewUser(t, h, admin, `{"email":"user@example.test"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, quota5GB, storedQuota(t, store, "user@example.test"), "no value of its own: the one for every new account")

	rec = postNewUser(t, h, admin, `{"email":"free@example.test","role":"viewer","quota_bytes":0}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Zero(t, storedQuota(t, store, "free@example.test"), "unlimited, chosen on the form")

	rec = postNewUser(t, h, admin, `{"email":"big@example.test","quota_bytes":7000000000}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, int64(7_000_000_000), storedQuota(t, store, "big@example.test"), "the administrator's own number")

	rec = postNewUser(t, h, admin, `{"email":"bad@example.test","quota_bytes":-1}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	_, err = store.GetUserByEmail(ctx, "bad@example.test")
	assert.Error(t, err, "refused before anything is made")
}

// What the Add user form fills in: the setting's value for the role picked.
func TestUsersStartingQuota_AnswersTheRolesValue(t *testing.T) {
	_, store := testutil.NewTestDB(t)
	ctx := context.Background()
	auditors, err := store.CreatePermissionRule(ctx, &model.PermissionRule{Name: "Auditors", Enabled: true, Permissions: perm.ReadOnly.Strings()})
	require.NoError(t, err)
	saveQuotaSetting(t, store, quota5GB,
		auth.NewAccountRoleQuota{Role: model.RoleViewer, QuotaBytes: quota1GB},
		auth.NewAccountRoleQuota{Role: "custom:" + itoa64(auditors.ID), QuotaBytes: 0},
	)
	h := handlers.NewUsers(store)
	ask := func(role string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodGet, "/api/admin/users/starting-quota?role="+role, nil)
		rec := httptest.NewRecorder()
		h.StartingQuota(rec, req)
		out := map[string]any{}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	code, out := ask("viewer")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "viewer", out["role"])
	assert.EqualValues(t, quota1GB, out["quota_bytes"])

	_, out = ask("custom:" + itoa64(auditors.ID))
	assert.EqualValues(t, 0, out["quota_bytes"], "the custom role's unlimited, not the Viewer's limit it is made as")

	_, out = ask("")
	assert.Equal(t, "user", out["role"], `"" is the Standard user`)
	assert.EqualValues(t, quota5GB, out["quota_bytes"])

	_, out = ask("admin")
	assert.EqualValues(t, quota5GB, out["quota_bytes"], "an administrator with no value of its own gets the general one")

	code, _ = ask("boss")
	assert.Equal(t, http.StatusBadRequest, code)
	code, _ = ask("custom:abc")
	assert.Equal(t, http.StatusBadRequest, code)
}

// A folder invitation that makes an account (create_user) starts it with the
// quota of the role it is made with.
func TestInvite_ANewAccountStartsWithTheStartingQuota(t *testing.T) {
	t.Cleanup(perm.Invalidate)
	f := newTenantFixture(t)
	saveQuotaSetting(t, f.store, quota5GB, auth.NewAccountRoleQuota{Role: model.RoleViewer, QuotaBytes: quota1GB})
	g := handlers.NewGrants(f.store, nil)
	g.AttachInvite(share.NewService(f.store), nil, tenantOperatorURL)
	g.AttachTenants(f.tenants(false))
	mkdirNode(t, f.store, f.storage, f.root, "docs")

	raw, _ := json.Marshal(map[string]any{
		"email": "guest@example.test", "level": model.GrantViewer, "create_user": true, "role": model.RoleViewer,
		"path": f.storage.Name + "://docs",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/files/permissions/invite", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	g.Invite(rec, f.asOwner(req))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, quota1GB, storedQuota(t, f.store, "guest@example.test"))
}
