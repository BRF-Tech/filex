// Package handlers — quota.go
//
// Endpoints:
//
//	GET   /api/files/quota/me                            (auth)
//	GET   /api/files/quota/storages                      (auth, quota_storages.go)
//	GET   /api/admin/quota/breakdown, …/quota/uploads    (admin, quota_breakdown.go)
//	GET   /api/admin/users/{id}/quota                    (admin)
//	POST  /api/admin/users/{id}/quota                    (admin)
//	PATCH /api/admin/users/{id}/quota                    (admin)
//	POST  /api/admin/users/{id}/quota/recompute          (admin)
//
// The flat forms — /api/admin/quota/{user_id} and
// /api/admin/quota/{user_id}/recompute — are the original spelling and are
// still served. Both take a USER id; provider ceilings are set via Providers.
package handlers

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/memcache"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/tenant"
)

// Quota wires quota HTTP routes.
type Quota struct {
	Service *quota.Service
	// Store answers the tenancy question the quota service cannot: the
	// admin routes take a raw user id, and in multi-tenant mode a tenant
	// admin must not read or clamp another tenant's user. quota.Service
	// knows about bytes, not about who owns the account.
	Store db.Store
	// ACL answers the other tenancy question, the per-user one: which
	// storages this caller may see at all. Wired by AttachACL (quota_storages.go);
	// nil means no RBAC enforcement, as everywhere else.
	ACL *acl.Resolver

	// usage memoises a drive's total (files, bytes) for storageUsageTTL, per
	// storage. The part of a drive a person can open is cached by the ACL
	// resolver (acl.Resolver.OpenableUnder), which the explorer asks too.
	usage *memcache.Cache[int64, storageUsage]
	// tenants memoises a tenant's total for Me (tenantUsageTTL).
	tenants *memcache.Cache[tenantUsageKey, quota.TenantSnapshot]
	// Lazy says when a storage's catalogue — and so its usage figure — covers
	// only part of it (docs/LAZY-CATALOGUE.md). nil: a figure is a figure.
	Lazy LazyCatalogue

	// breakdown memoises what fills a quota, per tenant (0: the whole server).
	breakdown breakdownCaches
	// Uploads are the staged uploads the open-uploads list is about, and
	// SweepEvery how often an idle one is looked for (AttachUploads). nil:
	// this server has none.
	Uploads    *StagedUpload
	SweepEvery time.Duration
}

// AttachLazy wires the catalogue-coverage source.
func (h *Quota) AttachLazy(l LazyCatalogue) { h.Lazy = l }

// NewQuota constructs the handler.
func NewQuota(svc *quota.Service, store db.Store) *Quota {
	return &Quota{
		Service: svc, Store: store,
		usage:     newStorageUsageCache(storageUsageTTL),
		breakdown: newBreakdownCaches(),
		tenants:   memcache.New[tenantUsageKey, quota.TenantSnapshot](memcache.Options{TTL: tenantUsageTTL}),
	}
}

// tenantUsageTTL is how long Me reuses a tenant's total. Summing every
// account of a tenant is the expensive part of the answer, the quota bar
// asks on every page, and it does not need the figure to the second. Writes
// are held to the live figure (quota.Service), never to this one.
const tenantUsageTTL = 30 * time.Second

// tenantUsageKey is a tenant's total as one kind of caller reads it: an
// administrator also sees a tenant without a ceiling.
type tenantUsageKey struct {
	provider int64
	admin    bool
}

