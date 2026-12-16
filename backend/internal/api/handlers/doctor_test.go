package handlers_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	_ "github.com/brf-tech/filex/backend/internal/db/drivers/sqlite"
	"github.com/brf-tech/filex/backend/internal/doctor"
	"github.com/brf-tech/filex/backend/internal/tenant"
)

func TestDoctorPlatformOnly(t *testing.T) {
	ctx := context.Background()
	cfg := config.Default()
	cfg.Upload.StagingDir = t.TempDir()
	drv := db.MustGet("sqlite")
	conn, err := drv.Open(ctx, filepath.Join(cfg.Upload.StagingDir, "doctor.db"))
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, db.Migrate(ctx, drv, conn))
	runner := doctor.Runner{Config: cfg, Driver: drv, Conn: conn, Store: drv.NewStore(conn), InServer: true}
	h := handlers.NewDoctor(runner)
	req := httptest.NewRequest("POST", "/api/admin/doctor?lang=en&offline=true", nil)
	for _, scope := range []*tenant.Scope{tenant.DenyAll, {ProviderID: 3}} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req.WithContext(tenant.WithScope(ctx, scope)))
		require.Equal(t, 403, rec.Code)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req.WithContext(tenant.WithScope(ctx, &tenant.Scope{IsSupertenant: true})))
	require.Equal(t, 200, rec.Code)
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	var got doctor.Report
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, doctor.OK, got.Level)
	want := runner.Run(ctx, "en", true)
	require.Len(t, got.Checks, len(want.Checks))
	for i, c := range want.Checks {
		require.Equal(t, c.Code, got.Checks[i].Code)
		require.Equal(t, c.Message, got.Checks[i].Message)
	}
}
