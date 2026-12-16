package handlers

import (
	"context"
	"net/http"
	"strconv"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/tenant"
)

// Who may make a storage public (PR #185, the maintainer's decision of
// 2026-12-16, task #487).
//
// A public storage (public_access = "read") lets anybody, signed in or not,
// read its objects over the S3 gateway: the per-item access rules (RBAC) no
// longer protect reading there. Turning that on or off is therefore the
// decision of the top administrator of the files concerned, and nobody else:
//
//   - The storage routes are administrator-only already (auth.RequireAdmin):
//     an account with delegated admin permissions (admin.users, admin.grants
//     ...) never reaches Create or Update.
//   - Single-tenant: that administrator is the top of the install. Allowed.
//   - Multi-tenant, an administrator of the platform's own tenant (the
//     supertenant): every storage. Allowed.
//   - Multi-tenant, a tenant's administrator: only a storage that is the
//     tenant's own - linked to this tenant and to no other one. Making a
//     storage shared with another tenant public would publish that tenant's
//     files, and a storage not linked yet is nobody's: both are the platform
//     operator's to decide.
//
// The server decides; the form only shows the answer (can_set_public_access).

// publicAccessRefusal names why the caller may not change whether the storage
// is public: "" when it may, otherwise the error code answered. storageID 0 is
// a storage being created.
//
// ⚠ Fails closed: a scope present but empty, or a link table that cannot be
// read, refuses.
func publicAccessRefusal(ctx context.Context, store db.Store, storageID int64) string {
	scope, scoped := tenant.FromContext(ctx)
	if !scoped {
		// Single-tenant mode: the route has already required an administrator.
		return ""
	}
	if scope != nil && scope.IsSupertenant {
		return ""
	}
	if scope == nil || scope.ProviderID == 0 {
		return "supertenant_only"
	}
	if storageID == 0 || !scope.CanAccessStorage(storageID) {
		return "public_access_unlinked"
	}
	providers, err := store.ListProviders(ctx)
	if err != nil {
		return "public_access_shared"
	}
	for _, p := range providers {
		if p == nil || p.ID == scope.ProviderID {
			continue
		}
		ids, err := store.ListProviderStorageIDs(ctx, p.ID)
		if err != nil {
			return "public_access_shared"
		}
		for _, id := range ids {
			if id == storageID {
				return "public_access_shared"
			}
		}
	}
	return ""
}

// refusePublicAccessChange answers 403 when the caller may not change whether
// storage storageID is public, and reports whether it did.
func refusePublicAccessChange(w http.ResponseWriter, r *http.Request, store db.Store, storageID int64) bool {
	code := publicAccessRefusal(r.Context(), store, storageID)
	if code == "" {
		return false
	}
	writeError(w, r, http.StatusForbidden, code, nil)
	return true
}

// publicAccessWord is how the audit row names a value: "public" or "private".
func publicAccessWord(v string) string {
	if v == model.PublicAccessRead {
		return "public"
	}
	return "private"
}

// auditPublicAccess records who changed which storage from what to what, on
// the storage's own audit row (storage.create / storage.update).
func auditPublicAccess(ctx context.Context, st *model.Storage, before string) {
	auth.SetAuditTarget(ctx, strconv.FormatInt(st.ID, 10), st.Name)
	auth.AddAuditDetail(ctx, "public_access", map[string]string{
		"before": publicAccessWord(before),
		"after":  publicAccessWord(st.PublicAccess),
	})
}
