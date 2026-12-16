package db_test

import (
	"context"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// versionBeforePublicAccess is the last migration before 00148.
const versionBeforePublicAccess = 147

// The upgrade to 00148 (PR #185) on every engine: a storage from before reads
// back private, public_access round-trips through CreateStorage, GetStorage,
// ListStorages and UpdateStorage, an unknown value is refused by the store
// itself, `filex migrate down` takes the column away without losing the row,
// and the retry brings it back private.
func TestStoragePublicAccessMigrationGoesUpDownAndUpOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			admin := ""
			if e.dsnEnv != "" {
				if admin = envOrSkip(t, e); admin == "" {
					return
				}
			}
			drv, err := db.Get(e.driver)
			require.NoError(t, err)
			ctx := context.Background()
			sqlDB, err := drv.Open(ctx, e.fresh(t, admin))
			require.NoError(t, err)
			t.Cleanup(func() { _ = sqlDB.Close() })

			goose.SetBaseFS(drv.MigrationsFS())
			defer goose.SetBaseFS(nil)
			require.NoError(t, goose.SetDialect(drv.Dialect()))
			require.NoError(t, goose.UpToContext(ctx, sqlDB, ".", versionBeforePublicAccess))
			oldID := seedLegacyStorage(t, sqlDB, e, "eski")

			require.NoError(t, db.Migrate(ctx, drv, sqlDB), "%s: the upgrade to 00148", e.name)
			store := drv.NewStore(sqlDB)
			old, err := store.GetStorage(ctx, oldID)
			require.NoError(t, err, e.name)
			require.Equal(t, model.PublicAccessPrivate, old.PublicAccess, "%s: a storage from before the upgrade stays private", e.name)

			made, err := store.CreateStorage(ctx, &model.Storage{
				Name: "acik", Driver: "local", MountPath: "/acik", Enabled: true,
				PublicAccess: model.PublicAccessRead,
			})
			require.NoError(t, err, e.name)
			require.Equal(t, model.PublicAccessRead, made.PublicAccess, "%s: CreateStorage answers what it wrote", e.name)
			again, err := store.GetStorage(ctx, made.ID)
			require.NoError(t, err, e.name)
			require.Equal(t, model.PublicAccessRead, again.PublicAccess, e.name)

			list, err := store.ListStorages(ctx)
			require.NoError(t, err, e.name)
			seen := map[string]string{}
			for _, st := range list {
				seen[st.Name] = st.PublicAccess
			}
			require.Equal(t, map[string]string{"eski": "", "acik": "read"}, seen, e.name)

			old.PublicAccess = model.PublicAccessRead
			require.NoError(t, store.UpdateStorage(ctx, old), e.name)
			again, err = store.GetStorage(ctx, oldID)
			require.NoError(t, err, e.name)
			require.Equal(t, model.PublicAccessRead, again.PublicAccess, "%s: UpdateStorage writes it", e.name)

			again.PublicAccess = "write"
			require.Error(t, store.UpdateStorage(ctx, again), "%s: the store refuses an unknown value", e.name)
			_, err = store.CreateStorage(ctx, &model.Storage{Name: "yazilir", Driver: "local", MountPath: "/y", PublicAccess: "write"})
			require.Error(t, err, "%s: and on create", e.name)

			// ⚠ db.Migrate clears goose's base FS on its way out.
			goose.SetBaseFS(drv.MigrationsFS())
			require.NoError(t, goose.DownToContext(ctx, sqlDB, ".", versionBeforePublicAccess), "%s: down", e.name)
			_, err = sqlDB.ExecContext(ctx, `SELECT public_access FROM storages`)
			require.Error(t, err, "%s: down drops the column", e.name)
			var name string
			require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT name FROM storages WHERE name = 'acik'`).Scan(&name),
				"%s: the row reads without the column", e.name)

			require.NoError(t, db.Migrate(ctx, drv, sqlDB), "%s: up again", e.name)
			back, err := store.GetStorage(ctx, made.ID)
			require.NoError(t, err, e.name)
			require.Equal(t, model.PublicAccessPrivate, back.PublicAccess,
				"%s: after down and up every storage is private again", e.name)
		})
	}
}
