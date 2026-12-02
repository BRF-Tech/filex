package db_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

// Issue #383, on every engine: the deleted folders the trash purge keeps are
// the deleted rows that LIVE rows still name as their parent - the shape a
// live install had nine of (an older scan deleted each folder's row alone and
// left its files live under it). A deleted folder with only deleted rows
// under it, a live folder with live rows, and another storage's held folder
// are never listed; the count is of the live rows only.
func TestListHeldFoldersOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			st := createEngineStorage(t, store)
			other, err := store.CreateStorage(ctx, &model.Storage{
				Name: "other", Driver: "local", MountPath: "/data/other",
				ConfigJSON: []byte(`{"root":"/data/other"}`), SyncMode: model.SyncModePoll,
				SyncIntervalS: 900, Enabled: true,
			})
			require.NoError(t, err)

			mk := func(sid int64, p string, typ model.NodeType, parent *int64) *model.Node {
				n, err := store.CreateNode(ctx, &model.Node{
					StorageID: sid, ParentID: parent, Name: lastSegment(p), Path: p,
					PathHash: pathkey.Hash(sid, p), StorageKey: p, Type: typ, Size: 1,
				})
				require.NoError(t, err, "create %s", p)
				return n
			}

			// Held: deleted where it stood, two live files and a deleted one under it.
			heldDir := mk(st.ID, "/dtc/playbooks", model.NodeTypeDirectory, nil)
			mk(st.ID, "/dtc/playbooks/site.yml", model.NodeTypeFile, &heldDir.ID)
			mk(st.ID, "/dtc/playbooks/hosts.yml", model.NodeTypeFile, &heldDir.ID)
			goneKid := mk(st.ID, "/dtc/playbooks/eski.yml", model.NodeTypeFile, &heldDir.ID)
			require.NoError(t, store.SoftDeleteNode(ctx, goneKid.ID))
			require.NoError(t, store.SoftDeleteNode(ctx, heldDir.ID))

			// Not held: deleted, and only deleted rows under it.
			doneDir := mk(st.ID, "/arsiv", model.NodeTypeDirectory, nil)
			doneKid := mk(st.ID, "/arsiv/a.txt", model.NodeTypeFile, &doneDir.ID)
			require.NoError(t, store.SoftDeleteNode(ctx, doneKid.ID))
			require.NoError(t, store.SoftDeleteNode(ctx, doneDir.ID))

			// Not held: live, with a live row under it.
			liveDir := mk(st.ID, "/canli", model.NodeTypeDirectory, nil)
			mk(st.ID, "/canli/b.txt", model.NodeTypeFile, &liveDir.ID)

			// Another storage's held folder.
			otherDir := mk(other.ID, "/x", model.NodeTypeDirectory, nil)
			mk(other.ID, "/x/c.txt", model.NodeTypeFile, &otherDir.ID)
			require.NoError(t, store.SoftDeleteNode(ctx, otherDir.ID))

			// A second held folder, to see the order and the limit.
			held2 := mk(st.ID, "/fish/cv", model.NodeTypeDirectory, nil)
			mk(st.ID, "/fish/cv/.keepdir", model.NodeTypeFile, &held2.ID)
			require.NoError(t, store.SoftDeleteNode(ctx, held2.ID))

			got, err := store.ListHeldFolders(ctx, st.ID, 0)
			require.NoError(t, err)
			require.Equal(t, []db.HeldFolder{{ID: heldDir.ID, LiveRows: 2}, {ID: held2.ID, LiveRows: 1}}, got,
				"exactly the deleted folders with live rows under them, in id order, counting the live rows only")

			one, err := store.ListHeldFolders(ctx, st.ID, 1)
			require.NoError(t, err)
			require.Equal(t, []db.HeldFolder{{ID: heldDir.ID, LiveRows: 2}}, one)

			elsewhere, err := store.ListHeldFolders(ctx, other.ID, 0)
			require.NoError(t, err)
			require.Equal(t, []db.HeldFolder{{ID: otherDir.ID, LiveRows: 1}}, elsewhere)
		})
	}
}
