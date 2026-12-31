// Package handlers - two_factor.go
//
// Two-step sign-in switched off: by its own person, and by an administrator
// for somebody who lost their authenticator and their recovery codes.
//
//	POST /api/auth/totp/disable             {password, code}
//	POST /api/admin/users/{id}/reset-2fa    {current_password}
package handlers

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

const (
	reasonCodeWrong  = "code_wrong"
	reasonNotOn      = "not_on"
	reasonAlreadyOn  = "already_on"
	reasonOwnAccount = "own_account"
	// reasonAdminTarget: a tenant's administrator and another administrator.
	reasonAdminTarget = "admin_target"
)

// refuseTwoFactor answers {error, reason, message, field?} in the reader's
// language. word is `error` where an older client knows another one.
func refuseTwoFactor(w http.ResponseWriter, r *http.Request, status int, reason, field, word string) {
	key := "server.two_factor." + reason
	switch reason {
	case reasonPasswordWrong, reasonRateLimited:
		key = "server.email_change." + reason
	}
	if reason == reasonRateLimited {
		w.Header().Set("Retry-After", strconv.Itoa(int(passwordTriesRefill.Seconds())))
	}
	if word == "" {
		word = reason
	}
	body := map[string]string{"error": word, "reason": reason, "message": srvtext.Text(langOf(r), key, nil)}
	if field != "" {
		body["field"] = field
	}
	writeJSON(w, status, body)
}

type totpDisableReq struct {
	Password string `json:"password"`
	Code     string `json:"code"`
}

// TotpDisable clears the user's TOTP secret if both password + code match; the
// code is the authenticator's or a recovery code. An
// account without a password here (SSO) gives the code alone, in a browser
// session (EmailChanges.unproven).
func (h *AuthSelf) TotpDisable(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	var req totpDisableReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	reason, err := h.EmailChanges.unproven(r, u, req.Password)
	if err != nil {
		writeInternal(w, r, "TotpDisable", err)
		return
	}
	switch reason {
	case "":
	case reasonPasswordRequired, reasonPasswordWrong:
		refuseTwoFactor(w, r, http.StatusUnauthorized, reason, "password", "password incorrect")
		return
	case reasonRateLimited:
		refuseTwoFactor(w, r, http.StatusTooManyRequests, reason, "", "")
		return
	default:
		refuseTwoFactor(w, r, http.StatusForbidden, reason, "", "")
		return
	}
	cur, err := h.Store.GetUser(r.Context(), u.ID)
	if err != nil {
		writeInternal(w, r, "TotpDisable", err)
		return
	}
	// With a password every try was counted above (unproven).
	if cur.PasswordHash == "" && !h.EmailChanges.tries.allowKey(strconv.FormatInt(u.ID, 10)) {
		refuseTwoFactor(w, r, http.StatusTooManyRequests, reasonRateLimited, "", "")
		return
	}
	proven := false
	if cur.TOTPEnabled {
		if proven, err = spendTOTP(r.Context(), h.Store, u.ID, cur.TOTPSecret, req.Code); err != nil {
			writeInternal(w, r, "TotpDisable", err)
			return
		}
	}
	if !proven {
		// Somebody who lost the authenticator has only these to turn it off
		// with, and to enrol a new one.
		if proven, err = spendRecoveryCode(r.Context(), h.Store, u.ID, req.Code); err != nil {
			writeInternal(w, r, "TotpDisable", err)
			return
		}
		if proven {
			auth.AddAuditDetail(r.Context(), "recovery_code", true)
		}
	}
	if !proven {
		refuseTwoFactor(w, r, http.StatusUnauthorized, reasonCodeWrong, "code", "invalid code")
		return
	}
	if err := h.Store.ClearTotp(r.Context(), u.ID); err != nil {
		writeInternal(w, r, "TotpDisable", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "totp_enabled": false})
}

