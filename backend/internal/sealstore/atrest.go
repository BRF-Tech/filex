package sealstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/secretbox"
)

// Done is what SealAtRest changed, by what it changed, in rows.
type Done map[string]int

// SealAtRest makes the database hold, once per start, what this package and
// the drivers keep from now on, for the rows written before 0.68 (or while
// there was no key):
//
//   - whatever the key: a session that still holds its token holds its
//     digest (db.HashLegacySessionTokens), and every two-factor recovery code
//     its digest - nobody is signed out, nothing that worked stops working;
//   - with the key: a two-factor secret, a tenant's OIDC client secret, a
//     webhook's secret, an owned setting and a page-sealed setting still in
//     the clear are sealed, each the way this package seals it on its way in.
//
// Without the key the secrets that must be read back stay as they are and
// keep working (an install without FILEX_SECRET_KEY loses nothing), and the
// log names how many wait for one. ⚠ The captcha's and the assistant's
// secrets are left as they are in the clear: their pages never use a value
// in the clear (it was written past them, through the general settings API),
// and sealing one would switch it on; saving it again on its page seals it.
//
// Each row is rewritten only while it still holds what was read (db
// RewriteColumn), so a pass beside a running process loses no write.
func SealAtRest(ctx context.Context, pool *sql.DB, dialect string, box *secretbox.Box) (Done, error) {
	var ph func(string) string
	if dialect == "postgres" {
		ph = db.DollarPlaceholders
	}
	done := Done{}
	var errs []error
	add := func(what string, n int, err error) {
		if err != nil {
			errs = append(errs, err)
		}
		if n > 0 {
			done[what] += n
		}
	}

	n, err := db.HashLegacySessionTokens(ctx, pool, ph)
	add("sessions.token", n, err)
	n, err = db.RewriteColumn(ctx, pool, ph, db.JSONColumn(dialect, "users", "id", "totp_recovery_codes_json"), func(_ any, v string) (string, bool, error) {
		next, changed := recoveryJSON(v)
		return next, changed, nil
	})
	add("users.totp_recovery_codes_json", n, err)

	waiting := 0
	sealCol := func(table, keyCol, col, aad string, plainSeal bool, only func(key any) bool) {
		n, err := db.RewriteColumn(ctx, pool, ph, db.Column{Table: table, Key: keyCol, Name: col}, func(key any, v string) (string, bool, error) {
			if v == "" || secretbox.IsSealed(v) || (only != nil && !only(key)) {
				return v, false, nil
			}
			if !box.Enabled() {
				waiting++
				return v, false, nil
			}
			var sealed string
			var err error
			if plainSeal {
				sealed, err = box.Seal(v)
			} else {
				sealed, err = box.SealFor(v, aad)
			}
			if err != nil {
				return v, false, fmt.Errorf("%s.%s: seal: %w", table, col, err)
			}
			return sealed, true, nil
		})
		add(table+"."+col, n, err)
	}
	sealCol("users", "id", "totp_secret", aadTOTP, false, nil)
	sealCol("users", "id", "totp_pending_secret", aadTOTP, false, nil)
	sealCol("providers", "id", "oidc_client_secret", aadProvider, false, nil)
	sealCol("webhook_targets", "id", "secret", aadWebhook, false, nil)
	for key := range OwnedSettings {
		k := key
		sealCol("settings", "setting_key", "value", settingAAD(k), false, func(key any) bool { return key == k })
	}
	sealCol("settings", "setting_key", "value", "", true, func(key any) bool {
		s, _ := key.(string)
		_, plainSeal, ok := pageSealed(s)
		return ok && plainSeal
	})
	if waiting > 0 {
		slog.Warn("secrets in the database are kept in the clear because FILEX_SECRET_KEY is not set; they keep working, and the first start with the key seals them - docs/CONFIGURATION.md#the-secret-key",
			slog.Int("count", waiting))
	}
	return done, errors.Join(errs...)
}
