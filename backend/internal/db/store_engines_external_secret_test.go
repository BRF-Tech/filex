package db_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/external"
)

// TestExternalSecretTidiedOnEveryEngine: no service secret stays in the
// clear in `external_services.secret_enc` that need not, on every engine.
// The column itself is read: a stored copy of the environment's secret
// (what releases before 0.68 wrote at their first start) is removed, with
// or without FILEX_SECRET_KEY, and the service keeps running with the
// environment's; a secret of the admin page's is sealed when the key is
// there; the next start changes nothing; the rest of the row is untouched.
func TestExternalSecretTidiedOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			column := func() string {
				t.Helper()
				var v string
				require.NoError(t, sqlDB.QueryRowContext(ctx,
					`SELECT COALESCE(secret_enc,'') FROM external_services WHERE name='onlyoffice'`).Scan(&v))
				return v
			}
			env := map[string]string{"onlyoffice": "env-s3cret"}
			keyed, err := external.NewSecrets("engine-test-key")
			require.NoError(t, err)
			keyless, err := external.NewSecrets("")
			require.NoError(t, err)

			// A copy of the environment's, no key: removed all the same.
			require.NoError(t, store.UpsertExternalService(ctx, "onlyoffice", true, "https://docs.example", "env-s3cret", `{"callback_url":"http://filex:8080"}`, time.Time{}, "ok"))
			require.NoError(t, store.UpsertExternalService(ctx, "drawio", true, "https://draw.example", "", "{}", time.Time{}, "ok"))
			require.Equal(t, "env-s3cret", column(), "what a release before 0.68 left")
			done, err := external.TidyStoredSecrets(ctx, store, keyless, env)
			require.NoError(t, err)
			require.Equal(t, []string{"onlyoffice"}, done.Cleared)
			require.Empty(t, column(), "%s: the copy is gone", e.name)
			live := external.New(store).UseSecrets(keyless).UseEnvSecrets(env)
			require.Equal(t, "env-s3cret", live.Get(ctx, external.OnlyOffice).Secret, "the service runs with the environment's")
			require.Equal(t, "http://filex:8080", live.Get(ctx, external.OnlyOffice).CallbackURL, "the rest of the row is kept")

			// A secret of the page's, with the key: sealed in place, once.
			require.NoError(t, store.UpsertExternalService(ctx, "onlyoffice", true, "https://docs.example", "panel-secret", "{}", time.Time{}, "ok"))
			done, err = external.TidyStoredSecrets(ctx, store, keyed, env)
			require.NoError(t, err)
			require.Equal(t, []string{"onlyoffice"}, done.Sealed)
			stored := column()
			require.True(t, strings.HasPrefix(stored, "enc:v1:"), "%s: %q", e.name, stored)
			require.NotContains(t, stored, "panel-secret")
			live = external.New(store).UseSecrets(keyed).UseEnvSecrets(env)
			require.Equal(t, "panel-secret", live.Get(ctx, external.OnlyOffice).Secret, "the page's stands over the environment's")
			done, err = external.TidyStoredSecrets(ctx, store, keyed, env)
			require.NoError(t, err)
			require.Empty(t, done.Sealed)
			require.Empty(t, done.Cleared)
			require.Equal(t, stored, column(), "a sealed row is not sealed again")

			row, err := store.GetExternalService(ctx, "drawio")
			require.NoError(t, err)
			require.Empty(t, row.SecretEnc)
		})
	}
}
