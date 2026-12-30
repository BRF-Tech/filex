package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
)

// The journal and the kept versions (00170) on every engine.
func TestFileChangesOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			st, err := store.CreateStorage(ctx, &model.Storage{Name: "main", Driver: "local", MountPath: "/m", Enabled: true})
			require.NoError(t, err)

			actor := int64(7)
			base := int64(1_700_000_000_000)
			for i := int64(0); i < 10; i++ {
				c := &model.FileChange{AtMs: base + i, StorageID: st.ID, NodeID: i, Kind: model.ChangeMove,
					NodeType: model.NodeTypeFile, Path: "/Müşteri/ı.txt", DestPath: "/b", Size: 5_000_000_000, Etag: "e", Source: model.ChangeByFilex}
				if i%2 == 0 {
					c.ActorID = &actor
				}
				require.NoError(t, store.AppendFileChange(ctx, c))
			}
			page, err := store.ListFileChanges(ctx, st.ID, base+3, 0, 4)
			require.NoError(t, err)
			require.Len(t, page, 4)
			require.EqualValues(t, 3, page[0].NodeID)
			require.Nil(t, page[0].ActorID)
			require.EqualValues(t, 7, *page[1].ActorID)
			require.Equal(t, "/Müşteri/ı.txt", page[0].Path)
			require.EqualValues(t, 5_000_000_000, page[0].Size)
			rest, err := store.ListFileChanges(ctx, st.ID, base+3, page[3].ID, 100)
			require.NoError(t, err)
			require.Len(t, rest, 3)

			var pruned int64
			for more := true; more; {
				var n int64
				n, more, err = store.PruneFileChanges(ctx, base+6, 4)
				require.NoError(t, err)
				pruned += n
			}
			require.EqualValues(t, 6, pruned)

			// The versions of a file that goes, and comes back.
			mk := func(p, hash string) *model.Node {
				n, err := store.CreateNode(ctx, &model.Node{StorageID: st.ID, Name: "a", Path: p, PathHash: hash, Type: model.NodeTypeFile})
				require.NoError(t, err)
				return n
			}
			n := mk("/Müşteri/a", "h1")
			for i := 1; i <= 3; i++ {
				_, err := store.CreateNodeVersion(ctx, &model.NodeVersion{NodeID: n.ID, VersionN: i, Size: int64(i), Etag: "v", StorageKey: "k" + string(rune('0'+i))})
				require.NoError(t, err)
			}
			over, err := store.ListNodeIDsWithVersionsOver(ctx, 2)
			require.NoError(t, err)
			require.Equal(t, []int64{n.ID}, over)
			over, err = store.ListNodeIDsWithVersionsOver(ctx, 3)
			require.NoError(t, err)
			require.Empty(t, over)

			// Inside the transaction that deletes the row, as the scan does.
			dropped := time.Now().Unix()
			require.NoError(t, store.WithTx(ctx, func(ctx context.Context) error {
				kept, err := store.KeepNodeVersions(ctx, n, dropped)
				if err != nil {
					return err
				}
				require.Equal(t, 3, kept)
				return store.HardDeleteNode(ctx, n.ID)
			}))
			has, err := store.HasKeptVersions(ctx, st.ID)
			require.NoError(t, err)
			require.True(t, has)
			under, err := store.ListKeptVersionsUnder(ctx, st.ID, "Müşteri")
			require.NoError(t, err)
			require.Len(t, under, 3)
			require.Equal(t, dropped, under[0].DroppedAt)
			none, err := store.ListKeptVersionsUnder(ctx, st.ID, "Müşter")
			require.NoError(t, err)
			require.Empty(t, none)
			early, err := store.ListExpiredKeptVersions(ctx, dropped, 0, 10)
			require.NoError(t, err)
			require.Empty(t, early)
			due, err := store.ListExpiredKeptVersions(ctx, dropped+1, under[0].ID, 10)
			require.NoError(t, err)
			require.Len(t, due, 2)

			back := mk("/Müşteri/a", "h1")
			_, err = store.CreateNodeVersion(ctx, &model.NodeVersion{NodeID: back.ID, VersionN: 1, StorageKey: "own"})
			require.NoError(t, err)
			got, err := store.AttachKeptVersions(ctx, st.ID, "h1", back.ID)
			require.NoError(t, err)
			require.Equal(t, 3, got)
			vs, err := store.ListNodeVersions(ctx, back.ID)
			require.NoError(t, err)
			require.Len(t, vs, 4)
			numbers := map[int]string{}
			for _, v := range vs {
				numbers[v.VersionN] = v.StorageKey
				require.False(t, v.CreatedAt.IsZero())
			}
			require.Equal(t, map[int]string{1: "own", 2: "k1", 3: "k2", 4: "k3"}, numbers)
			got, err = store.AttachKeptVersions(ctx, st.ID, "h1", back.ID)
			require.NoError(t, err)
			require.Zero(t, got)
			gone, err := store.DeleteKeptVersion(ctx, under[0].ID)
			require.NoError(t, err)
			require.False(t, gone, "a row that went to a file is not there to delete")

			// The storage takes its journal and its kept versions with it.
			_, err = store.KeepNodeVersions(ctx, back, dropped)
			require.NoError(t, err)
			require.NoError(t, store.DeleteStorage(ctx, st.ID))
			for _, table := range []string{"file_changes", "kept_versions"} {
				var left int
				require.NoError(t, sqlDB.QueryRow(`SELECT COUNT(*) FROM `+table).Scan(&left))
				require.Zero(t, left, table)
			}
		})
	}
}
