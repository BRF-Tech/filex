package handlers

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/realtime"
	"github.com/brf-tech/filex/backend/internal/staging"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// errBytesLanded is a transfer that failed after its bytes were written: only
// the file's row is behind.
var errBytesLanded = errors.New("the bytes are on the storage")

// markFailed marks the file of an upload that was not stored, and tells whoever
// has its folder open. The mark says that the storage does not have the file:
// while another upload to the path is on its way, that one says how it ended,
// and a file that was saved directly while this upload waited is there.
//
// ⚠ Marked first, looked at after: a save that lands in between finds the mark
// and takes it off (db.RecordWrite), one that landed before is found here.
func (h *StagedUpload) markFailed(ctx context.Context, row *model.StagedUpload, terr error) {
	if row.NodeID == nil {
		return
	}
	id := *row.NodeID
	if another, err := h.Store.OtherUploadCommitting(ctx, id, row.ID); err == nil && another {
		return
	}
	marked := h.moveState(ctx, row, model.TransferStateStaged, model.TransferStateFailed)
	if errors.Is(terr, errBytesLanded) {
		return
	}
	node, err := h.Store.GetNode(ctx, id)
	if err != nil || node == nil {
		return
	}
	if marked && h.savedDirectly(ctx, row, node) {
		h.moveState(ctx, row, model.TransferStateFailed, model.TransferStateStored)
	}
	if !marked && h.vouchedByMistake(ctx, row, node) {
		h.moveState(ctx, row, model.TransferStateStored, model.TransferStateFailed)
	}
}

// moveState changes the state of the upload's file if it still is from.
func (h *StagedUpload) moveState(ctx context.Context, row *model.StagedUpload, from, to string) bool {
	moved, err := h.Store.MoveNodeTransferState(ctx, *row.NodeID, from, to)
	if err != nil {
		slog.Warn("staged upload: transfer_state after a failed transfer",
			slog.Int64("node", *row.NodeID), slog.String("err", err.Error()))
	}
	if moved {
		emitFolderChange(row.StorageID, storageRelDir(normalizeDBPath(row.StorageKey)), realtime.ChangeEvent{Action: "upload"})
	}
	return moved
}

// savedDirectly is writtenSince for a transfer that is over.
func (h *StagedUpload) savedDirectly(ctx context.Context, row *model.StagedUpload, node *model.Node) bool {
	m, drv, ok := h.afterTransfer(row)
	if !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, afterTransferWait)
	defer cancel()
	return writtenSince(ctx, drv, row, node, m.CompositeETag())
}

// vouchedByMistake reports a file whose row says "stored" of this upload's
// bytes, which the storage does not have: the upload before it was marked
// stored just after this one had published its size and ETag.
func (h *StagedUpload) vouchedByMistake(ctx context.Context, row *model.StagedUpload, node *model.Node) bool {
	m, drv, ok := h.afterTransfer(row)
	if !ok || node.TransferState != model.TransferStateStored || node.Etag == "" || node.Etag != m.CompositeETag() {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, afterTransferWait)
	defer cancel()
	obj, err := drv.Stat(ctx, row.StorageKey)
	return err != nil || obj.Size != node.Size || obj.Etag != node.Etag
}

// afterTransferWait: the storage may be the reason the transfer failed, so it
// does not get long to answer.
const afterTransferWait = 30 * time.Second

func (h *StagedUpload) afterTransfer(row *model.StagedUpload) (*staging.Manifest, storage.Driver, bool) {
	m, err := h.Area.Manifest(row.ID)
	if err != nil {
		return nil, nil, false
	}
	drv, err := h.Manager.StorageResolver(row.StorageID)
	return m, drv, err == nil
}
