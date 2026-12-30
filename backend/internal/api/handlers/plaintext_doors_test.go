package handlers_test

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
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
		"kasa/yeni/geri.md": sealedtest.File("one", 40),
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
	assert.Equal(t, sealedtest.File("one", 40), string(got), "whole, the bytes looked at included")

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
		{"kasa/" + long + ".fxl", sealedtest.File("one", 40)},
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

	require.NoError(t, os.WriteFile(filepath.Join(f.depoRoot, "kasa", e2eKeyFile), []byte(key), 0o644))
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

// The folder may have been encrypted anew since the archive was made: with the
// old key file back, nothing in it would open again.
func TestPlaintextDoors_AnArchiveDoesNotReplaceAKeyFile(t *testing.T) {
	f := newE2eAIFixture(t)
	before, err := os.ReadFile(filepath.Join(f.depoRoot, "kasa", e2eKeyFile))
	require.NoError(t, err)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("kasa/" + e2eKeyFile)
	require.NoError(t, err)
	_, _ = w.Write([]byte(`{"v":2,"salt":"YmFza2E="}`))
	require.NoError(t, zw.Close())
	require.NoError(t, os.WriteFile(filepath.Join(f.depoRoot, "eski.zip"), buf.Bytes(), 0o644))
	code, body, raw := f.rest(t, http.MethodPost, "/api/files/archive/extract", map[string]any{"path": "depo://eski.zip", "dest": "depo://"})
	require.Equal(t, http.StatusOK, code, raw)
	after, err := os.ReadFile(filepath.Join(f.depoRoot, "kasa", e2eKeyFile))
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
	list, _ := body["skipped"].([]any)
	require.Len(t, list, 1, raw)
	assert.Equal(t, "kasa/"+e2eKeyFile, list[0].(map[string]any)["name"])
}

// An upload is looked at too: what a client did not encrypt does not land in an
// encrypted folder.
func TestPlaintextDoors_WhatAClientUploads(t *testing.T) {
	f := newStagedFixture(t)
	sealed := sealedtest.File("one", 40)
	upload := func(dir string, parts ...hnxPart) (int, map[string]any) {
		t.Helper()
		return f.hnxMultipart(t, dir, parts)
	}
	refused := func(code int, out map[string]any) {
		t.Helper()
		assert.Equal(t, http.StatusConflict, code, "%v", out)
		assert.Equal(t, "upload_not_encrypted", out["error"], "%v", out)
		assert.Equal(t, "E2E_PLAINTEXT_REFUSED", out["code"], "%v", out)
	}
	onDisk := func(rel string) bool {
		_, err := os.Stat(filepath.Join(f.rootDir, filepath.FromSlash(rel)))
		return err == nil
	}

	f.stagedAt(t, "Kasa", "eski.txt", []byte("from before"), false)
	code, out := upload("Kasa", hnxPart{filename: e2eKeyFile, content: aKeyFile})
	require.Equal(t, http.StatusOK, code, "the key file makes the folder: %v", out)
	code, out = upload("Kasa", hnxPart{filename: "a.txt", content: sealed})
	require.Equal(t, http.StatusOK, code, "%v", out)

	// One of a batch: none of it is written, and no folder is made for it.
	refused(upload("Kasa/yeni", hnxPart{filename: "b.txt", content: sealed}, hnxPart{filename: "c.txt", content: "readable"}))
	assert.False(t, onDisk("Kasa/yeni"))
	for _, short := range []string{"", "filex"} {
		refused(upload("Kasa", hnxPart{filename: "kisa.txt", content: short}))
	}
	assert.False(t, onDisk("Kasa/kisa.txt"))

	// What belongs there as it is.
	code, out = upload("Kasa", hnxPart{filename: "tek.fxe", content: sealedtest.Fxe("tek", 30)})
	assert.Equal(t, http.StatusOK, code, "%v", out)
	code, out = upload("Kasa", hnxPart{filename: strings.Repeat("q", 40) + ".fxl.name", content: "the whole encrypted name"})
	assert.Equal(t, http.StatusOK, code, "%v", out)
	code, out = upload("Acik", hnxPart{filename: "c.txt", content: "readable"})
	assert.Equal(t, http.StatusOK, code, "an ordinary folder: %v", out)

	// In parts, and by the text editor.
	body := []byte("readable")
	size := int64(len(body))
	code, begun := f.begin(t, map[string]any{"path": "main://Kasa", "name": "parca.txt", "size": size})
	require.Equal(t, http.StatusOK, code, "%v", begun)
	id := begun["id"].(string)
	code, out = f.putChunk(t, id, 0, size, size, body)
	require.Equal(t, http.StatusOK, code, "%v", out)
	refused(f.commit(t, id))
	assert.False(t, onDisk("Kasa/parca.txt"))
	assert.Equal(t, http.StatusConflict, f.saveText(t, "main://Kasa/eski.txt", "readable"))
	assert.Equal(t, "from before", f.fileText(t, "Kasa/eski.txt"))
}

// laterEncrypted is a storage on which Kasa has a key file from the second look.
type laterEncrypted struct {
	*local.Driver
	looks *atomic.Int32
}

func (d laterEncrypted) Stat(ctx context.Context, p string) (storage.Object, error) {
	if strings.Trim(p, "/") == "Kasa/"+e2eKeyFile && d.looks.Add(1) > 1 {
		return storage.Object{Path: p, Name: e2eKeyFile, Kind: storage.KindFile, Size: 1}, nil
	}
	return d.Driver.Stat(ctx, p)
}

// An upload waits its turn in the queue; the folder is looked at again then.
func TestPlaintextDoors_AFolderEncryptedWhileAnUploadWaited(t *testing.T) {
	var looks atomic.Int32
	f := stagedFixtureOver(t, func(d *local.Driver) storage.Driver { return laterEncrypted{d, &looks} })
	body := []byte("readable")
	size := int64(len(body))
	code, begun := f.begin(t, map[string]any{"path": "main://Kasa", "name": "a.txt", "size": size})
	require.Equal(t, http.StatusOK, code, "%v", begun)
	id := begun["id"].(string)
	code, out := f.putChunk(t, id, 0, size, size, body)
	require.Equal(t, http.StatusOK, code, "%v", out)
	code, out = f.commit(t, id)
	require.Equal(t, http.StatusAccepted, code, "%v", out)
	op := num(out["op_id"])
	assert.Equal(t, "failed", f.waitForOp(t, op))
	_, raw, _ := f.hnxDo(t, http.MethodGet, fmt.Sprintf("/api/files/ops/%d", op), nil, "")
	assert.Contains(t, string(raw), "upload_not_encrypted")
	assert.NoFileExists(t, filepath.Join(f.rootDir, "Kasa", "a.txt"))

	// In one request: looked at before the first file and before each write.
	looks.Store(0)
	code, out = f.hnxMultipart(t, "Kasa", []hnxPart{{filename: "b.txt", content: "readable"}})
	assert.Equal(t, http.StatusConflict, code, "%v", out)
	assert.NoFileExists(t, filepath.Join(f.rootDir, "Kasa", "b.txt"))
	// And what a file request hands over.
	m := handlers.NewManager(f.store, f.deps.StorageResolver)
	_, err := m.IngestFile(context.Background(), f.storage, "Kasa", "c.txt", strings.NewReader("readable"), 8)
	assert.Error(t, err)
	assert.NoFileExists(t, filepath.Join(f.rootDir, "Kasa", "c.txt"))
}
