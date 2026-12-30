package handlers

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	_ "github.com/brf-tech/filex/backend/internal/db/drivers/sqlite"
	"github.com/brf-tech/filex/backend/internal/folderlook"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/tenant"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// ── Folder appearance (GitHub #157, task #424) ──────────────────────────

// The listing carries `look` on folder rows only, the reader's own over the
// team's, and a reader confined to a tenant never sees another tenant's.
func TestAnnotateFolderLooks_OwnOverTeamFoldersOnlyTenantsApart(t *testing.T) {
	ctx := context.Background()
	drv := db.MustGet("sqlite")
	conn, err := drv.Open(ctx, "file:folder_looks_"+t.Name()+"?mode=memory&cache=shared")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, dbtest.LoadMigrated(conn))
	store := drv.NewStore(conn)
	st, err := store.CreateStorage(ctx, &model.Storage{Name: "team", Driver: "local", MountPath: "/team",
		ConfigJSON: []byte(`{"root":"/nowhere"}`), Enabled: true})
	require.NoError(t, err)
	ada, err := store.CreateUser(ctx, "ada@example.test", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	bob, err := store.CreateUser(ctx, "bob@example.test", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	node := func(p string, typ model.NodeType) *model.Node {
		n, err := store.CreateNode(ctx, &model.Node{StorageID: st.ID, Name: strings.TrimPrefix(p, "/"), Path: p,
			PathHash: pathkey.Hash(st.ID, p), StorageKey: p, Type: typ})
		require.NoError(t, err)
		return n
	}
	dir, other, file := node("/Projects", model.NodeTypeDirectory), node("/Other", model.NodeTypeDirectory), node("/a.txt", model.NodeTypeFile)
	put := func(n *model.Node, tenantID, owner int64, color string) {
		_, err := store.PutFolderLook(ctx, model.FolderLookRow{NodeID: n.ID, TenantID: tenantID, OwnerID: owner, Color: color, Icon: "star"})
		require.NoError(t, err)
	}
	put(dir, 0, 0, "#111111")
	put(dir, 0, ada.ID, "#222222")
	put(other, 7, 0, "#333333")
	// A file never carries one, even with a row (a folder replaced by a
	// file of the same id cannot happen, but the rule is the type).
	put(file, 0, 0, "#444444")

	rows := func() []map[string]any {
		return []map[string]any{
			{"id": dir.ID, "type": "dir"}, {"id": other.ID, "type": "dir"}, {"id": file.ID, "type": "file"},
			{"type": "dir", "path": "disk-only"},
		}
	}
	look := func(e map[string]any) *model.FolderLook {
		l, ok := e["look"].(model.FolderLook)
		if !ok {
			return nil
		}
		return &l
	}

	// Ada, unconfined: her own on Projects; Other's tenant-7 row is not the
	// storage's tenant (none: 0), so it is not drawn.
	files := rows()
	annotateFolderLooks(auth.WithUser(ctx, ada), store, files)
	require.NotNil(t, look(files[0]))
	require.Equal(t, "#222222", look(files[0]).Color)
	require.True(t, look(files[0]).Mine)
	require.True(t, strings.HasPrefix(look(files[0]).IconURL, folderlook.EmblemPathPrefix+"star.svg"))
	require.Nil(t, look(files[1]))
	require.Nil(t, look(files[2]), "a file has no appearance")
	require.Nil(t, look(files[3]))

	// Bob: the team's.
	files = rows()
	annotateFolderLooks(auth.WithUser(ctx, bob), store, files)
	require.Equal(t, "#111111", look(files[0]).Color)
	require.False(t, look(files[0]).Mine)

	// Bob confined to tenant 7: tenant 7's and tenant 0's.
	files = rows()
	annotateFolderLooks(tenant.WithScope(auth.WithUser(ctx, bob), &tenant.Scope{ProviderID: 7}), store, files)
	require.Equal(t, "#111111", look(files[0]).Color)
	require.Equal(t, "#333333", look(files[1]).Color)

	// Confined to tenant 8: tenant 7's is not theirs.
	files = rows()
	annotateFolderLooks(tenant.WithScope(auth.WithUser(ctx, bob), &tenant.Scope{ProviderID: 8}), store, files)
	require.Nil(t, look(files[1]))
}