// quotaUserID reads the target user id from whichever route mounted the
// handler: /api/admin/quota/{user_id} or the nested, more discoverable
// /api/admin/users/{id}/quota.
func quotaUserID(r *http.Request) (int64, bool) {
	raw := chi.URLParam(r, "user_id")
	if raw == "" {
		raw = chi.URLParam(r, "id")
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// quotaErrStatus keeps "no such user" out of the 500 bucket. Reading a quota
// for an id that isn't a user is a client mistake, not a server fault, and
// answering 500 `sql: no rows in result set` told a multi-tenant deployment nothing about the
// real problem — they were passing provider ids to a user endpoint (H5).
func quotaErrStatus(err error) int {
	if errors.Is(err, quota.ErrUserNotFound) {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

// Me returns the caller's quota snapshot.
func (h *Quota) Me(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	snap, err := h.Service.Get(r.Context(), u.ID)
	if err != nil {
		if errors.Is(err, quota.ErrUserNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "user not found"})
			return
		}
		writeInternal(w, r, "quota me", err)
		return
	}
	// The tenant's total only in multi-tenant mode (the tenant scope is on
	// the request then): switched off, no screen shows a tenant.
	if _, multi := tenant.FromContext(r.Context()); multi && u.ProviderID != nil {
		if t, ok := h.tenantUsage(r, u); ok && (t.QuotaBytes > 0 || u.IsAdmin()) {
			snap.Tenant = &t
		}
	}
	writeJSON(w, http.StatusOK, snap)
}

// tenantUsage is the caller's tenant's total, from the cache when it is
// fresh. A total that cannot be read is logged and left out: the caller's own
// figure is still the answer.
func (h *Quota) tenantUsage(r *http.Request, u *model.User) (quota.TenantSnapshot, bool) {
	key := tenantUsageKey{provider: *u.ProviderID, admin: u.IsAdmin()}
	if h.tenants != nil {
		if t, ok := h.tenants.Get(key); ok {
			return t, true
		}
	}
	var t quota.TenantSnapshot
	var err error
	t.UsedBytes, t.PendingBytes, t.QuotaBytes, err = h.Service.Store.TenantUsage(r.Context(), u.ID, 0, u.IsAdmin())
	if err != nil {
		slog.Warn("quota me: tenant usage left out",
			slog.Int64("user", u.ID), slog.Int64("tenant", key.provider), slog.String("err", err.Error()))
		return t, false
	}
	if h.tenants != nil {
		h.tenants.Put(key, t)
	}
	return t, true
}

type setQuotaReq struct {
	QuotaBytes int64 `json:"quota_bytes"`
}

// AdminGet returns the target user's current quota + usage snapshot.
// (The admin routes bind {user_id}; reading "id" here was a long-standing
// mismatch that made these endpoints always 400 — fixed alongside.)
func (h *Quota) AdminGet(w http.ResponseWriter, r *http.Request) {
	id, ok := quotaUserID(r)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id"})
		return
	}
	if !ownsUser(w, r, h.Store, id, "user") {
		return
	}
	snap, err := h.Service.Get(r.Context(), id)
	if err != nil {
		writeJSON(w, quotaErrStatus(err), map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

// AdminSet writes a new quota_bytes for the target user.
func (h *Quota) AdminSet(w http.ResponseWriter, r *http.Request) {
	id, ok := quotaUserID(r)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id"})
		return
	}
	if !ownsUser(w, r, h.Store, id, "user") {
		return
	}
	// A delegated administrator does not set an administrator's quota.
	if !callerIsFullAdmin(r.Context()) {
		target, err := h.Store.GetUser(r.Context(), id)
		if err != nil || target == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "user not found"})
			return
		}
		if refuseAdminTarget(w, r, target, "") {
			return
		}
	}
	var req setQuotaReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	if req.QuotaBytes < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "quota_bytes must be >= 0"})
		return
	}
	if err := h.Service.SetQuota(r.Context(), id, req.QuotaBytes); err != nil {
		writeJSON(w, quotaErrStatus(err), map[string]string{"error": err.Error()})
		return
	}
	snap, _ := h.Service.Get(r.Context(), id)
	writeJSON(w, http.StatusOK, snap)
}

// AdminRecompute rescans nodes owned by id and rewrites usage_bytes.
func (h *Quota) AdminRecompute(w http.ResponseWriter, r *http.Request) {
	id, ok := quotaUserID(r)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id"})
		return
	}
	if !ownsUser(w, r, h.Store, id, "user") {
		return
	}
	used, err := h.Service.Recompute(r.Context(), id)
	if err != nil {
		writeJSON(w, quotaErrStatus(err), map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"used_bytes": used,
	})
}
