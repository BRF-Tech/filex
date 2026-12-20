package handlers_test

// The audit row of a version restore names the file it rolled back
// (GitHub #191).
//
// Red on the unfixed build: `version.restore` was written with target_type
// "version", an empty target_id and null metadata - the node and the version
// are in the request body, which the audit middleware never reads - so the
// log could not say which file had been restored. The AI surface's rows
// (`ai.file.version_restore`, `ai.file.version_snapshot`) were written by the
// same handler and had the same empty target.

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// auditRowsOf waits until the audit log holds at least `want` rows of
// `action` (the middleware writes a row as its request ends) and returns
// them, newest first.
func auditRowsOf(t *testing.T, store db.Store, action string, want int) []*model.AuditEntry {
	t.Helper()
	var out []*model.AuditEntry
	require.Eventually(t, func() bool {
		rows, _, err := store.ListAuditFiltered(context.Background(), nil, action, nil, nil, 50, 0)
		if err != nil || len(rows) < want {
			return false
		}
		out = out[:0]
		for _, r := range rows {
			if r != nil && r.Entry != nil {
				out = append(out, r.Entry)
			}
		}
		return len(out) >= want
	}, 5*time.Second, 25*time.Millisecond, "fewer than %d %q rows in the audit log", want, action)
	return out
}

// requireNamesFile checks a version row names the file, the storage and the
// version.
func requireNamesFile(t *testing.T, row *model.AuditEntry, nodeID, storageID int64, path string, versionID int64) {
	t.Helper()
	require.Equal(t, "node", row.TargetType, "the row is about the file: %+v", row)
	require.Equal(t, strconv.FormatInt(nodeID, 10), row.TargetID, "the file's id: %+v", row)
	require.NotNil(t, row.Metadata, "metadata must not be null: %+v", row)
	require.Equal(t, path, row.Metadata["target_name"], "the file's path: %+v", row.Metadata)
	require.EqualValues(t, storageID, row.Metadata["storage_id"], "the storage: %+v", row.Metadata)
	require.EqualValues(t, versionID, row.Metadata["version_id"], "the version: %+v", row.Metadata)
}

func TestVersions_RestoreAuditRowNamesTheFile(t *testing.T) {
	f := newVZFixture(t)
	user := f.asRole(t, model.RoleUser, "editor@test.local")

	status, body := doJSON(t, user, http.MethodPost,
		f.srv.URL+"/api/files/versions/restore",
		map[string]any{"node_id": f.node.ID, "version_id": f.version})
	require.Equal(t, http.StatusOK, status, "%v", body)

	rows := auditRowsOf(t, f.store, "version.restore", 1)
	require.Len(t, rows, 1, "one row per restore")
	requireNamesFile(t, rows[0], f.node.ID, f.storage.ID, f.node.Path, f.version)
	require.NotNil(t, rows[0].UserID, "who restored it")

	// The Audit page says it in words: the file, by its path.
	admin := f.asRole(t, model.RoleAdmin, "auditor@test.local")
	status, body = doJSON(t, admin, http.MethodGet,
		f.srv.URL+"/api/admin/audit?action=version.restore&lang=en", nil)
	require.Equal(t, http.StatusOK, status, "%v", body)
	entries, _ := body["entries"].([]any)
	require.Len(t, entries, 1, "%v", body)
	label, _ := entries[0].(map[string]any)["target_label"].(string)
	require.True(t, strings.Contains(label, f.node.Path), "target_label names the file: %q", label)
}

func TestAIDoors_VersionRowsNameTheFile(t *testing.T) {
	f := newDoorFix(t)
	ctx := context.Background()
	const rel = "docs/rapor.txt"
	f.put(t, f.Tok, "main://"+rel, "birinci")
	n, err := f.Store.GetNodeByPath(ctx, f.Main.ID, mutTestPathHash(f.Main.ID, rel))
	require.NoError(t, err)
	require.NotNil(t, n)

	// file_snapshot through REST: the row names the file and the version it
	// made.
	code, out := f.rest(t, f.Tok, http.MethodPost, "/api/ai/versions/snapshot", map[string]any{"path": "main://" + rel})
	require.Equal(t, http.StatusOK, code, "%v", out)
	versions, err := f.Store.ListNodeVersions(ctx, n.ID)
	require.NoError(t, err)
	require.NotEmpty(t, versions)
	sort.Slice(versions, func(i, j int) bool { return versions[i].ID < versions[j].ID })
	snapID := versions[len(versions)-1].ID
	snap := auditRowsOf(t, f.Store, "ai.file.version_snapshot", 1)
	requireNamesFile(t, snap[0], n.ID, f.Main.ID, n.Path, snapID)

	f.put(t, f.Tok, "main://"+rel, "ikinci")

	// file_version_restore through REST, then through the MCP tool: each
	// writes its REST route's row, and both name the file.
	code, out = f.rest(t, f.Tok, http.MethodPost, "/api/ai/versions/restore",
		map[string]any{"path": "main://" + rel, "version_id": snapID})
	require.Equal(t, http.StatusOK, code, "%v", out)
	rows := auditRowsOf(t, f.Store, "ai.file.version_restore", 1)
	requireNamesFile(t, rows[0], n.ID, f.Main.ID, n.Path, snapID)

	tl := f.tool(t, f.Tok, "file_version_restore", map[string]any{"path": "main://" + rel, "version_id": snapID})
	require.False(t, tl.IsError, tl.Text)
	rows = auditRowsOf(t, f.Store, "ai.file.version_restore", 2)
	for _, r := range rows {
		requireNamesFile(t, r, n.ID, f.Main.ID, n.Path, snapID)
	}
}
