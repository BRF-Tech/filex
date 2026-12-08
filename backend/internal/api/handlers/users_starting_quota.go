package handlers

import (
	"net/http"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
)

// StartingQuota answers the storage quota the Add user form fills in for the
// role picked (GitHub #152): the value Admin → Settings → New accounts gives
// that role, else the one it gives every new account.
//
//	GET /api/admin/users/starting-quota?role=<admin|user|viewer|custom:<id>>
//	→ {"role": "viewer", "quota_bytes": 5000000000}   (0: unlimited)
//
// ⚠ Here and not in the browser: the rule is auth.StartingAccess.QuotaFor,
// the one StartNewAccount gives an account a provider opens. The form asks
// for every role it is switched to, so a custom role - which the form gives
// after the account is made, as a Viewer first - gets its own value, not the
// Viewer's. It reads the setting and nothing of any account; the New accounts
// setting itself stays the platform administrators' (new_accounts.go).
func (h *Users) StartingQuota(w http.ResponseWriter, r *http.Request) {
	role := auth.QuotaRole(r.URL.Query().Get("role"))
	if !model.ValidRole(role) {
		if id, ok := auth.CustomRoleID(role); !ok || id <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "role must be admin, user, viewer or custom:<role id>"})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"role":        role,
		"quota_bytes": auth.StartingQuota(r.Context(), h.Store, role),
	})
}
