package handlers

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/recovery"
)

// The protection period at the places a person deletes something for good
// (internal/recovery): the entries of the trash, one by one or all of them,
// the files in it without an entry, and a version. Refused until the period
// is over - except for the platform's operator, signed in, who says why; the
// reason is on the request's audit row.

// overrideReasonMax bounds the reason, which the audit log keeps.
const overrideReasonMax = 500

// override reads the reason a request gives for deleting something the
// protection period still holds. over: it gives one, and the caller may.
// ok=false: it gives one and may not; the refusal is written.
//
// ⚠ An API key may not, whoever's it is: the period is there for the day a key
// or an account is misused, and a program would send the reason every time.
func override(w http.ResponseWriter, r *http.Request, reason string) (over, ok bool) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return false, true
	}
	const what = "deleting what the protection period still holds"
	if auth.TokenFrom(r.Context()) != nil {
		writeErrorSaid(w, r, http.StatusForbidden, "session_required", "admin_session_required", nil, "detail", what)
		return false, false
	}
	if !requireSupertenant(w, r, what) {
		return false, false
	}
	if cut := []rune(reason); len(cut) > overrideReasonMax {
		reason = string(cut[:overrideReasonMax])
	}
	auth.AddAuditDetail(r.Context(), "protection_override", reason)
	return true, true
}

// canOverride reports whether the caller may give a reason (override).
func canOverride(r *http.Request) bool {
	return auth.TokenFrom(r.Context()) == nil && callerSeesInstance(r)
}

// stillProtected writes the refusal of deleting something that was deleted or
// replaced at `at`, and reports whether it did.
func stillProtected(w http.ResponseWriter, r *http.Request, store db.Store, at time.Time) bool {
	until, ahead := protectedUntil(r.Context(), store, at)
	if !ahead {
		return false
	}
	writeError(w, r, http.StatusConflict, "protected", apierr.Params{"until": until.UTC().Format("2006-01-02")},
		"code", "PROTECTED", "until", until.UTC().Format(time.RFC3339), "can_override", canOverride(r))
	return true
}

func protectedUntil(ctx context.Context, store db.Store, at time.Time) (time.Time, bool) {
	if store == nil {
		return time.Time{}, false
	}
	return recovery.Until(ctx, store, at)
}
