package trash_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
	"github.com/brf-tech/filex/backend/internal/trash"
)

// TestAGrantInTheTrashIsShownWhereItCameFrom pins the one rule every screen,
// agent tool and audit line shows a grant on something in the trash by (task
// #403): the path the item came from, marked in the trash, with the trash
// entry to open, never the `.filex-trash/…` key.
func TestAGrantInTheTrashIsShownWhereItCameFrom(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	st, err := store.CreateStorage(ctx, &model.Storage{
		Name: "s", Driver: "local", MountPath: "s", Enabled: true, ConfigJSON: []byte(`{}`), RBACEnabled: true,
	})
	require.NoError(t, err)
	node := func(p string, typ model.NodeType, parent *int64) *model.Node {
		n, err := store.CreateNode(ctx, &model.Node{
			StorageID: st.ID, ParentID: parent, Name: p[len(p)-1:], Path: p,
			PathHash: pathkey.Hash(st.ID, p), StorageKey: p, Type: typ, Size: 1,
		})
		require.NoError(t, err)
		return n
	}
	team := node("/Team", model.NodeTypeDirectory, nil)
	acme := node("/Team/Acme", model.NodeTypeDirectory, &team.ID)
	sub := node("/Team/Acme/sub", model.NodeTypeDirectory, &acme.ID)
	node("/Team/Acme/sub/plan.txt", model.NodeTypeFile, &sub.ID)
	const key = ".filex-trash/1700000000-ab12cd__Acme"
	require.NoError(t, store.SoftDeleteAndRetag(ctx, acme.ID, "/"+key, pathkey.Hash(st.ID, key), acme.Path))
	trashedSub, err := store.GetNodeByPathIncludingDeleted(ctx, st.ID, pathkey.Hash(st.ID, key+"/sub"))
	require.NoError(t, err)

	places := trash.NewGrantPlaces(store)
	shown := func(p string) model.FileGrant {
		g := model.FileGrant{StorageID: st.ID, PathPrefix: p, Level: model.GrantEditor}
		places.Show(ctx, &g)
		return g
	}

	g := shown(key)
	require.Equal(t, "Team/Acme", g.PathPrefix)
	require.True(t, g.InTrash)
	require.Equal(t, acme.ID, g.TrashEntryID, "the folder's own entry")

	g = shown(key + "/sub")
	require.Equal(t, "Team/Acme/sub", g.PathPrefix)
	require.Equal(t, trashedSub.ID, g.TrashEntryID, "the sub-folder, listed in the trash on its own")

	g = shown(key + "/sub/gone.txt")
	require.Equal(t, "Team/Acme/sub/gone.txt", g.PathPrefix, "no row of its own: placed by the entry it is in")
	require.Equal(t, acme.ID, g.TrashEntryID)

	g = shown(".filex-trash/1700000001-ef56ab__Old/a.txt")
	require.Equal(t, "Old/a.txt", g.PathPrefix, "no row at all: the name, still in the trash")
	require.True(t, g.InTrash)
	require.Zero(t, g.TrashEntryID, "nothing to open")

	g = shown("Team/Acme")
	require.Equal(t, model.FileGrant{StorageID: st.ID, PathPrefix: "Team/Acme", Level: model.GrantEditor}, g,
		"a grant on a live path is left as it is")
}
