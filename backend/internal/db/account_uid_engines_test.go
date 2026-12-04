package db_test

import (
	"context"
	"path"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

// TestAccountUIDOnEveryEngine: an account's uid (migration 00141,
// db.AccountUIDSQL; task #400, the New accounts setting's own folder) is
// given once and never changes, no two accounts share one, and whether the
// account is still owed its own folder is written over.
func TestAccountUIDOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			a, err := store.CreateUser(ctx, "a@example.test", "x", "user", "en", "")
			require.NoError(t, err)
			b, err := store.CreateUser(ctx, "b@example.test", "x", "user", "en", "")
			require.NoError(t, err)

			ua, err := store.EnsureUserUID(ctx, a.ID)
			require.NoError(t, err)
			require.Len(t, ua, 36)
			again, err := store.EnsureUserUID(ctx, a.ID)
			require.NoError(t, err)
			assert.Equal(t, ua, again, "given once")
			ub, err := store.EnsureUserUID(ctx, b.ID)
			require.NoError(t, err)
			assert.NotEqual(t, ua, ub)
			_, err = store.EnsureUserUID(ctx, 999_999)
			assert.Error(t, err, "no such account")

			due, err := store.UserHomeFolderDue(ctx, a.ID)
			require.NoError(t, err)
			assert.False(t, due, "not owed by default")
			require.NoError(t, store.SetUserHomeFolderDue(ctx, a.ID, true))
			due, err = store.UserHomeFolderDue(ctx, a.ID)
			require.NoError(t, err)
			assert.True(t, due)
			due, err = store.UserHomeFolderDue(ctx, b.ID)
			require.NoError(t, err)
			assert.False(t, due, "only that account")
			require.NoError(t, store.SetUserHomeFolderDue(ctx, a.ID, false))
			due, err = store.UserHomeFolderDue(ctx, a.ID)
			require.NoError(t, err)
			assert.False(t, due)
			due, err = store.UserHomeFolderDue(ctx, 999_999)
			require.NoError(t, err)
			assert.False(t, due)

			// Every account's own folder, with where it is: the explorer names
			// them after their owners. A folder in the trash is left out, and
			// a deleted account's link goes with it.
			st := createEngineStorage(t, store)
			mk := func(p string) *model.Node {
				n, err := store.CreateNode(ctx, &model.Node{
					StorageID: st.ID, Name: path.Base(p), Path: p, PathHash: pathkey.Hash(st.ID, p),
					StorageKey: p, Type: model.NodeTypeDirectory,
				})
				require.NoError(t, err)
				return n
			}
			na, nb := mk("/People/"+ua), mk("/People/"+ub)
			require.NoError(t, store.SetUserNodeMeta(ctx, a.ID, na.ID, "home_folder", "1"))
			require.NoError(t, store.SetUserNodeMeta(ctx, b.ID, nb.ID, "home_folder", "2"))
			require.NoError(t, store.SetUserNodeMeta(ctx, a.ID, nb.ID, "starred", "1"))
			links, err := store.ListUserNodeLinks(ctx, "home_folder")
			require.NoError(t, err)
			assert.Equal(t, []db.UserNodeLink{
				{UserID: a.ID, NodeID: na.ID, StorageID: st.ID, Path: "/People/" + ua},
				{UserID: b.ID, NodeID: nb.ID, StorageID: st.ID, Path: "/People/" + ub},
			}, links)
			require.NoError(t, store.DeleteUser(ctx, b.ID))
			links, err = store.ListUserNodeLinks(ctx, "home_folder")
			require.NoError(t, err)
			assert.Len(t, links, 1, "the deleted account's link went with it")
		})
	}
}
