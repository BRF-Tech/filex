package db_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/sealstore"
	"github.com/brf-tech/filex/backend/internal/secretbox"
)

func enginePlaceholders(e engine) func(string) string {
	if e.driver == "postgres" {
		return db.DollarPlaceholders
	}
	return nil
}

// TestSessionTokensAreKeptAsDigestsOnEveryEngine: `sessions.token` holds
// the digest of a session's token, never the token, on every engine and with
// no key. A session stored before (the token itself) still signs in, is
// turned into its digest by the start's pass without signing anybody out, and
// the digest read out of the database opens nothing.
func TestSessionTokensAreKeptAsDigestsOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			ph := enginePlaceholders(e)
			column := func(id int64) string {
				t.Helper()
				var v string
				q := `SELECT token FROM sessions WHERE id=?`
				if ph != nil {
					q = ph(q)
				}
				require.NoError(t, sqlDB.QueryRowContext(ctx, q, id).Scan(&v))
				return strings.TrimRight(v, " ")
			}
			u, err := store.CreateUser(ctx, "s@example.com", "hash", "user", "en", "UTC")
			require.NoError(t, err)
			tok := strings.Repeat("ab", 32)
			other := strings.Repeat("cd", 32)

			s, err := store.CreateSession(ctx, u.ID, tok, time.Now().Add(time.Hour), "", "")
			require.NoError(t, err)
			require.Equal(t, db.SessionDigest(tok), column(s.ID), "%s: the digest, not the token", e.name)
			require.NotContains(t, column(s.ID), tok)
			got, err := store.GetSessionByToken(ctx, tok)
			require.NoError(t, err)
			require.Equal(t, u.ID, got.UserID)
			_, err = store.GetSessionByToken(ctx, column(s.ID))
			require.Error(t, err, "the digest read out of the database opens nothing")

			// A session stored before 0.68: the token itself.
			q := `INSERT INTO sessions (user_id, token, expires_at, ip, user_agent) VALUES (?,?,?,?,?)`
			if ph != nil {
				q = ph(q)
			}
			_, err = sqlDB.ExecContext(ctx, q, u.ID, other, time.Now().Add(time.Hour), "", "")
			require.NoError(t, err)
			legacy, err := store.GetSessionByToken(ctx, other)
			require.NoError(t, err, "a session stored before still signs in")
			require.Equal(t, other, column(legacy.ID))
			require.NoError(t, store.SetSessionIDToken(ctx, other, "id-token-1"))

			n, err := db.HashLegacySessionTokens(ctx, sqlDB, ph)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			require.Equal(t, db.SessionDigest(other), column(legacy.ID))
			still, err := store.GetSessionByToken(ctx, other)
			require.NoError(t, err, "and after the pass, nobody is signed out")
			require.Equal(t, legacy.ID, still.ID)
			idTok, err := store.GetSessionIDToken(ctx, other)
			require.NoError(t, err)
			require.Equal(t, "id-token-1", idTok)
			n, err = db.HashLegacySessionTokens(ctx, sqlDB, ph)
			require.NoError(t, err)
			require.Zero(t, n, "a digest is never digested again")

			// Signing the others out keeps the current one; signing out
			// removes it.
			require.NoError(t, store.DeleteSessionsForUser(ctx, u.ID, tok))
			_, err = store.GetSessionByToken(ctx, other)
			require.Error(t, err)
			_, err = store.GetSessionByToken(ctx, tok)
			require.NoError(t, err)
			require.NoError(t, store.DeleteSession(ctx, tok))
			_, err = store.GetSessionByToken(ctx, tok)
			require.Error(t, err)
		})
	}
}

