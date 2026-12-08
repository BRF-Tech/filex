package s3api

// HeldUploadClaims counts the multipart completions and aborts whose claim
// is held now (uploadRegistry.claimCompletion, claimAbort). A claim still
// held after its request has been answered is a leak: that upload could
// never be completed or aborted again.
func (h *Handler) HeldUploadClaims() int {
	h.uploads.mu.Lock()
	defer h.uploads.mu.Unlock()
	return len(h.uploads.inCompl) + len(h.uploads.inAbort)
}
