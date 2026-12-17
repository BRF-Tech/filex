package s3api

import (
	"net/http"
	"net/http/httptest"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// HeldUploadClaims counts the multipart completions and aborts whose claim
// is held now (uploadRegistry.claimCompletion, claimAbort). A claim still
// held after its request has been answered is a leak: that upload could
// never be completed or aborted again.
func (h *Handler) HeldUploadClaims() int {
	h.uploads.mu.Lock()
	defer h.uploads.mu.Unlock()
	return len(h.uploads.inCompl) + len(h.uploads.inAbort)
}

// ObjectHeaders is the header set GetObject and HeadObject answer an object
// recorded with the type mime under key with (setObjectHeaders).
func ObjectHeaders(mime, key string) http.Header {
	rec := httptest.NewRecorder()
	setObjectHeaders(rec, storage.Object{Mime: mime, Size: 1}, "", key, true)
	return rec.Header()
}
