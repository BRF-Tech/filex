package handlers_test

// The damaged file check on /api/admin/protection: off by default, saved and
// bounded like the page's other settings, and the files it found.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/filecheck"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

func TestProtectionFileCheck_SettingsAndFindings(t *testing.T) {
	t.Setenv("FILEX_CLAMAV", "0")
	srv, client, store := testutil.NewTestServer(t)
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)
	ctx := context.Background()
	get := func() map[string]any {
		status, body := doJSON(t, client, http.MethodGet, srv.URL+"/api/admin/protection", nil)
		require.Equal(t, http.StatusOK, status)
		fc, ok := body["file_check"].(map[string]any)
		require.True(t, ok, "%v", body)
		return fc
	}

	fc := get()
	assert.Equal(t, false, fc["enabled"], "off unless an administrator turns it on")
	assert.EqualValues(t, 10, fc["mb_per_second"])
	assert.EqualValues(t, 30, fc["every_days"])
	assert.Equal(t, false, fc["running"])
	assert.NotContains(t, fc, "started_at")
	assert.Equal(t, []any{}, fc["damaged"], "a list, never null")

	resp := patchProtection(t, client, srv.URL, map[string]any{
		"file_check_enabled": true, "file_check_mb_per_second": 25, "file_check_every_days": 7})
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.True(t, filecheck.EnabledSetting.Resolve(ctx, store))
	assert.Equal(t, 25, filecheck.RateSetting.Resolve(ctx, store))
	assert.Equal(t, 7, filecheck.EveryDaysSetting.Resolve(ctx, store))

	for field, v := range map[string]int{"file_check_mb_per_second": 0, "file_check_every_days": 366} {
		status, body := doJSON(t, client, http.MethodPatch, srv.URL+"/api/admin/protection", map[string]any{field: v})
		assert.Equal(t, http.StatusBadRequest, status, field)
		assert.Equal(t, field, body["field"])
		assert.NotEmpty(t, body["message"])
	}

	st, err := store.CreateStorage(ctx, &model.Storage{Name: "disk", Driver: "local", MountPath: "/disk",
		ConfigJSON: json.RawMessage(`{}`), Enabled: true})
	require.NoError(t, err)
	n, err := store.CreateNode(ctx, &model.Node{StorageID: st.ID, Name: "a.bin", Path: "/a.bin",
		PathHash: pathkey.Hash(st.ID, "/a.bin"), StorageKey: "/a.bin", Type: model.NodeTypeFile, Size: 4})
	require.NoError(t, err)
	require.NoError(t, store.UpdateNodeMeta(db.WithNodeDigest(ctx, "aaaa"), n.ID, 4, "", "etag", time.Now()))
	require.NoError(t, store.MarkFileDamaged(ctx, db.FileDamage{NodeID: n.ID, Expected: "aaaa", Found: "bbbb",
		Fingerprint: "etag", CheckedAt: 1_700_000_000}))
	assert.Equal(t, []any{}, get()["left_out"])
	require.NoError(t, store.UpsertSetting(ctx, filecheck.StateKey,
		fmt.Sprintf(`{"started_at":"2026-12-01T10:00:00Z","left":[%d,987654]}`, st.ID)))
	fc = get()
	assert.Equal(t, []any{"disk"}, fc["left_out"])
	assert.EqualValues(t, 1, fc["damaged_total"])
	list := fc["damaged"].([]any)
	require.Len(t, list, 1)
	row := list[0].(map[string]any)
	assert.Equal(t, "disk", row["storage"])
	assert.Equal(t, "/a.bin", row["path"])
	assert.Equal(t, "aaaa", row["expected"])
	assert.Equal(t, "bbbb", row["found"])
	assert.Equal(t, "2023-11-14T22:13:20Z", row["found_at"])
}
