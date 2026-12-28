// Package handlers — users_admin.go
//
// Admin-only extra actions on users.
//
//	POST /api/admin/users/{id}/reset-password
//	POST /api/admin/users/{id}/reset-2fa        (two_factor.go)
//	GET  /api/admin/users/{id}/standing-access
package handlers

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	authlocal "github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

// UsersAdmin holds admin-only user actions.
type UsersAdmin struct {
	Store db.Store
	// ACL resolves per-user permissions for the delegated administrator's
	// takeover line (refuseTakeover). Unset, a delegated administrator is
	// refused; a full administrator never needs it.
	ACL *acl.Resolver
	// Protocols is where an ended key's open SFTP/FTPS connections are cut;
	// nil without those listeners.
	Protocols *protocolauth.Resolver
	// EmailChanges asks the calling administrator for their own password.
	EmailChanges *EmailChanges
	// Notify and Origin tell a person that their two-step sign-in was reset;
	// nil tells nobody.
	Notify notify.Service
	Origin func(*http.Request) string
}

// NewUsersAdmin constructs the handler.
func NewUsersAdmin(store db.Store) *UsersAdmin {
	return &UsersAdmin{Store: store, EmailChanges: NewEmailChanges(store)}
}

// ResetPassword generates a fresh random password for the user, persists the
// hash, returns the cleartext password ONCE in the response (admin must save).
// The account is signed out everywhere: every browser, and every connected
// phone and computer. The keys the person made themselves keep working, and the
// answer says how many (`keys_left`, `ssh_keys_left`, `s3_keys_left`,
// `nfs_exports_left`), unless the body asks for `{"end_all_access": true}`,
// which ends those too. No body is the plain reset.
func (h *UsersAdmin) ResetPassword(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id"})
		return
	}
	// ⚠⚠ Tenancy first. Measured on the pre-fix build, this route answered
	// 200 to an admin of a DIFFERENT tenant and returned the victim's new
	// cleartext password in the body — one request, one other customer's
	// account, credential included. GET/PATCH/DELETE on /users/{id} were
	// gated (handlers/users.go); this sibling handler was missed because it
	// lives on UsersAdmin rather than Users.
	if !ownsUser(w, r, h.Store, id, "user") {
		return
	}
	// Existence check — without this the handler happily generates a
	// password + updates 0 rows + returns 200, leaking the cleartext
	// password into the caller's response for a user that does not
	// exist. (Found by Cypress 41-users-crud sweep, 2026-05-18.)
	target, gerr := h.Store.GetUser(r.Context(), id)
	if gerr != nil || target == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "user not found"})
		return
	}
	// The new password comes back in the answer, so resetting an
	// ADMINISTRATOR's is handing out an administrator's credential: a
	// session only (session_gate.go). An ordinary account's stays open to a key.
	if target.IsAdmin() && !adminCredentialBySession(w, r, "Resetting an administrator's password") {
		return
	}
	// ⚠⚠ The takeover this route would otherwise be: a delegated
	// administrator (admin.users) resetting an administrator's password is
	// handed that administrator's new password in the response.
	if refuseAdminTarget(w, r, target, "") {
		return
	}
	// …and the same takeover of any account that holds more than they do:
	// its new password is its permissions (refuseTakeover).
	if refuseTakeover(w, r, h.ACL, target) {
		return
	}
	var req struct {
		EndAllAccess bool `json:"end_all_access"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	pw, err := generateRandomPassword(16)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	hash, err := authlocal.HashPassword(pw)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	done, err := setPassword(r, h.Store, h.Protocols, id, hash, false, req.EndAllAccess)
	if err != nil {
		writeInternal(w, r, "ResetPassword", err)
		return
	}
	writeJSON(w, http.StatusOK, signOutAnswer(map[string]any{
		"ok":           true,
		"new_password": pw,
		"warning":      "this password is shown ONCE - copy it now",
	}, done, req.EndAllAccess))
}

// StandingAccess counts what a reset leaves open on the account unless it is
// asked to end it: {keys, ssh_keys, s3_keys, nfs_exports}. The reset dialogs
// show it before anything is done.
func (h *UsersAdmin) StandingAccess(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id"})
		return
	}
	if !ownsUser(w, r, h.Store, id, "user") {
		return
	}
	target, err := h.Store.GetUser(r.Context(), id)
	if err != nil || target == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "user not found"})
		return
	}
	if refuseAdminTarget(w, r, target, "") {
		return
	}
	n, err := auth.StandingAccess(r.Context(), h.Store, id)
	if err != nil {
		writeInternal(w, r, "StandingAccess", err)
		return
	}
	writeJSON(w, http.StatusOK, n)
}

func generateRandomPassword(n int) (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghjkmnpqrstuvwxyz23456789!@#$%&*"
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, n)
	for i := range out {
		out[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	return string(out), nil
}
