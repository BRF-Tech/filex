package db

import (
	"context"

	"github.com/brf-tech/filex/backend/internal/model"
)

// MoveNodeTransferState sets a file's transfer_state only while it still says
// from, and reports whether it did. The condition is in the statement: a
// transfer that fails and a save of the same file write it at the same time.
func (s *TenantQuotaSQL) MoveNodeTransferState(ctx context.Context, nodeID int64, from, to string) (bool, error) {
	res, err := Conn(ctx, s.Pool).ExecContext(ctx, rebind(s.Placeholders,
		`UPDATE nodes SET transfer_state=?, updated_at=CURRENT_TIMESTAMP WHERE id=? AND transfer_state=?`), to, nodeID, from)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// OtherUploadCommitting reports whether an upload other than id is on its way
// to the storage for the same file.
func (s *TenantQuotaSQL) OtherUploadCommitting(ctx context.Context, nodeID int64, id string) (bool, error) {
	var n int
	err := Conn(ctx, s.Pool).QueryRowContext(ctx, rebind(s.Placeholders,
		`SELECT COUNT(*) FROM staged_uploads WHERE node_id=? AND id<>? AND state=?`), nodeID, id, model.StagedUploadCommitting).Scan(&n)
	return n > 0, err
}
