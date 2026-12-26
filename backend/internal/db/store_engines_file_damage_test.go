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

// The file check's store (migration 00158, db.FileDamageSQL), written once for
// every engine and so measured once for every engine.
func TestFileDamageOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			st := createEngineStorage(t, store)
			mk := func(p, state string, typ model.NodeType) *model.Node {
				n, err := store.CreateNode(ctx, &model.Node{StorageID: st.ID, Name: p[1:], Path: p,
					PathHash: pathkey.Hash(st.ID, p), StorageKey: p, Type: typ, Size: 4, TransferState: state})
				require.NoError(t, err)
				return n
			}
			a := mk("/a.bin", model.TransferStateStored, model.NodeTypeFile)
			mk("/folder", model.TransferStateStored, model.NodeTypeDirectory)
			mk("/coming.bin", model.TransferStateStaged, model.NodeTypeFile)
			gone := mk("/gone.bin", model.TransferStateStored, model.NodeTypeFile)
			require.NoError(t, store.SoftDeleteNode(ctx, gone.ID))
			b := mk("/b.bin", model.TransferStateStored, model.NodeTypeFile)

			ids, err := store.ListNodeIDsToCheck(ctx, 0, 100)
			require.NoError(t, err)
			require.Equal(t, []int64{a.ID, b.ID}, ids)
			ids, err = store.ListNodeIDsToCheck(ctx, a.ID, 1)
			require.NoError(t, err)
			require.Equal(t, []int64{b.ID}, ids)

			// The digest is recorded for the content read, once.
			mtime := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
			require.NoError(t, store.UpdateNodeMeta(ctx, a.ID, 4, "", "etag-1", mtime))
			read, err := store.GetNode(ctx, a.ID)
			require.NoError(t, err)
			require.NoError(t, store.RecordNodeDigest(ctx, read, "aaaa"))
			require.NoError(t, store.RecordNodeDigest(ctx, read, "bbbb"))
			now, err := store.GetNode(ctx, a.ID)
			require.NoError(t, err)
			require.Equal(t, "aaaa", now.SHA256, "a digest already there for this content stays")

			// A row that moved on while the file was read is left as it is.
			require.NoError(t, store.UpdateNodeMeta(ctx, a.ID, 4, "", "etag-2", mtime))
			require.NoError(t, store.RecordNodeDigest(ctx, read, "cccc"))
			now, err = store.GetNode(ctx, a.ID)
			require.NoError(t, err)
			require.Equal(t, "etag-2", now.Etag)
			require.Empty(t, now.SHA256)

			require.NoError(t, store.RecordNodeDigest(ctx, now, "dddd"))
			hit := db.FileDamage{NodeID: a.ID, Expected: "dddd", Found: "eeee", Fingerprint: now.ContentFingerprint(), CheckedAt: 100}
			require.NoError(t, store.MarkFileDamaged(ctx, hit))
			n, err := store.ClaimUntoldFileDamage(ctx)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			hit.CheckedAt = 200
			require.NoError(t, store.MarkFileDamaged(ctx, hit))
			n, err = store.ClaimUntoldFileDamage(ctx)
			require.NoError(t, err)
			require.Zero(t, n, "the same finding is told once")

			list, total, err := store.ListFileDamage(ctx, 10)
			require.NoError(t, err)
			require.Equal(t, 1, total)
			require.Len(t, list, 1)
			require.Equal(t, db.FileDamage{NodeID: a.ID, StorageID: st.ID, Path: "/a.bin", Name: "a.bin", Size: 4,
				Expected: "dddd", Found: "eeee", Fingerprint: now.ContentFingerprint(), FoundAt: 100, CheckedAt: 200}, list[0])
			require.NoError(t, store.ForgetSettledFileDamage(ctx))
			_, total, err = store.ListFileDamage(ctx, 10)
			require.NoError(t, err)
			require.Equal(t, 1, total, "a finding that still stands is kept")

			// Other content: off the list, and dropped.
			require.NoError(t, store.UpdateNodeMeta(ctx, a.ID, 5, "", "etag-3", mtime))
			_, total, err = store.ListFileDamage(ctx, 10)
			require.NoError(t, err)
			require.Zero(t, total)
			require.NoError(t, store.ForgetSettledFileDamage(ctx))
			var left int
			require.NoError(t, sqlDB.QueryRow(`SELECT COUNT(*) FROM file_damage`).Scan(&left))
			require.Zero(t, left)
		})
	}
}
