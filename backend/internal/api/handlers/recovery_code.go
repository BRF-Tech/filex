// Package handlers - recovery_code.go
//
// A two-factor recovery code in place of the authenticator's: each opens the
// account once (sign-in, and turning two-factor off).
package handlers

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/sealstore"
)

const (
	recoveryCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	recoveryCodeLen      = 10
	// auditRecoveryCodeUsed is the audit row of a sign-in with a recovery code.
	auditRecoveryCodeUsed = "auth.recovery_code_used"
)

// parseRecoveryCode is the code somebody typed as generateRecoveryCodes wrote
// it ("AAAAA-BBBBB"), whatever its case, spaces and dashes; false for anything
// that is not one.
//
// ⚠ Nothing else may reach sealstore.RecoveryCodeDigest: it hands a digest
// back as it is, so a digest read from the database would open the account.
func parseRecoveryCode(typed string) (string, bool) {
	if len(typed) > 64 {
		return "", false
	}
	s := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(typed)))
	if len(s) != recoveryCodeLen || strings.Trim(s, recoveryCodeAlphabet) != "" {
		return "", false
	}
	return s[:recoveryCodeLen/2] + "-" + s[recoveryCodeLen/2:], true
}

// spendRecoveryCode uses up the recovery code typed for account id; false when
// it is not one of the account's (or was used before).
func spendRecoveryCode(ctx context.Context, store db.Store, id int64, typed string) (bool, error) {
	code, ok := parseRecoveryCode(typed)
	if !ok {
		return false, nil
	}
	return store.UseTotpRecoveryCode(ctx, id, sealstore.RecoveryCodeDigest(code))
}

// auditRecoveryCode records that u signed in with a recovery code, never which.
func (h *Auth) auditRecoveryCode(r *http.Request, u *model.User) {
	uid := u.ID
	if err := h.Store.InsertAuditEntry(context.WithoutCancel(r.Context()), &model.AuditEntry{
		UserID: &uid, Action: auditRecoveryCodeUsed, TargetType: "login", IP: clientIP(r),
	}); err != nil {
		slog.Warn("login: could not write the audit row of a recovery code",
			slog.Int64("user_id", uid), slog.String("err", err.Error()))
	}
}
