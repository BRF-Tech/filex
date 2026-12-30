package handlers_test

// action=file: one file's row, with what its folder's listing says about
// encryption. The document page (/files/edit) asks it before it reads a byte.

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/testutil/plainmarktest"
)

func TestOneFile_SaysWhatItsFolderListingSays(t *testing.T) {
	r := newPlainRig(t)
	r.file(t, "rapor.docx", plainmarktest.Cipher)
	r.file(t, "other.docx", plainmarktest.Cipher)
	require.NoError(t, os.WriteFile(filepath.Join(r.rootA, "open.txt"), []byte("plain"), 0o644))

	ask := func(action, p string) map[string]any {
		rec := callList(t, r.mh, url.Values{"action": {action}, "path": {p}})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return decodeBody(t, rec)
	}
	one := ask("file", "alpha://kasa/rapor.docx")
	listed := ask("index", "alpha://kasa")
	require.Len(t, one["files"], 1)
	assert.Contains(t, listed["files"], one["files"].([]any)[0], "the row its folder lists")
	for _, k := range []string{"e2e_root", "perm", "read_only", "adapter"} {
		assert.Equal(t, listed[k], one[k], k)
	}
	assert.Equal(t, "alpha://kasa", one["e2e_root"])

	// Not catalogued: the storage is asked.
	plain := ask("file", "alpha://open.txt")
	require.Len(t, plain["files"], 1)
	assert.Equal(t, "open.txt", plain["files"].([]any)[0].(map[string]any)["basename"])
	assert.Nil(t, plain["e2e_root"])

	// Nothing there, a folder, filex's own key file: no row. The folder is
	// still named, so a page never takes the path for a plain file's.
	for _, p := range []string{"alpha://kasa/gone.docx", "alpha://kasa/.filex-e2e.json"} {
		got := ask("file", p)
		assert.Empty(t, got["files"], p)
		assert.Equal(t, "alpha://kasa", got["e2e_root"], p)
	}
	assert.Empty(t, ask("file", "alpha://kasa")["files"])
	rec := callList(t, r.mh, url.Values{"action": {"file"}, "path": {"alpha://"}})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

// A vault's tree is not on the storage: a path in it has no row, and the
// answer names the vault at any depth.
func TestOneFile_InAVault(t *testing.T) {
	f := newVaultFix(t, true)
	f.create(t, f.member, "Kasa")
	for _, p := range []string{"depo://Kasa/a.docx", "depo://Kasa/alt/b.docx"} {
		code, m := f.do(t, f.member, http.MethodGet, "/api/files/manager?action=file&path="+p, nil, nil)
		require.Equal(t, http.StatusOK, code, "%s: %v", p, m)
		assert.Empty(t, m["files"], p)
		assert.Equal(t, "depo://Kasa", m["e2e_vault_root"], p)
	}
}
