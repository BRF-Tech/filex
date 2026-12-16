package handlers_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/tenant"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// tenantUsageStore counts TenantUsage calls and fails them on demand.
type tenantUsageStore struct {
	db.Store
	calls atomic.Int32
	fail  atomic.Bool
}

func (s *tenantUsageStore) TenantUsage(ctx context.Context, userID, storageID int64, includeUnlimited bool) (int64, int64, int64, error) {
	s.calls.Add(1)
	if s.fail.Load() {
		return 0, 0, 0, errors.New("pq: relation \"providers\" is locked (simulated)")
	}
	return s.Store.TenantUsage(ctx, userID, storageID, includeUnlimited)
}

func TestQuotaMe_TheTenantBlock(t *testing.T) {
	ctx := context.Background()
	_, raw := testutil.NewTestDB(t)
	store := &tenantUsageStore{Store: raw}
	u, err := raw.CreateUser(ctx, "member@example.test", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	p, err := raw.CreateProvider(ctx, &model.Provider{Slug: "acme", Name: "Acme", Enabled: true, QuotaBytes: 10000})
	require.NoError(t, err)
	require.NoError(t, raw.SetUserProvider(ctx, u.ID, p.ID, ""))
	u, err = raw.GetUser(ctx, u.ID)
	require.NoError(t, err)
	h := handlers.NewQuota(quota.New(store), store)

	me := func(multi bool) (int, map[string]any) {
		reqCtx := auth.WithUser(ctx, u)
		if multi {
			reqCtx = tenant.WithScope(reqCtx, &tenant.Scope{ProviderID: p.ID, Slug: p.Slug})
		}
		rec := httptest.NewRecorder()
		h.Me(rec, httptest.NewRequest(http.MethodGet, "/api/files/quota/me", nil).WithContext(reqCtx))
		out := map[string]any{}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return rec.Code, out
	}

	t.Run("multi-tenant mode off: no tenant anywhere", func(t *testing.T) {
		code, out := me(false)
		require.Equal(t, http.StatusOK, code)
		require.NotContains(t, out, "tenant")
		require.Zero(t, store.calls.Load(), "the tenant's total is not even read")
	})

	t.Run("on: the tenant's total, read once in 30 seconds", func(t *testing.T) {
		code, out := me(true)
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, map[string]any{"used_bytes": float64(0), "pending_bytes": float64(0), "quota_bytes": float64(10000)}, out["tenant"])
		_, out = me(true)
		require.Contains(t, out, "tenant")
		require.EqualValues(t, 1, store.calls.Load())
	})

	t.Run("a tenant total that fails leaves the person's own figure", func(t *testing.T) {
		store.fail.Store(true)
		fresh := handlers.NewQuota(quota.New(store), store)
		rec := httptest.NewRecorder()
		reqCtx := tenant.WithScope(auth.WithUser(ctx, u), &tenant.Scope{ProviderID: p.ID, Slug: p.Slug})
		fresh.Me(rec, httptest.NewRequest(http.MethodGet, "/api/files/quota/me", nil).WithContext(reqCtx))
		require.Equal(t, http.StatusOK, rec.Code)
		require.NotContains(t, rec.Body.String(), "simulated")
		out := map[string]any{}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		require.NotContains(t, out, "tenant")
		require.Contains(t, out, "used_bytes")
	})
}
