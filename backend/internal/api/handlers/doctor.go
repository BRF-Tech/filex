package handlers

import (
	"net/http"
	"sync/atomic"

	"github.com/brf-tech/filex/backend/internal/doctor"
)

// NewDoctor runs only on explicit request. Don't multiply paid object-store
// operations if two operators (or a retry) request a check at once.
func NewDoctor(runner doctor.Runner) http.Handler {
	var running atomic.Bool
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !requireSupertenant(w, r, "instance diagnostics are for the platform operator") {
			return
		}
		if !running.CompareAndSwap(false, true) {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		defer running.Store(false)
		writeJSON(w, http.StatusOK, runner.Run(r.Context(), readerLang(r), r.URL.Query().Get("offline") == "true"))
	})
}
