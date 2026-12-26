package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	embedded "github.com/brf-tech/filex/backend/embed"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/server"
)

// `filex thumb backfill` builds a server to reach the storages, beside the one
// that is running. It took over that one's jobs: every row at work went back
// in the queue, where the running server picked it up a second time.
func TestServerNew_LeavesARunningJobAlone(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dsn := filepath.Join(dir, "filex.db")
	for k, v := range map[string]string{
		"FILEX_DATA_DIR": dir, "FILEX_DB_DRIVER": "sqlite", "FILEX_DB_DSN": dsn,
		"FILEX_SEARCH_ENABLED": "false", "FILEX_THUMBS_ENABLED": "false", "FILEX_UPDATE_CHECK": "0", "FILEX_APP_PLUGINS_DISABLED": "1",
	} {
		t.Setenv(k, v)
	}
	engine := db.MustGet("sqlite")
	conn, err := engine.Open(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, db.Migrate(ctx, engine, conn))
	_, err = conn.ExecContext(ctx, `INSERT INTO pending_ops (kind, storage_id, sources_json, dest, total, status, started_at) VALUES ('copy', 1, '["a"]', 'to/', 1, 'running', CURRENT_TIMESTAMP)`)
	require.NoError(t, err)

	cfg, err := loadConfig()
	require.NoError(t, err)
	life, end := context.WithCancel(ctx)
	defer end()
	_, err = server.New(life, cfg, embedded.FS)
	require.NoError(t, err)

	var status string
	var begun bool
	require.NoError(t, conn.QueryRowContext(ctx, `SELECT status, started_at IS NOT NULL FROM pending_ops`).Scan(&status, &begun))
	require.Equal(t, "running", status)
	require.True(t, begun)
}
