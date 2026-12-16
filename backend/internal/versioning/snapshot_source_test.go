package versioning_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/filebody"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/staging"
)

// A file whose new bytes are still in staging is snapshotted from staging,
// the source its size and ETag were read from, and its version gets the
// digest of exactly those bytes. Before, the copy resolved the source again by
// path; a row whose storage key is not its path is not found that way, so the
// copy took the storage's older bytes and the version carried the new
// bytes' digest.
func TestSnapshot_CopiesTheSourceItStated(t *testing.T) {
	ctx := context.Background()
	store, svc, stID, root := newGuardFixture(t)
	area := staging.New(t.TempDir())
	svc.AttachBody(filebody.New(store, area))

	// On the storage: the old bytes, under a key that is not the row's path.
	oldBytes, newBytes := []byte("the old bytes"), []byte("the new bytes, still in staging")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "k"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "k", "notes.txt"), oldBytes, 0o644))

	const uploadID = "aaaaaaaa-1111-2222-3333-444444444444"
	_, err := area.Create(uploadID, int64(len(newBytes)), 4096, "")
	require.NoError(t, err)
	m, err := area.WritePart(uploadID, 1, bytes.NewReader(newBytes), int64(len(newBytes)))
	require.NoError(t, err)

	n, err := store.CreateNode(ctx, &model.Node{
		StorageID: stID, Name: "notes.txt", Path: "/notes.txt",
		PathHash: pathkey.Hash(stID, "/notes.txt"), StorageKey: "k/notes.txt",
		Type: model.NodeTypeFile, Size: int64(len(newBytes)), Etag: m.CompositeETag(),
		TransferState: model.TransferStateStaged,
	})
	require.NoError(t, err)
	sum := sha256.Sum256(newBytes)
	digest := hex.EncodeToString(sum[:])
	require.NoError(t, store.UpdateNodeMeta(db.WithNodeDigest(ctx, digest), n.ID, int64(len(newBytes)), "", m.CompositeETag(), time.Now()))
	nodeID := n.ID
	require.NoError(t, store.CreateStagedUpload(ctx, &model.StagedUpload{
		ID: uploadID, StorageID: stID, StorageKey: "k/notes.txt",
		TotalSize: int64(len(newBytes)), ChunkSize: 4096, State: model.StagedUploadCommitting,
		NodeID: &nodeID, ExpiresAt: time.Now().Add(time.Hour),
	}))
	require.NoError(t, store.AttachStagedUploadTarget(ctx, uploadID, nodeID, 0))

	v, err := svc.Snapshot(ctx, n.ID)
	require.NoError(t, err)
	require.NotNil(t, v)
	got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(v.StorageKey)))
	require.NoError(t, err)
	require.Equal(t, string(newBytes), string(got), "the version holds the bytes the source was stated for")
	require.Equal(t, digest, v.SHA256)
}
