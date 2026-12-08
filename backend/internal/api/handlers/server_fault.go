package handlers

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
)

// A failure of the server's own - a storage driver that broke off, the
// staging area, a version snapshot, the database under a file operation - is
// answered without its text. The text used to go out word for word
// (`{"error": "rename: " + err.Error()}`), and a driver's error names the
// storage's place on the server's disk (`open /srv/<storage root>/…`) and,
// for an account confined to a folder, the folders above its root (task
// #425). The person is told what happened in their language and given a
// request id; the error goes to the log under the same id, so the id they
// report finds the line.

// serverFaultID is the id a failure is answered and logged with: the
// X-Request-Id a proxy or the client sent, so their logs and filex's meet,
// or a fresh one.
func serverFaultID(r *http.Request) string {
	if r != nil {
		if id := strings.TrimSpace(r.Header.Get("X-Request-Id")); id != "" && len(id) <= 128 {
			return id
		}
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// writeServerFault answers a failure of the server's own: status, the
// catalogue's sentence for code (internal_error for most), the upper-case
// wire code when the surface has one (SNAPSHOT_FAILED), and `request_id`.
// op names the step that failed in the log line, beside err and attrs.
// ⚠ Never err's text in the answer.
func writeServerFault(w http.ResponseWriter, r *http.Request, status int, code, upper, op string, err error, attrs ...slog.Attr) {
	id := serverFaultID(r)
	args := []any{slog.String("request_id", id), slog.String("op", op)}
	if r != nil {
		// The route's pattern, not its path: a share's or a ticket's path
		// carries its token.
		args = append(args, slog.String("method", r.Method))
		if rc := chi.RouteContext(r.Context()); rc != nil && rc.RoutePattern() != "" {
			args = append(args, slog.String("route", rc.RoutePattern()))
		}
	}
	for _, a := range attrs {
		args = append(args, a)
	}
	if err != nil {
		args = append(args, slog.String("err", err.Error()))
	}
	slog.Warn("request failed on the server", args...)
	extra := []any{"request_id", id}
	if upper != "" {
		extra = append(extra, "code", upper)
	}
	writeError(w, r, status, code, nil, extra...)
}

// writeInternal is writeServerFault's most common answer: 500
// internal_error.
func writeInternal(w http.ResponseWriter, r *http.Request, op string, err error, attrs ...slog.Attr) {
	writeServerFault(w, r, http.StatusInternalServerError, "internal_error", "", op, err, attrs...)
}

// writeSnapshotFailed refuses a write whose version snapshot of the bytes it
// would replace could not be taken (writehook.BeforeOverwrite,
// Versions.Snapshot): 503 snapshot_failed (code SNAPSHOT_FAILED), nothing
// written. The guard's words name the server's disk; they go to the log.
func writeSnapshotFailed(w http.ResponseWriter, r *http.Request, op string, err error, attrs ...slog.Attr) {
	writeServerFault(w, r, http.StatusServiceUnavailable, "snapshot_failed", "SNAPSHOT_FAILED", op, err, attrs...)
}
