package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

// What a file's row says about its SHA-256 on every engine: the digest while
// it belongs to the content the row describes, "outdated" once that changed,
// "none" when there never was one.
func TestNodeDigestStateOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			st := createEngineStorage(t, store)
			mtime := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
			mk := func(ctx context.Context, p string, typ model.NodeType) *model.Node {
				n, err := store.CreateNode(ctx, &model.Node{StorageID: st.ID, Name: p[1:], Path: p,
					PathHash: pathkey.Hash(st.ID, p), StorageKey: p, Type: typ, Size: 4, BackendMtime: &mtime,
					TransferState: model.TransferStateStored})
				require.NoError(t, err)
				n, err = store.GetNode(ctx, n.ID)
				require.NoError(t, err)
				return n
			}
			is := func(id int64, sum, state string) {
				t.Helper()
				n, err := store.GetNode(ctx, id)
				require.NoError(t, err)
				require.Equal(t, sum, n.SHA256)
				require.Equal(t, state, n.SHA256State)
			}

			plain := mk(ctx, "/plain.bin", model.NodeTypeFile)
			is(plain.ID, "", model.DigestNone)
			is(mk(ctx, "/folder", model.NodeTypeDirectory).ID, "", "")
			require.NoError(t, store.UpdateNodeMeta(ctx, plain.ID, 5, "", "", mtime))
			is(plain.ID, "", model.DigestNone)

			// Recorded with the row, and only on the file it was computed for.
			wctx := db.WithWrittenDigest(ctx, "written.bin", 4, "aaaa")
			written := mk(wctx, "/written.bin", model.NodeTypeFile)
			is(written.ID, "aaaa", "")
			is(mk(wctx, "/beside.bin", model.NodeTypeFile).ID, "", model.DigestNone)

			// Other content does not keep it, and the row remembers there was one.
			require.NoError(t, store.UpdateNodeMeta(ctx, written.ID, 9, "", "", mtime.Add(time.Hour)))
			is(written.ID, "", model.DigestOutdated)
			require.NoError(t, store.UpdateNodeMeta(ctx, written.ID, 9, "", "", mtime.Add(2*time.Hour)))
			is(written.ID, "", model.DigestOutdated)

			// Read again, or written again, it has one.
			n, err := store.GetNode(ctx, written.ID)
			require.NoError(t, err)
			require.NoError(t, store.RecordNodeDigest(ctx, n, "bbbb"))
			is(written.ID, "bbbb", "")
			require.NoError(t, store.UpdateNodeMeta(db.WithNodeDigest(ctx, "cccc"), written.ID, 1, "", "e", mtime))
			is(written.ID, "cccc", "")
		})
	}
}
