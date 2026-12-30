package handlers

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// checkProtocolVersions refuses a value of the "keep versions of files
// overwritten over SFTP, FTPS and NFS" switch that is not true or false
// (storage.ProtocolVersionsKey).
func checkProtocolVersions(st *model.Storage) error {
	cfg := map[string]any{}
	if len(st.ConfigJSON) > 0 {
		if err := json.Unmarshal(st.ConfigJSON, &cfg); err != nil {
			return err
		}
	}
	return storage.ValidateProtocolVersions(cfg)
}

// auditProtocolVersions records the switch before and after on the storage's
// own audit row, when the save changed it.
func auditProtocolVersions(ctx context.Context, before bool, st *model.Storage) {
	after := storage.ProtocolVersionsIn(st.ConfigJSON)
	if after == before {
		return
	}
	word := func(on bool) string {
		if on {
			return "on"
		}
		return "off"
	}
	auth.SetAuditTarget(ctx, strconv.FormatInt(st.ID, 10), st.Name)
	auth.AddAuditDetail(ctx, storage.ProtocolVersionsKey, map[string]string{"before": word(before), "after": word(after)})
}
