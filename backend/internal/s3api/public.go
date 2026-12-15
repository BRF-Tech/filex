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
// AccessDenied. The public policy is available on single-tenant installs:
// without a credential there is no tenant to resolve a bucket in.
func (h *Handler) servePublic(w http.ResponseWriter, r *http.Request) {
	if h.cfg.MultiTenant {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "public buckets are not available on a multi-tenant install")
		return
	}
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
