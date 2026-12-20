package db_test

// A tenant's allowed email domains (migration 00152, GitHub #193) on every
// engine: an upgrade gives the tenants already there none - every address, as
// before -, the list comes back as it was saved, and saving the tenant's other
// fields never touches it.

import (
	"context"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// versionBeforeEmailDomains is the last migration before 00152.
const versionBeforeEmailDomains = 151

func TestAllowedEmailDomainsOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			admin := ""
			if e.dsnEnv != "" {
				admin = envOrSkip(t, e)
			}
			ctx := context.Background()
			drv, err := db.Get(e.driver)
			require.NoError(t, err)
			sqlDB, err := drv.Open(ctx, e.fresh(t, admin))
			require.NoError(t, err)
			t.Cleanup(func() { _ = sqlDB.Close() })

			// An install of the release before, with a tenant of its own.
			goose.SetBaseFS(drv.MigrationsFS())
			defer goose.SetBaseFS(nil)
			require.NoError(t, goose.SetDialect(drv.Dialect()))
			require.NoError(t, goose.UpToContext(ctx, sqlDB, ".", versionBeforeEmailDomains))
			_, err = sqlDB.ExecContext(ctx, `INSERT INTO providers (slug, realm, name, auth_type) VALUES ('acme', 'acme', 'Acme', 'local')`)
			require.NoError(t, err)
			require.NoError(t, db.Migrate(ctx, drv, sqlDB), "%s: the upgrade", e.name)

			store := drv.NewStore(sqlDB)
			all, err := store.ListProviders(ctx)
			require.NoError(t, err)
			require.Len(t, all, 2, "the platform's own and acme")
			for _, p := range all {
				require.Empty(t, p.AllowedEmailDomains, "%s: %s accepts every address, as before", e.name, p.Slug)
			}

			acme, err := store.GetProviderBySlug(ctx, "acme")
			require.NoError(t, err)
			want := []string{"acme.com", "acme.co.uk", "xn--bcher-kva.example"}
			require.NoError(t, store.SetProviderAllowedEmailDomains(ctx, acme.ID, want))
			got, err := store.GetProvider(ctx, acme.ID)
			require.NoError(t, err)
			require.Equal(t, want, got.AllowedEmailDomains)

			// UpdateProvider never writes the column.
			got.AllowedEmailDomains = nil
			got.Name = "Acme Inc"
			require.NoError(t, store.UpdateProvider(ctx, got))
			got, err = store.GetProviderByRealm(ctx, "acme")
			require.NoError(t, err)
			require.Equal(t, "Acme Inc", got.Name)
			require.Equal(t, want, got.AllowedEmailDomains, "%s: a tenant edit cleared the list", e.name)

			// Another tenant's is its own, and a new one starts with none.
			beta, err := store.CreateProvider(ctx, &model.Provider{Slug: "beta", Name: "Beta", Enabled: true})
			require.NoError(t, err)
			require.Empty(t, beta.AllowedEmailDomains)

			require.NoError(t, store.SetProviderAllowedEmailDomains(ctx, acme.ID, nil))
			got, err = store.GetProvider(ctx, acme.ID)
			require.NoError(t, err)
			require.Empty(t, got.AllowedEmailDomains)

			// Down and up again: what a rollback and a retry do.
			// ⚠ db.Migrate clears goose's base FS on its way out.
			goose.SetBaseFS(drv.MigrationsFS())
			require.NoError(t, goose.DownToContext(ctx, sqlDB, ".", versionBeforeEmailDomains), "%s: down", e.name)
			require.NoError(t, db.Migrate(ctx, drv, sqlDB), "%s: up again", e.name)
		})
	}
}
