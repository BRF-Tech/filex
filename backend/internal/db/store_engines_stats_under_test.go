package db_test

import (
	"context"
	"path"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

// TestStatsUnderIsStorageStatsForOneFolderOnEveryEngine: StatsUnder counts,
// for one folder (or one file), exactly the rows StorageStats counts for the
// whole storage - live files, their own bytes, drafts left out - so the
// figures of the folders at the top of a storage add up to the storage's.
//
// It is what a person holding grants on a few folders is told about a drive
// (GET /api/files/quota/storages, GitHub #149): a folder row's cached size
// (the recursive total RecomputeFolderSizes stores), a trashed file, a
// sibling that only starts with the folder's name or another storage's
// files counted here would be bytes of folders they were never shown.
func TestStatsUnderIsStorageStatsForOneFolderOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			st := createEngineStorage(t, store)
			other, err := store.CreateStorage(ctx, &model.Storage{
				Name: "other", Driver: "local", MountPath: "/data/other", ConfigJSON: []byte(`{"root":"/data/other"}`),
				SyncMode: model.SyncModePoll, SyncIntervalS: 900, Enabled: true,
			})
			require.NoError(t, err)

			seed := func(storageID int64, p string, typ model.NodeType, size int64) *model.Node {
				t.Helper()
				n, err := store.CreateNode(ctx, &model.Node{
					StorageID: storageID, Name: path.Base(p), Path: p, PathHash: pathkey.Hash(storageID, p),
					StorageKey: p, Type: typ, Size: size,
				})
				require.NoError(t, err, "seed %s", p)
				return n
			}
			dir, file := model.NodeTypeDirectory, model.NodeTypeFile
			// A folder row's size is the recursive total of what is in it: it
			// must not be counted on top of the files themselves.
			seed(st.ID, "/Proje", dir, 9999)
			seed(st.ID, "/Proje/a.pdf", file, 100)
			seed(st.ID, "/Proje/alt", dir, 5555)
			seed(st.ID, "/Proje/alt/b.pdf", file, 20)
			seed(st.ID, "Proje/c.txt", file, 3) // the bare spelling
			trashed := seed(st.ID, "/Proje/silinmiş.pdf", file, 7000)
			require.NoError(t, store.SoftDeleteNode(ctx, trashed.ID))
			seed(st.ID, "/Proje-eski/x.pdf", file, 40000)
			seed(st.ID, "/Diğer/d.bin", file, 500)
			seed(st.ID, "/kök.txt", file, 1)
			seed(st.ID, "/.filex-drafts/7/k/taslak.docx", file, 80000)
			seed(other.ID, "/Proje/başka.pdf", file, 123456)

			stats := func(dir string) [2]int64 {
				t.Helper()
				files, size, err := store.StatsUnder(ctx, st.ID, dir)
				require.NoError(t, err, "StatsUnder(%q)", dir)
				return [2]int64{files, size}
			}
			require.Equal(t, [2]int64{3, 123}, stats("Proje"), "the folder's live files, in both spellings, below it at any depth")
			require.Equal(t, [2]int64{3, 123}, stats("/Proje/"), "however the folder is spelled")
			require.Equal(t, [2]int64{1, 20}, stats("Proje/alt"))
			require.Equal(t, [2]int64{1, 100}, stats("Proje/a.pdf"), "one file granted alone is that file")
			require.Equal(t, [2]int64{0, 0}, stats("Proje/silinmiş.pdf"), "a trashed file is not counted")
			require.Equal(t, [2]int64{0, 0}, stats(".filex-drafts/7"), "drafts are left out, as StorageStats leaves them out")
			require.Equal(t, [2]int64{0, 0}, stats("yok"))
			require.Equal(t, [2]int64{0, 0}, stats(""), "the storage root is not a subtree: its figure is StorageStats")

			// The top of the storage, folder by folder, is the storage.
			files, size, err := store.StorageStats(ctx, st.ID)
			require.NoError(t, err)
			var sum [2]int64
			for _, top := range []string{"Proje", "Proje-eski", "Diğer", "kök.txt", ".filex-drafts"} {
				got := stats(top)
				sum[0] += got[0]
				sum[1] += got[1]
			}
			require.Equal(t, [2]int64{files, size}, sum, "the figures of the folders at the top add up to StorageStats")
			require.Equal(t, [2]int64{6, 40624}, sum)
		})
	}
}
