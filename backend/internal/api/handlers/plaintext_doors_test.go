package handlers_test

import (
	"archive/zip"
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What the server writes itself never lands in plaintext in an encrypted
// folder, through the explorer's doors as through the agent's: a new document,
// a draft, a packed archive, the members of an unpacked one.
func TestPlaintextDoors_NewDocumentAndArchive(t *testing.T) {
	f := newE2eAIFixture(t)
	for name, c := range map[string]struct {
		url  string
		body map[string]any
		file string
	}{
		"new document": {"/api/files/manager?action=newfile", map[string]any{"path": "depo://kasa", "name": "yeni", "type": "txt"}, "kasa/yeni.txt"},
		"below it":     {"/api/files/manager?action=newfile", map[string]any{"path": "depo://kasa/alt", "name": "yeni", "type": "txt"}, "kasa/alt/yeni.txt"},
		"archive":      {"/api/files/archive/create", map[string]any{"sources": []string{"depo://docs/a.txt"}, "dest": "depo://kasa/a.zip", "format": "zip"}, "kasa/a.zip"},
	} {
		code, body, raw := f.rest(t, http.MethodPost, c.url, c.body)
		assert.Equal(t, http.StatusConflict, code, "%s: %s", name, raw)
		assert.Equal(t, "E2E_PLAINTEXT_REFUSED", body["code"], "%s: %s", name, raw)
		assert.NotEmpty(t, body["message"], "%s: %s", name, raw)
		assert.False(t, f.onDisk(c.file), name)
	}
	code, _, raw := f.rest(t, http.MethodPost, "/api/files/manager?action=newfile", map[string]any{"path": "depo://docs", "name": "yeni", "type": "txt"})
	require.Equal(t, http.StatusOK, code, raw)
	assert.True(t, f.onDisk("docs/yeni.txt"), "an ordinary folder takes it as before")
}

func TestPlaintextDoors_ArchiveMembersByWhereTheyLand(t *testing.T) {
	f := newE2eAIFixture(t)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	_, err := zw.Create("kasa/klasor/")
	require.NoError(t, err)
	for name, body := range map[string]string{
		"serbest.txt":       "duz metin",
		"kasa/sizan.txt":    "duz metin",
		"kasa/kisa.txt":     "x",
		"kasa/yeni/geri.md": "filexe2e\x01ciphertext",
	} {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, _ = w.Write([]byte(body))
	}
	require.NoError(t, zw.Close())
	require.NoError(t, os.WriteFile(filepath.Join(f.depoRoot, "karisik.zip"), buf.Bytes(), 0o644))

	code, body, raw := f.rest(t, http.MethodPost, "/api/files/archive/extract", map[string]any{"path": "depo://karisik.zip", "dest": "depo://"})
	require.Equal(t, http.StatusOK, code, raw)
	assert.True(t, f.onDisk("serbest.txt"), "the rest of the archive is extracted")
	assert.False(t, f.onDisk("kasa/sizan.txt"), "the member that would land in kasa/")
	assert.False(t, f.onDisk("kasa/kisa.txt"), "a member shorter than the magic")
	assert.True(t, f.onDisk("kasa/klasor"), "names are readable in this folder, so an empty one is made")
	got, err := os.ReadFile(filepath.Join(f.depoRoot, "kasa", "yeni", "geri.md"))
	require.NoError(t, err, "ciphertext goes back where it came from: %s", raw)
	assert.Equal(t, "filexe2e\x01ciphertext", string(got), "whole, the bytes looked at included")

	skipped := map[string]any{}
	list, _ := body["skipped"].([]any)
	for _, one := range list {
		m, _ := one.(map[string]any)
		skipped[m["name"].(string)] = m["reason"]
	}
	assert.Equal(t, map[string]any{"kasa/sizan.txt": "encrypted_folder", "kasa/kisa.txt": "encrypted_folder"}, skipped, raw)
}

// Encrypted folders do not nest: a key file that would make one inside another
// is left out with what is said of the rest.
func TestPlaintextDoors_AKeyFileUnderAnotherEncryptedFolder(t *testing.T) {
	f := newE2eAIFixture(t)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range []string{"kasa/ic/.filex-e2e.json", "yeni/.filex-e2e.json"} {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, _ = w.Write([]byte(`{"v":2,"salt":"YmFza2E="}`))
	}
	require.NoError(t, zw.Close())
	require.NoError(t, os.WriteFile(filepath.Join(f.depoRoot, "ic.zip"), buf.Bytes(), 0o644))
	code, body, raw := f.rest(t, http.MethodPost, "/api/files/archive/extract", map[string]any{"path": "depo://ic.zip", "dest": "depo://"})
	require.Equal(t, http.StatusOK, code, raw)
	assert.False(t, f.onDisk("kasa/ic/.filex-e2e.json"), raw)
	assert.True(t, f.onDisk("yeni/.filex-e2e.json"), "one of its own is made as before: %s", raw)
	list, _ := body["skipped"].([]any)
	require.Len(t, list, 1, raw)
	assert.Equal(t, "kasa/ic/.filex-e2e.json", list[0].(map[string]any)["name"])
}

// An archive of an encrypted folder holds files that are readable by design:
// the key file and the ones that keep a long encrypted name. It unpacks whole,
// to a new place and over the folder it was made of.
func TestPlaintextDoors_AnArchiveOfAnEncryptedFolderUnpacksWhole(t *testing.T) {
	f := newE2eAIFixture(t)
	key := `{"v":3,"req":["names"],"names":{"slots":[]},"salt":"c2FsdA=="}`
	long := strings.Repeat("Ab3_", 10) + "xyz"
	short := strings.Repeat("q", 30)
	members := []struct{ name, body string }{
		{"kasa/.filex-e2e.json", key},
		{"kasa/" + short + "/", ""},
		{"kasa/" + long + ".fxl.name", "the whole encrypted name"},
		{"kasa/" + long + ".fxl", "filexe2e\x01ciphertext"},
		{"kasa/readable/", ""},
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, m := range members {
		w, err := zw.Create(m.name)
		require.NoError(t, err)
		_, _ = w.Write([]byte(m.body))
	}
	require.NoError(t, zw.Close())
	require.NoError(t, os.WriteFile(filepath.Join(f.depoRoot, "kasa.zip"), buf.Bytes(), 0o644))

	for _, dest := range []string{"docs/geri", ""} {
		code, body, raw := f.rest(t, http.MethodPost, "/api/files/archive/extract", map[string]any{"path": "depo://kasa.zip", "dest": "depo://" + dest})
		require.Equal(t, http.StatusOK, code, raw)
		for _, m := range members[:4] {
			rel := filepath.Join(f.depoRoot, filepath.FromSlash(dest), filepath.FromSlash(m.name))
			if strings.HasSuffix(m.name, "/") {
				assert.DirExists(t, rel, raw)
				continue
			}
			got, err := os.ReadFile(rel)
			if assert.NoError(t, err, "%s: %s", m.name, raw) {
				assert.Equal(t, m.body, string(got), m.name)
			}
		}
		assert.NoDirExists(t, filepath.Join(f.depoRoot, filepath.FromSlash(dest), "kasa", "readable"), raw)
		list, _ := body["skipped"].([]any)
		assert.Len(t, list, 1, "the folder with a readable name is said: %s", raw)
	}
}
