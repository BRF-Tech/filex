package handlers_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/testutil"

	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/local"
)

func TestStorages_PublicAccessRoundTripsAndRejectsUnknownPolicy(t *testing.T) {
	srv, client, store := testutil.NewTestServer(t)
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)

	body, _ := json.Marshal(map[string]any{
		"name":          "lms-public",
		"driver":        "local",
		"config":        map[string]any{"path": filepath.Join(t.TempDir(), "files")},
		"public_access": "read",
		"rbac_enabled":  false,
	})
	resp, err := client.Post(srv.URL+"/api/admin/storages", "application/json", bytes.NewReader(body))
	require.NoError(t, err)
	defer resp.Body.Close()
	out := map[string]any{}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	require.Equal(t, http.StatusOK, resp.StatusCode, out)
	assert.Equal(t, "read", out["public_access"])

	bad, _ := json.Marshal(map[string]any{
		"name":          "lms-write",
		"driver":        "local",
		"config":        map[string]any{"path": filepath.Join(t.TempDir(), "files")},
		"public_access": "write",
		"rbac_enabled":  false,
	})
	resp2, err := client.Post(srv.URL+"/api/admin/storages", "application/json", bytes.NewReader(bad))
	require.NoError(t, err)
	defer resp2.Body.Close()
	out2 := map[string]any{}
	require.NoError(t, json.NewDecoder(resp2.Body).Decode(&out2))
	assert.Equal(t, http.StatusBadRequest, resp2.StatusCode)
	assert.Contains(t, out2["error"], "public_access")
}
