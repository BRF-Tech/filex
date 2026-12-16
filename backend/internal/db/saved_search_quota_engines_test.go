package db_test

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// Migration 147 also needs working store queries on each SQL dialect.
func TestSavedSearchAndTenantQuotaOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			pool, driver := openMigrated(t, e)
			store := driver.NewStore(pool)
			ctx := t.Context()
			user, err := store.CreateUser(ctx, "reader@example.test", "x", model.RoleUser, "en", "UTC")
			require.NoError(t, err)
			tenant, err := store.CreateProvider(ctx, &model.Provider{
				Slug: "acme", Name: "Acme", Enabled: true, QuotaBytes: 1 << 34,
			})
			require.NoError(t, err)
			require.Equal(t, int64(1<<34), tenant.QuotaBytes)
			require.NoError(t, store.SetUserProvider(ctx, user.ID, tenant.ID, ""))
			tenant.QuotaBytes = 1 << 35
			require.NoError(t, store.UpdateProvider(ctx, tenant))
			used, pending, limit, err := store.TenantUsage(ctx, user.ID, 0, false)
			require.NoError(t, err)
			require.Zero(t, used)
			require.Zero(t, pending)
			require.Equal(t, int64(1<<35), limit)

			// Sums of real rows: Postgres sums a bigint as NUMERIC, which
			// would not scan into an int64 without a cast.
			_, err = pool.ExecContext(ctx, `UPDATE users SET usage_bytes=5000000000 WHERE email='reader@example.test'`)
			require.NoError(t, err)
			st, err := store.CreateStorage(ctx, &model.Storage{Name: "tenant-disk", Driver: "local", MountPath: "/tenant-disk", Enabled: true})
			require.NoError(t, err)
			require.NoError(t, store.CreateStagedUpload(ctx, &model.StagedUpload{
				ID: "c0ffee00-1111-2222-3333-444444444444", UserID: user.ID, StorageID: st.ID,
				StorageKey: "/big.iso", TotalSize: 3000000000, ChunkSize: 1 << 20,
				State: model.StagedUploadStaging, ExpiresAt: time.Now().Add(time.Hour),
			}))
			used, pending, _, err = store.TenantUsage(ctx, user.ID, 0, false)
			require.NoError(t, err)
			require.Equal(t, int64(5000000000), used)
			require.Equal(t, int64(3000000000), pending)

			search := db.SavedSearch{
				ID: "bbef9d89-499e-47e9-b1ef-759a9bbf4991", Name: "Arşiv", Query: "rapor", Scope: "content",
				Target: "files://", Filters: json.RawMessage(`{"type":"pdf"}`),
			}
			require.NoError(t, store.SavedSearchWrite(ctx, user.ID, search, true))
			// An unchanged update can report zero affected rows on MySQL.
			require.NoError(t, store.SavedSearchWrite(ctx, user.ID, search, false))
			search.Name = "Raporlar"
			require.NoError(t, store.SavedSearchWrite(ctx, user.ID, search, false))
			rows, err := store.SavedSearchList(ctx, user.ID)
			require.NoError(t, err)
			require.Equal(t, []db.SavedSearch{search}, rows)
			require.NoError(t, store.SavedSearchDelete(ctx, user.ID, search.ID))
			require.ErrorIs(t, store.SavedSearchWrite(ctx, user.ID, search, false), sql.ErrNoRows)
		})
	}
}
