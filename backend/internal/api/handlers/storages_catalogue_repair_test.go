package handlers_test

// Issue #383: a storage's catalogue repair (`config.catalogue_repair`,
// automatic | warn) travels in the storage's config map like its other scan
// settings - the storage form, REST and the admin MCP tools write the same
// key - and a value that is neither mode is refused where it is typed.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

func TestStorages_CatalogueRepair(t *testing.T) {
	ctx := context.Background()
	srv, client, store := testutil.NewTestServer(t)
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)
	root := t.TempDir()

	code, out := createStorage(t, srv.URL, "local", client, map[string]any{"path": root, storage.CatalogueRepairKey: "sometimes"})
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, fmt.Sprint(out["error"]), "catalogue_repair must be one of automatic, warn")

	code, out = createStorage(t, srv.URL, "local", client, map[string]any{"path": root, storage.CatalogueRepairKey: "warn"})
	require.Equal(t, http.StatusOK, code, out)
	id := int64(out["id"].(float64))
	st, err := store.GetStorage(ctx, id)
	require.NoError(t, err)
	cfg := map[string]any{}
	require.NoError(t, json.Unmarshal(st.ConfigJSON, &cfg))
	assert.Equal(t, "warn", cfg[storage.CatalogueRepairKey], "kept in the config, where the form and the tools read it back")
	assert.Equal(t, storage.CatalogueRepairWarn, storage.CatalogueRepairOf(cfg))
}
