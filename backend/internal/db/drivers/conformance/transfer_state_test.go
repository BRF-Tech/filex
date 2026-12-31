package conformance_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

// A file's transfer_state is moved on what the row says now, on every engine.
func TestTransferState_MovesOnlyFromWhatTheRowSays(t *testing.T) {
	each(t, transferStateMoves)
}

func transferStateMoves(t *testing.T, _ *sql.DB, store db.Store, _ string) {
	ctx := context.Background()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	st, err := store.CreateStorage(ctx, &model.Storage{Name: "transfer-state-" + suffix, Driver: "local", MountPath: "/t", Enabled: true, ConfigJSON: []byte(`{}`)})
	require.NoError(t, err)
	n, err := store.CreateNode(ctx, &model.Node{StorageID: st.ID, Name: "a.txt", Path: "/a.txt", PathHash: pathkey.Hash(st.ID, "/a.txt"), Type: model.NodeTypeFile})
	require.NoError(t, err)
	state := func() string {
		cur, err := store.GetNode(ctx, n.ID)
		require.NoError(t, err)
		return cur.TransferState
	}

	require.NoError(t, store.SetNodeTransferState(ctx, n.ID, model.TransferStateStaged))
	moved, err := store.MoveNodeTransferState(ctx, n.ID, model.TransferStateFailed, model.TransferStateStored)
	require.NoError(t, err)
	require.False(t, moved)
	require.Equal(t, model.TransferStateStaged, state())

	// A save that read the row before the upload failed. Break: let RecordWrite
	// go by the row it was handed.
	read, err := store.GetNode(ctx, n.ID)
	require.NoError(t, err)
	require.NoError(t, db.RecordWrite(ctx, store, read, 3, "text/plain", "e1", time.Now()))
	require.Equal(t, model.TransferStateStaged, state(), "an upload on its way has the last word")
	moved, err = store.MoveNodeTransferState(ctx, n.ID, model.TransferStateStaged, model.TransferStateFailed)
	require.NoError(t, err)
	require.True(t, moved)
	require.NoError(t, db.RecordWrite(ctx, store, read, 4, "text/plain", "e2", time.Now()))
	require.Equal(t, model.TransferStateStored, state())

	// Whose upload is on its way.
	one, two := "one-"+suffix, "two-"+suffix
	for _, id := range []string{one, two} {
		require.NoError(t, store.CreateStagedUpload(ctx, &model.StagedUpload{ID: id, StorageID: st.ID, StorageKey: "a.txt",
			TotalSize: 1, ChunkSize: 1, State: model.StagedUploadCommitting, ExpiresAt: time.Now().Add(time.Hour)}))
		require.NoError(t, store.AttachStagedUploadTarget(ctx, id, n.ID, 0))
	}
	other := func(id string) bool {
		yes, err := store.OtherUploadCommitting(ctx, n.ID, id)
		require.NoError(t, err)
		return yes
	}
	require.True(t, other(one))
	require.NoError(t, store.UpdateStagedUploadState(ctx, one, model.StagedUploadFailed, ""))
	require.False(t, other(two), "a failed upload is not on its way")
	require.True(t, other(one))
}
