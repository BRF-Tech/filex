package handlers

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	_ "github.com/brf-tech/filex/backend/internal/db/drivers/sqlite"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/rules"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// A file the one who asks may not see is counted and never named.
func TestRules_APreviewNamesOnlyWhatTheReaderMaySee(t *testing.T) {
	ctx := auth.WithUser(context.Background(), &model.User{ID: 1, Role: model.RoleUser})
	drv := db.MustGet("sqlite")
	conn, err := drv.Open(ctx, "file:rules_preview?mode=memory&cache=shared")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, dbtest.LoadMigrated(conn))
	store := drv.NewStore(conn)
	st, err := store.CreateStorage(ctx, &model.Storage{Name: "main", Driver: "local", MountPath: "/main", Enabled: true, ConfigJSON: []byte(`{}`)})
	require.NoError(t, err)
	for _, name := range []string{"open.txt", "private.txt"} {
		_, err := store.CreateNode(ctx, &model.Node{StorageID: st.ID, Name: name, Path: "/" + name, PathHash: pathkey.Hash(st.ID, name), Type: model.NodeTypeFile, Size: 5})
		require.NoError(t, err)
	}
	h := &Rules{ops: &aiOps{store: store}}
	p := &rules.Parsed{FileRule: &model.FileRule{StorageID: st.ID, FolderPath: "/"}, Actions: []rules.Action{{Type: rules.ActTrash}}}
	all, no, err := h.fitting(ctx, p, []string{""}, nil)
	require.NoError(t, err)
	require.Nil(t, no)
	assert.Len(t, all.Matches, 2)
	some, no, err := h.fitting(ctx, p, []string{""}, func(rel string) bool { return rel != "private.txt" })
	require.NoError(t, err)
	require.Nil(t, no)
	if assert.Len(t, some.Matches, 1) {
		assert.Equal(t, "main://open.txt", some.Matches[0].Path)
	}
	assert.Equal(t, []any{2, 1, int64(10), false}, []any{some.Total, some.Hidden, some.Size, some.Capped})
}
