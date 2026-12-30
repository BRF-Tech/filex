package writehook

import (
	"context"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// BeforeProtocolOverwrite is BeforeOverwrite for SFTP, FTPS and NFS, which
// keep what they replace only where the storage says so
// (storage.ProtocolVersionsKey).
//
// ⚠ Call it with the file's turn held (Turn), right before the write: what it
// keeps must be what that write replaces.
func BeforeProtocolOverwrite(ctx context.Context, st *model.Storage, rel string) error {
	if st == nil || !storage.ProtocolVersionsIn(st.ConfigJSON) {
		return nil
	}
	return BeforeOverwrite(ctx, st.ID, rel)
}