// TestSecretsAtRestOnEveryEngine: the start's pass (sealstore.SealAtRest)
// and the wrapper (sealstore.Store) on every engine. Without FILEX_SECRET_KEY
// the secrets filex reads back stay as they are and keep working, and only
// the values that are compared - the recovery codes - become digests. With
// the key every one of them is sealed in place, reads back through the
// wrapper as before, and a second start changes nothing. The captcha's
// secret in the clear is left as it is (its page never used it).
func TestSecretsAtRestOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			raw := drv.NewStore(sqlDB)
			ctx := context.Background()
			ph := enginePlaceholders(e)
			col := func(q string, args ...any) string {
				t.Helper()
				if ph != nil {
					q = ph(q)
				}
				var v sql.NullString
				require.NoError(t, sqlDB.QueryRowContext(ctx, q, args...).Scan(&v))
				return v.String
			}

			u, err := raw.CreateUser(ctx, "t@example.com", "hash", "user", "en", "UTC")
			require.NoError(t, err)
			require.NoError(t, raw.SetTotpPendingSecret(ctx, u.ID, "JBSWY3DPEHPK3PXP", []string{"AAAAA-BBBBB"}))
			require.NoError(t, raw.ActivateTotp(ctx, u.ID))
			p, err := raw.CreateProvider(ctx, &model.Provider{Slug: "acme", Name: "Acme", Enabled: true, OIDCClientSecret: "oidc-cs"})
			require.NoError(t, err)
			hook, err := raw.CreateWebhookTarget(ctx, &model.WebhookTarget{Name: "h", URL: "https://hooks.example/x", Secret: "hook-secret", Enabled: true})
			require.NoError(t, err)
			require.NoError(t, raw.UpsertSetting(ctx, "smtp.password", "mail-pw"))
			require.NoError(t, raw.UpsertSetting(ctx, "auth.oidc.client_secret", "page-cs"))
			require.NoError(t, raw.UpsertSetting(ctx, "captcha.secret", "cap-plain"))

			keyless, err := secretbox.New("")
			require.NoError(t, err)
			done, err := sealstore.SealAtRest(ctx, sqlDB, drv.Dialect(), keyless)
			require.NoError(t, err)
			require.Equal(t, 1, done["users.totp_recovery_codes_json"])
			require.Contains(t, col(`SELECT totp_recovery_codes_json FROM users WHERE id=?`, u.ID), "sha256:")
			require.NotContains(t, col(`SELECT totp_recovery_codes_json FROM users WHERE id=?`, u.ID), "AAAAA-BBBBB")
			require.Equal(t, "JBSWY3DPEHPK3PXP", col(`SELECT totp_secret FROM users WHERE id=?`, u.ID), "no key: kept, working")
			require.Equal(t, "mail-pw", col(`SELECT value FROM settings WHERE setting_key=?`, "smtp.password"))

			box, err := secretbox.New("engine-test-key")
			require.NoError(t, err)
			done, err = sealstore.SealAtRest(ctx, sqlDB, drv.Dialect(), box)
			require.NoError(t, err)
			for _, what := range []string{"users.totp_secret", "providers.oidc_client_secret", "webhook_targets.secret", "settings.value"} {
				require.Positive(t, done[what], "%s: %s sealed", e.name, what)
			}
			for _, q := range []struct {
				sql string
				arg any
			}{
				{`SELECT totp_secret FROM users WHERE id=?`, u.ID},
				{`SELECT oidc_client_secret FROM providers WHERE id=?`, p.ID},
				{`SELECT secret FROM webhook_targets WHERE id=?`, hook.ID},
				{`SELECT value FROM settings WHERE setting_key=?`, "smtp.password"},
				{`SELECT value FROM settings WHERE setting_key=?`, "auth.oidc.client_secret"},
			} {
				require.True(t, strings.HasPrefix(col(q.sql, q.arg), "enc:v1:"), "%s: %s %v", e.name, q.sql, q.arg)
			}
			require.Equal(t, "cap-plain", col(`SELECT value FROM settings WHERE setting_key=?`, "captcha.secret"), "left: its page never used it")

			sealed := sealstore.New(raw, box)
			gp, err := sealed.GetProvider(ctx, p.ID)
			require.NoError(t, err)
			require.Equal(t, "oidc-cs", gp.OIDCClientSecret)
			gh, err := sealed.GetWebhookTarget(ctx, hook.ID)
			require.NoError(t, err)
			require.Equal(t, "hook-secret", gh.Secret)
			pw, err := sealed.GetSetting(ctx, "smtp.password")
			require.NoError(t, err)
			require.Equal(t, "mail-pw", pw)
			pageCS, err := sealed.GetSetting(ctx, "auth.oidc.client_secret")
			require.NoError(t, err)
			opened, err := box.Open(pageCS)
			require.NoError(t, err, "sealed the way its page seals it")
			require.Equal(t, "page-cs", opened)
			ru, err := raw.GetUser(ctx, u.ID)
			require.NoError(t, err)
			require.Equal(t, "JBSWY3DPEHPK3PXP", sealstore.OpenTOTP(sealed, ru.TOTPSecret))

			again, err := sealstore.SealAtRest(ctx, sqlDB, drv.Dialect(), box)
			require.NoError(t, err)
			require.Empty(t, again, "a second start changes nothing")
		})
	}
}