// ResetTwoFactor switches somebody else's two-step sign-in off: the secret and
// the recovery codes are deleted (and never shown), the account is signed out
// everywhere as with a new password (`end_all_access` as there), and its person
// is told. They sign in with
// their password and enrol again; an account bound by "Require 2FA" must.
//
// Who may: whoever may give the account a new password (ResetPassword), except
// that a tenant's administrator does it for the ordinary accounts of their
// tenant only. Always a person in a session, with their own password.
func (h *UsersAdmin) ResetTwoFactor(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id"})
		return
	}
	// Tenancy first: another tenant's account answers as one that is not there.
	if !ownsUser(w, r, h.Store, id, "user") {
		return
	}
	target, err := h.Store.GetUser(r.Context(), id)
	if err != nil || target == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "user not found"})
		return
	}
	caller := auth.UserFrom(r.Context())
	if caller == nil || auth.TokenFrom(r.Context()) != nil {
		refuseTwoFactor(w, r, http.StatusForbidden, reasonSessionRequired, "", "")
		return
	}
	// Their own asks for the code as well (TotpDisable): a session left open
	// and a known password must not be enough.
	if target.ID == caller.ID {
		refuseTwoFactor(w, r, http.StatusConflict, reasonOwnAccount, "", "")
		return
	}
	if _, confined := confinedScope(r.Context()); confined && target.IsAdmin() {
		refuseTwoFactor(w, r, http.StatusForbidden, reasonAdminTarget, "", "")
		return
	}
	if refuseAdminTarget(w, r, target, "") || refuseTakeover(w, r, h.ACL, target) {
		return
	}
	var req struct {
		CurrentPassword string `json:"current_password"`
		EndAllAccess    bool   `json:"end_all_access"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	if !target.TOTPEnabled {
		refuseTwoFactor(w, r, http.StatusConflict, reasonNotOn, "", "")
		return
	}
	reason, err := h.EmailChanges.unproven(r, caller, req.CurrentPassword)
	if err != nil {
		writeInternal(w, r, "ResetTwoFactor", err)
		return
	}
	switch reason {
	case "":
	case reasonRateLimited:
		refuseTwoFactor(w, r, http.StatusTooManyRequests, reason, "", "")
		return
	default:
		refuseTwoFactor(w, r, http.StatusForbidden, reason, "current_password", "")
		return
	}
	done, err := changeAndSignOut(r, h.Store, h.Protocols, auth.SignInChange{
		UserID: id, EndAll: req.EndAllAccess,
		Write: func(ctx context.Context) error { return h.Store.ClearTotp(ctx, id) },
	})
	if err != nil {
		writeInternal(w, r, "ResetTwoFactor", err)
		return
	}
	h.tellTwoFactorReset(r, target)
	writeJSON(w, http.StatusOK, signOutAnswer(map[string]any{"ok": true, "totp_enabled": false}, done, req.EndAllAccess))
}

// tellTwoFactorReset tells the person, by email too: they may not have asked.
func (h *UsersAdmin) tellTwoFactorReset(r *http.Request, u *model.User) {
	if h.Notify == nil {
		return
	}
	at := time.Now()
	loc, err := time.LoadLocation(u.Timezone)
	if err != nil {
		loc = time.UTC
	}
	uid := u.ID
	ev := notify.Event{
		Event:    notify.EventTwoFactorReset,
		Severity: notify.SeverityWarning,
		Meta:     map[string]any{"when": at.In(loc).Format("2006-01-02 15:04 (UTC-07:00)")},
		TS:       at,
		UserID:   &uid,
		Target:   notify.SettingsTarget("security"),
		Mail:     &notify.Mail{},
	}
	if h.Origin != nil {
		if base := h.Origin(r); base != "" {
			ev.Mail.Link = base + "/drive/home?settings=security"
		}
	}
	if _, err := h.Notify.Send(context.WithoutCancel(r.Context()), ev); err != nil {
		slog.Warn("users: the notice of a two-factor reset was not written", slog.Int64("user_id", uid), slog.String("err", err.Error()))
	}
}
