package db_test

import (
	"context"
	"path"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

// TestAISearchOnEveryEngine walks the AI search's index (migration 00159) on
// every engine: a file's passages are replaced as one, vectors come back byte
// for byte (a zero, a high bit), only the live files of the storages asked
// for and of one profile are candidates, the pages do not overlap, and a file
// deleted for good takes its vectors with it. Written ONCE for every engine
// (db.AISearchSQL), so it is measured once for every engine.
func TestAISearchOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			st := createEngineStorage(t, store)
			other, err := store.CreateStorage(ctx, &model.Storage{
				Name: "other", Driver: "local", MountPath: "/other", SyncMode: model.SyncModePoll, SyncIntervalS: 900, Enabled: true,
			})
			require.NoError(t, err)
			node := func(storage int64, p string, typ model.NodeType) *model.Node {
				t.Helper()
				n, err := store.CreateNode(ctx, &model.Node{
					StorageID: storage, Name: path.Base(p), Path: p, PathHash: pathkey.Hash(storage, p),
					Type: typ, Mime: "text/plain", Size: 1, SyncState: model.SyncStateSynced,
				})
				require.NoError(t, err)
				return n
			}
			a := node(st.ID, "/a.txt", model.NodeTypeFile)
			node(st.ID, "/folder", model.NodeTypeDirectory)
			b := node(st.ID, "/b.txt", model.NodeTypeFile)
			c := node(other.ID, "/c.txt", model.NodeTypeFile)

			none, err := store.GetAIDocument(ctx, a.ID)
			require.NoError(t, err)
			require.Nil(t, none)

			raw := []byte{0, 1, 127, 128, 255, '\'', '\\', 0}
			put := func(n *model.Node, profile, state string, vecs ...model.AIVector) {
				t.Helper()
				require.NoError(t, store.PutAIDocument(ctx, &model.AIDocument{
					NodeID: n.ID, Profile: profile, ContentSig: "sig", State: state, UpdatedMs: 1735000000123,
				}, vecs))
			}
			put(a, "p1", model.AIDocumentReady,
				model.AIVector{Chunk: 0, Start: 0, End: 10, Vec: raw}, model.AIVector{Chunk: 1, Start: 8, End: 20, Vec: []byte{9}})
			put(b, "p1", model.AIDocumentReady, model.AIVector{Chunk: 0, Start: 0, End: 5, Vec: []byte{1}})
			put(c, "p1", model.AIDocumentReady, model.AIVector{Chunk: 0, Start: 0, End: 5, Vec: []byte{2}})

			got, err := store.GetAIDocument(ctx, a.ID)
			require.NoError(t, err)
			require.Equal(t, &model.AIDocument{NodeID: a.ID, Profile: "p1", ContentSig: "sig", Chunks: 2,
				State: model.AIDocumentReady, UpdatedMs: 1735000000123}, got)
			vecs, err := store.ListAIVectors(ctx, []int64{a.ID})
			require.NoError(t, err)
			require.Len(t, vecs, 2)
			require.Equal(t, &model.AIVector{NodeID: a.ID, Chunk: 0, Start: 0, End: 10, Vec: raw}, vecs[0])

			// Replaced as one: the second passage is gone.
			put(a, "p1", model.AIDocumentReady, model.AIVector{Chunk: 0, Start: 0, End: 3, Vec: []byte{7}})
			vecs, err = store.ListAIVectors(ctx, []int64{a.ID, b.ID})
			require.NoError(t, err)
			require.Len(t, vecs, 2)
			require.Equal(t, []byte{7}, vecs[0].Vec)

			candidates := func(profile string, after int64, limit int, storages ...int64) []int64 {
				t.Helper()
				nodes, err := store.ListAICandidates(ctx, profile, storages, after, limit)
				require.NoError(t, err)
				ids := []int64{}
				for _, n := range nodes {
					ids = append(ids, n.ID)
				}
				return ids
			}
			require.Equal(t, []int64{a.ID, b.ID}, candidates("p1", 0, 10, st.ID), "one storage's files only")
			require.Equal(t, []int64{a.ID, b.ID, c.ID}, candidates("p1", 0, 10, st.ID, other.ID))
			require.Empty(t, candidates("p1", 0, 10), "no storage, no file")
			require.Empty(t, candidates("p2", 0, 10, st.ID))
			require.Equal(t, []int64{a.ID}, candidates("p1", 0, 1, st.ID))
			require.Equal(t, []int64{b.ID}, candidates("p1", a.ID, 1, st.ID), "the next page")

			live := func(after int64, limit int) []int64 {
				t.Helper()
				nodes, err := store.ListLiveFilesAfter(ctx, after, limit)
				require.NoError(t, err)
				ids := []int64{}
				for _, n := range nodes {
					ids = append(ids, n.ID)
				}
				return ids
			}
			require.Equal(t, []int64{a.ID, b.ID, c.ID}, live(0, 10), "files, not folders")
			require.Equal(t, []int64{b.ID}, live(a.ID, 1))

			// Refused, and of another profile.
			put(b, "p1", model.AIDocumentFailed)
			put(c, "p2", model.AIDocumentReady, model.AIVector{Vec: []byte{1}, End: 1})
			require.Equal(t, []int64{a.ID}, candidates("p1", 0, 10, st.ID, other.ID))
			stats, err := store.AIIndexStats(ctx, "p1")
			require.NoError(t, err)
			require.Equal(t, model.AIIndexStats{Ready: 1, Failed: 1, Other: 1}, stats)
			docs, err := store.ListAIDocuments(ctx, []int64{a.ID, b.ID, 999999})
			require.NoError(t, err)
			require.Len(t, docs, 2)
			require.Equal(t, model.AIDocumentFailed, docs[b.ID].State)

			// In the trash: no candidate, and nothing to index.
			require.NoError(t, store.SoftDeleteNode(ctx, a.ID))
			require.Empty(t, candidates("p1", 0, 10, st.ID))
			require.Equal(t, []int64{b.ID, c.ID}, live(0, 10))

			// Deleted for good: the vectors go with it.
			count := func(id int64) (n int) {
				t.Helper()
				q := `SELECT (SELECT COUNT(*) FROM ai_documents WHERE node_id=?) + (SELECT COUNT(*) FROM ai_vectors WHERE node_id=?)`
				if e.name == "postgres" {
					q = db.DollarPlaceholders(q)
				}
				require.NoError(t, sqlDB.QueryRowContext(ctx, q, id, id).Scan(&n))
				return n
			}
			require.Equal(t, 2, count(a.ID))
			require.NoError(t, store.HardDeleteNode(ctx, a.ID))
			require.Zero(t, count(a.ID), "ON DELETE CASCADE")

			require.NoError(t, store.DeleteAIDocument(ctx, c.ID))
			require.Zero(t, count(c.ID))
			require.NoError(t, store.ClearAIDocuments(ctx))
			stats, err = store.AIIndexStats(ctx, "p1")
			require.NoError(t, err)
			require.Equal(t, model.AIIndexStats{}, stats)

			// A file that is not there has no row to hang vectors on.
			require.Error(t, store.PutAIDocument(ctx, &model.AIDocument{NodeID: a.ID, Profile: "p1", State: model.AIDocumentReady}, nil))
		})
	}
}
