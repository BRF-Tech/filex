package s3api

import (
	"net/http"
	"strings"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storageref"
	"github.com/brf-tech/filex/backend/internal/syspath"
)

// unsignedRequest reports whether the request carries no SigV4 material at
// all. A request with a malformed or failed signature is not anonymous and
// must never fall back to public access.
func unsignedRequest(r *http.Request) bool {
	if r.Header.Get("Authorization") != "" {
		return false
	}
	for k := range r.URL.Query() {
		if strings.HasPrefix(k, "X-Amz-") {
			return false
		}
	}
	return true
}

// servePublic answers an unsigned request. Only GET/HEAD of an object in a
// storage whose public_access is "read" is allowed: bucket listing, bucket
// operations, sub-resources, multipart and every write/delete answer
// AccessDenied.
//
// No access rule of the storage is asked: a public storage is readable by
// anybody, which is what its administrator confirmed when turning it public
// (handlers/storages_public_access.go decides who may). On a multi-tenant
// install the bucket is resolved the way a signed request resolves it, by
// the storage's name or uid - both unique across the install, so an unsigned
// request names exactly one storage without a tenant to resolve it in.
func (h *Handler) servePublic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "a public bucket is read-only")
		return
	}
	tgt, err := h.parseTarget(r)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "InvalidRequest", err.Error())
		return
	}
	if tgt.Bucket == "" || tgt.Key == "" {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "anonymous access is limited to objects in a public bucket")
		return
	}
	if sub := subresourceOf(r.URL.Query()); sub != "" {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "this operation is not available on a public bucket")
		return
	}
	st, err := storageref.Resolve(r.Context(), h.cfg.Store, tgt.Bucket)
	if err != nil || st == nil || !st.Enabled || st.PublicAccess != model.PublicAccessRead {
		// The same answer for an unknown, disabled and private bucket: an
		// anonymous caller does not get an existence oracle.
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "anonymous access to this bucket is not allowed")
		return
	}
	// A suspended tenant's storage goes dark with its people: they cannot
	// sign in, and nobody reads its public files either.
	if h.cfg.MultiTenant && h.tenantSuspended(r, st.ID) {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "anonymous access to this bucket is not allowed")
		return
	}
	if err := keyError(tgt.Key); err != nil {
		writeKeyError(w, r, err)
		return
	}
	if syspath.InDir(tgt.Key) {
		h.objectError(w, r, r.Method == http.MethodGet, http.StatusNotFound, "NoSuchKey", "the specified key does not exist")
		return
	}
	h.serveObject(w, r, st, tgt.Key, r.Method == http.MethodGet)
}

// tenantSuspended reports whether the tenant storage storageID is linked to
// is switched off (suspended). Two lookups, the link and the tenant, on every
// unsigned read of a multi-tenant install. A storage linked to no tenant is
// the platform's. The link asked is the first one (db.Store.
// GetProviderIDForStorage): a storage a tenant's administrator may publish is
// linked to that tenant alone (handlers/storages_public_access.go); one shared
// by several tenants is published by the platform's administrators, who
// suspend or unpublish it themselves. ⚠ Fails closed: a lookup that cannot
// answer refuses.
func (h *Handler) tenantSuspended(r *http.Request, storageID int64) bool {
	ctx := r.Context()
	pid, linked, err := h.cfg.Store.GetProviderIDForStorage(ctx, storageID)
	if err != nil {
		logInternal(r, "public bucket tenant", err)
		return true
	}
	if !linked {
		return false
	}
	p, err := h.cfg.Store.GetProvider(ctx, pid)
	if err != nil || p == nil {
		if err != nil {
			logInternal(r, "public bucket tenant", err)
		}
		return true
	}
	return !p.Enabled
}
