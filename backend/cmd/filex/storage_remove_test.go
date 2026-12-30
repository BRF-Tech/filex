package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/quotastore"
)

// `filex storage remove` gives the accounts their space back, as the admin
// panel does.
func TestStorageRemove_GivesTheSpaceBack(t *testing.T) {
	dir := t.TempDir()
	dsn := filepath.Join(dir, "filex.db")
	t.Setenv("FILEX_DATA_DIR", dir)
	t.Setenv("FILEX_DB_DRIVER", "sqlite")
	t.Setenv("FILEX_DB_DSN", dsn)

	ctx := context.Background()
	drv, err := db.Get("sqlite")
	require.NoError(t, err)
	conn, err := drv.Open(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, db.Migrate(ctx, drv, conn))
	store := quotastore.New(drv.NewStore(conn))
	u, err := store.CreateUser(ctx, "me@remove.local", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	st, err := store.CreateStorage(ctx, &model.Storage{Name: "old", Driver: "local", MountPath: "/old", Enabled: true})
	require.NoError(t, err)
	_, err = store.CreateNode(quotastore.WithOwner(ctx, u.ID), &model.Node{
		StorageID: st.ID, Name: "a", Path: "/a", PathHash: "a", Type: model.NodeTypeFile, Size: 500})
	require.NoError(t, err)

	c := storageRemoveCmd()
	c.SetArgs([]string{"--name", "old"})
	require.NoError(t, c.Execute())

	used, _, err := store.GetUserUsage(ctx, u.ID)
	require.NoError(t, err)
	assert.Zero(t, used)
}
