package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The explorer asks this listing whether what it uploads is encrypted first.
// A folder the catalogue has not reached is answered from the storage, and is
// a plain folder like any other: only a lookup that FAILED is "not known".
func TestE2eListing_AFolderTheCatalogueHasNotReached(t *testing.T) {
	f := newVerbFixture(t)
	for rel, body := range map[string]string{
		"yeni/alt/a.txt":            "a",
		"bos/.keep/x":               "x",
		"gizli/.filex-e2e.json":     `{"v":2,"salt":"c2FsdA=="}`,
		"gizli/alt/derin/kapali.md": "filexe2e\x01sealed",
	} {
		p := filepath.Join(f.depoRoot, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
	}
	st, err := f.store.GetStorage(context.Background(), f.depo.ID)
	require.NoError(t, err)
	st.ReadOnly = true
	index := func(p string) map[string]any {
		t.Helper()
		code, raw := f.call(t, nil, issueToken(t, f.store, f.memberID, "read", nil), http.MethodGet, "/api/files/manager?action=index&path="+url.QueryEscape(p), "")
		require.Equal(t, http.StatusOK, code, "%s: %s", p, raw)
		var out map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &out))
		return out
	}
	for _, p := range []string{"depo://", "depo://yeni", "depo://yeni/alt", "depo://bos"} {
		got := index(p)
		assert.NotContains(t, got, "e2e_unknown", p)
		assert.NotContains(t, got, "e2e_root", p)
	}
	for _, p := range []string{"depo://gizli", "depo://gizli/alt", "depo://gizli/alt/derin"} {
		assert.Equal(t, "depo://gizli", index(p)["e2e_root"], p)
	}
	require.NoError(t, f.store.UpdateStorage(context.Background(), st))
	for _, p := range []string{"depo://", "depo://yeni"} {
		got := index(p)
		assert.NotContains(t, got, "e2e_unknown", "read-only: %s", p)
		assert.NotContains(t, got, "e2e_root", "read-only: %s", p)
	}
}
