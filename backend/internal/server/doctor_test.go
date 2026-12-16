package server

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/config"
)

// A doctor pointed at a SQLite file that is not there says so, and leaves no
// empty database behind (SQLite would make one at the first query) (#237).
func TestDoctorDatabaseMissing(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DB.Driver = "sqlite"
	cfg.DB.DSN = "file:" + filepath.Join(dir, "filex.db") + "?_pragma=busy_timeout(5000)"
	cfg.Upload.StagingDir = dir
	r := Doctor(context.Background(), cfg, "en", true)
	require.Len(t, r.Checks, 1, "%v", r.Checks)
	require.Equal(t, "doctor.database_missing", r.Checks[0].Code)
	require.NotEmpty(t, r.Checks[0].Message)
	require.NoFileExists(t, filepath.Join(dir, "filex.db"))

	require.False(t, sqliteMissing("postgres", "postgres://db/filex"))
	require.False(t, sqliteMissing("sqlite", ":memory:"))
	require.False(t, sqliteMissing("sqlite", filepath.Join(dir)), "a path that is there is left to opening it")
	require.True(t, sqliteMissing("sqlite", filepath.Join(dir, "nope.db")))
}
