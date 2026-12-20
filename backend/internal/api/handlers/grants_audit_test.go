package handlers_test

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// GitHub #191, task #519: the explorer's Permissions panel writes the audit
// row its AI twin (ai.file.grant_set) writes - the item as a "node" with its
// id and path, the storage, who and which level - for a grant, a level
// changed and a grant taken away. Before, it wrote nothing at all.
func TestGrants_TheExplorerPanelWritesTheAITwinsRow(t *testing.T) {
	f := newDoorFix(t)
	admin := testutil.NewAPIToken(t, f.Store, f.AdminID, "read,write,delete,mcp")
	f.put(t, admin, "rbac://proje/plan.txt", "plan")

	before := len(mcpAuditRows(t, f.Store))
	tl := f.tool(t, admin, "file_permission_set", map[string]any{"path": "rbac://proje", "user_id": f.MemberID, "level": "viewer"})
	require.False(t, tl.IsError, tl.Text)
	rows := newRows(t, f.Store, before)
	require.Len(t, rows, 1)
	twin := rows[0]
	require.Equal(t, "ai.file.grant_set", twin.Action)

	before = len(mcpAuditRows(t, f.Store))
	code, res := f.rest(t, admin, http.MethodPost, "/api/files/permissions", map[string]any{"path": "rbac://proje", "user_id": f.Member2, "level": "editor"})
	require.Equal(t, http.StatusOK, code, "%v", res)
	gid := int64(res["id"].(float64))
	rows = newRows(t, f.Store, before)
	require.Len(t, rows, 1, "one row for one grant")
	got := rows[0]
	assert.Equal(t, "file.grant_set", got.Action)
	assert.Equal(t, twin.TargetType, got.TargetType, "the twin's kind of target")
	assert.Equal(t, "node", got.TargetType)
	assert.NotEmpty(t, got.TargetID, "the folder's catalogue id")
	assert.Equal(t, twin.TargetID, got.TargetID, "the same folder")
	assert.Equal(t, twin.Metadata["target_name"], got.Metadata["target_name"])
	assert.NotEmpty(t, got.Metadata["target_name"])
	assert.Equal(t, float64(f.Rbac.ID), got.Metadata["storage_id"])
	assert.Equal(t, float64(f.Member2), got.Metadata["user_id"])
	assert.Equal(t, "editor", got.Metadata["level"])
	assert.Equal(t, float64(gid), got.Metadata["grant_id"])
	assert.ElementsMatch(t, detailKeys(twin), detailKeys(got), "the twin's fields")

	// A level changed is a grant set again, with the new level.
	before = len(mcpAuditRows(t, f.Store))
	code, res = f.rest(t, admin, http.MethodPatch, "/api/files/permissions/"+strconv.FormatInt(gid, 10), map[string]any{"level": "viewer"})
	require.Equal(t, http.StatusOK, code, "%v", res)
	rows = newRows(t, f.Store, before)
	require.Len(t, rows, 1)
	assert.Equal(t, "file.grant_set", rows[0].Action)
	assert.Equal(t, twin.TargetID, rows[0].TargetID)
	assert.Equal(t, "viewer", rows[0].Metadata["level"])

	// A revoke names the grant, and the item in words.
	before = len(mcpAuditRows(t, f.Store))
	code, res = f.rest(t, admin, http.MethodDelete, "/api/files/permissions/"+strconv.FormatInt(gid, 10), nil)
	require.Equal(t, http.StatusOK, code, "%v", res)
	rows = newRows(t, f.Store, before)
	require.Len(t, rows, 1)
	assert.Equal(t, "file.grant_revoke", rows[0].Action)
	assert.Equal(t, "grant", rows[0].TargetType)
	assert.Equal(t, strconv.FormatInt(gid, 10), rows[0].TargetID)
	assert.Equal(t, twin.Metadata["target_name"], rows[0].Metadata["target_name"])
	assert.Equal(t, float64(f.Member2), rows[0].Metadata["user_id"])

	// Asking who may open it writes nothing.
	before = len(mcpAuditRows(t, f.Store))
	code, _ = f.rest(t, admin, http.MethodGet, "/api/files/permissions?path=rbac://proje", nil)
	require.Equal(t, http.StatusOK, code)
	assert.Empty(t, newRows(t, f.Store, before))
}

// detailKeys are a row's own fields, without the door's stamp (which token,
// through which door: the twin came in by MCP, the panel's request here by a
// key on the REST route).
func detailKeys(e *model.AuditEntry) []string {
	var out []string
	for k := range e.Metadata {
		switch k {
		case "token_id", "token_username", "via":
			continue
		}
		out = append(out, k)
	}
	return out
}
