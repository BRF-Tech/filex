package db

import (
	"context"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
)

// RecordWrite is UpdateNodeMeta for bytes that were just written to the storage
// over n. A row that says "failed" says "stored" from here on: the bytes at its
// key are the file now, and while it went on saying "failed" every read came
// out of the upload that had failed. The row is asked, not n: an upload can
// have failed since n was read.
//
// A row that is "staged" is left alone: that upload is still to be written, and
// its transfer has the last word. Not for a row updated from what a scan found,
// which is no evidence that the failed upload was replaced.
func RecordWrite(ctx context.Context, s Store, n *model.Node, size int64, mime, etag string, mtime time.Time) error {
	if err := s.UpdateNodeMeta(ctx, n.ID, size, mime, etag, mtime); err != nil {
		return err
	}
	replaced, err := s.MoveNodeTransferState(ctx, n.ID, model.TransferStateFailed, model.TransferStateStored)
	if replaced {
		n.TransferState = model.TransferStateStored
	}
	return err
}
