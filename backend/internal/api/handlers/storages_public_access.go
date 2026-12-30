package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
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
	switch ownsAlone(ctx, store, storageID) {
	case ownedAlone:
		return ""
	case ownedByNobodyHere:
		return "supertenant_only"
	case ownedElsewhere:
		return "public_access_unlinked"
	}
	return "public_access_shared"
}

// ownership is ownsAlone's answer.
type ownership int

const (
	// ownedAlone: the caller decides about the whole storage.
	ownedAlone ownership = iota
	// ownedByNobodyHere: the caller has no tenant that could own one.
	ownedByNobodyHere
	// ownedElsewhere: the storage is not the caller's tenant's.
	ownedElsewhere
	// ownedTogether: it is another tenant's too, or that could not be told.
	ownedTogether
)

// ownsAlone reports whether the storage belongs to the caller's tenant and to
// no other one: the install's operator (no scope, or the supertenant) owns
// every storage. Making one public asks it, and going back to an earlier
// moment (rewind.go): both are about every file in it, whoever put it there.
//
// ⚠ Fails closed: see publicAccessRefusal.
func ownsAlone(ctx context.Context, store db.Store, storageID int64) ownership {
	scope, scoped := tenant.FromContext(ctx)
	if !scoped || (scope != nil && scope.IsSupertenant) {
		// Single-tenant mode: the route has already required an administrator.
		return ownedAlone
	}
	if scope == nil || scope.ProviderID == 0 {
		return ownedByNobodyHere
	}
	if storageID == 0 || !scope.CanAccessStorage(storageID) {
		return ownedElsewhere
	}
	providers, err := store.ListProviders(ctx)
	if err != nil {
		return ownedTogether
	}
	for _, p := range providers {
		if p == nil || p.ID == scope.ProviderID {
			continue
		}
		ids, err := store.ListProviderStorageIDs(ctx, p.ID)
		if err != nil || slices.Contains(ids, storageID) {
			return ownedTogether
		}
	}
	return ownedAlone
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

// ── Pages and scripts on the S3 address (PR #187, task #506) ─────────────
//
// A public storage may let its pages run on the dedicated S3 host
// (storage.PublicActiveContentKey in its config; the maintainer's decision of
// 2026-12-17: one storage at a time, off by default, a warning under the
// switch). It takes away the inert policy every file filex serves carries,
// so it is decided like the storage's own public_access and one step higher:
//
//   - It means something only on a public storage. A storage that is not
//     public loses it on save, so making a storage public again starts inert
//     and the switch has to be turned on, and read, once more.
//   - Turning it ON is the install's operator's: an administrator of a
//     single-tenant install, or of the platform's own tenant. The S3 address
//     (FILEX_S3_DOMAIN) is the install's, shared by every tenant's public
//     storages, and on the same site as filex's address a page there reaches
//     filex's cookies and every tenant's sessions. A tenant's administrator
//     gets 403 supertenant_only.
//   - Turning it OFF is never refused: it only puts the protection back.

// publicActiveContentOn reports whether st's pages run on the S3 address.
func publicActiveContentOn(st *model.Storage) bool {
	return st.PublicAccess == model.PublicAccessRead && storage.PublicActiveContentIn(st.ConfigJSON)
}

// settlePublicActiveContent refuses a value of the switch that is not true or
// false, and drops the switch from a storage that is not public.
func settlePublicActiveContent(st *model.Storage) error {
	cfg := map[string]any{}
	if len(st.ConfigJSON) > 0 {
		if err := json.Unmarshal(st.ConfigJSON, &cfg); err != nil {
			return err
		}
	}
	if err := storage.ValidatePublicActiveContent(cfg); err != nil {
		return err
	}
	if st.PublicAccess != model.PublicAccessRead {
		st.ConfigJSON, _ = storage.WithoutPublicActiveContent(st.ConfigJSON)
	}
	return nil
}

// refusePublicActiveContent answers 403 when the save turns the switch on and
// the caller is not the install's operator, and reports whether it did.
func refusePublicActiveContent(w http.ResponseWriter, r *http.Request, before, after bool) bool {
	if !after || before {
		return false
	}
	return !requireSupertenant(w, r, "a public storage's pages run on the install's own S3 address")
}

// canSetPublicActiveContent is what the storage page is told: whether this
// caller may turn the switch on (the form shows it locked otherwise).
func canSetPublicActiveContent(r *http.Request, mayPublish bool) bool {
	return mayPublish && callerSeesInstance(r)
}

// auditPublicActiveContent records the switch before and after on the
// storage's own audit row, like auditPublicAccess.
func auditPublicActiveContent(ctx context.Context, st *model.Storage, before bool) {
	word := func(on bool) string {
		if on {
			return "on"
		}
		return "off"
	}
	auth.SetAuditTarget(ctx, strconv.FormatInt(st.ID, 10), st.Name)
	auth.AddAuditDetail(ctx, storage.PublicActiveContentKey, map[string]string{
		"before": word(before),
		"after":  word(publicActiveContentOn(st)),
	})
}
