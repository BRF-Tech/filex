package handlers_test

// POST /api/files/e2e/purge-original (e2e_original.go): "Delete the original
// for good" does not wait for the protection period, and is no way around it
// for anything that was not encrypted.

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
	"github.com/brf-tech/filex/backend/internal/trash"
)

var originalText = strings.Repeat("the second text, in the clear. ", 60)

func withVersionsAndTrash(d *api.Deps) {
	withVersions(d)
	d.Trash = trash.New(d.Store, d.StorageResolver, d.Quota)
}

// original is a file with one earlier version, put in the trash after `fxe`
// was stored beside it ("" for none).
func (f *stagedFixture) original(t *testing.T, fxe string) *model.Node {
	t.Helper()
	f.stagedAt(t, "Belge", "a.txt", []byte("the first text"), false)
	f.stagedAt(t, "Belge", "a.txt", []byte(originalText), false)
	n := f.rowAt(t, "Belge/a.txt")
	require.Len(t, versionsOf(t, f, "Belge/a.txt"), 1)
	if fxe != "" {
		f.stagedAt(t, "Belge", "a.txt.fxe", []byte(fxe), false)
	}
	f.trashOriginal(t)
	return n
}

func (f *stagedFixture) trashOriginal(t *testing.T) {
	t.Helper()
	code, out := f.hnxMutate(t, "delete", map[string]any{
		"path": "main://Belge", "items": []map[string]string{{"path": "main://Belge/a.txt", "type": "file"}},
	})
	require.Equal(t, http.StatusOK, code, "%v", out)
}

func (f *stagedFixture) purgeOriginal(t *testing.T, id int64) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"path": "main://Belge/a.txt", "node_id": id, "encrypted": "main://Belge/a.txt.fxe"})
	code, raw, _ := f.hnxDo(t, http.MethodPost, "/api/files/e2e/purge-original", strings.NewReader(string(b)), "application/json")
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return code, out
}

func (f *stagedFixture) stillThere(t *testing.T, id int64) {
	t.Helper()
	n, err := f.store.GetNode(context.Background(), id)
	require.NoError(t, err)
	require.NotNil(t, n.DeletedAt, "in the trash")
	vs, err := f.store.ListNodeVersions(context.Background(), id)
	require.NoError(t, err)
	require.Len(t, vs, 1)
}

// plaintextLeft is every file under the storage that still has the original's text.
func (f *stagedFixture) plaintextLeft(t *testing.T) (left []string) {
	t.Helper()
	require.NoError(t, filepath.WalkDir(f.rootDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if strings.Contains(string(b), "text") && !strings.HasSuffix(p, ".fxe") {
			left = append(left, p)
		}
		return err
	}))
	return left
}

func TestE2EPurgeOriginal_TheOwnersOriginalGoesDuringTheProtectionPeriod(t *testing.T) {
	f := newStagedFixtureWith(t, withVersionsAndTrash)
	ed := f.asEditor(t)
	n := ed.original(t, sealedtest.Fxe("a", len(originalText)))
	require.NotEmpty(t, f.plaintextLeft(t))

	code, out := ed.purgeOriginal(t, n.ID)
	require.Equal(t, http.StatusOK, code, "%v", out)
	require.EqualValues(t, 1, out["versions_deleted"])
	require.EqualValues(t, 1, out["trash_purged"])
	require.Empty(t, f.plaintextLeft(t))
	kept, err := f.store.ListKeptVersionsAt(context.Background(), f.storage.ID, pathkey.Hash(f.storage.ID, "Belge/a.txt"))
	require.NoError(t, err)
	require.Empty(t, kept)

	rows, _, err := f.store.ListAuditFiltered(context.Background(), nil, "e2e.original_purged", nil, nil, 10, 0)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "Belge/a.txt", rows[0].Entry.Metadata["path"])
	require.Equal(t, "Belge/a.txt.fxe", rows[0].Entry.Metadata["encrypted"])
}

func TestE2EPurgeOriginal_VersionsKeptOfTheOwnersEarlierFileGoToo(t *testing.T) {
	f := newStagedFixtureWith(t, withVersionsAndTrash)
	ctx := context.Background()
	n := f.original(t, sealedtest.Fxe("a", len(originalText)))
	// Files deleted on the disk itself, each with one version.
	for name, who := range map[string]*stagedFixture{"mine": f, "theirs": f.asEditor(t)} {
		who.stagedAt(t, "Belge", "a.txt", []byte("old text, "+name), false)
		who.stagedAt(t, "Belge", "a.txt", []byte("new"), false)
		gone := f.rowAt(t, "Belge/a.txt")
		kept, err := f.store.KeepNodeVersions(ctx, gone, time.Now().Unix())
		require.NoError(t, err)
		require.Equal(t, 1, kept)
		require.NoError(t, f.store.HardDeleteNode(ctx, gone.ID))
		require.NoError(t, os.Remove(filepath.Join(f.rootDir, "Belge", "a.txt")))
	}
	require.Len(t, f.plaintextLeft(t), 4)

	code, out := f.purgeOriginal(t, n.ID)
	require.Equal(t, http.StatusOK, code, "%v", out)
	require.EqualValues(t, 2, out["versions_deleted"])
	left := f.plaintextLeft(t)
	require.Len(t, left, 1, "what was somebody else's file at this path is not the owner's to delete")
	b, err := os.ReadFile(left[0])
	require.NoError(t, err)
	require.Equal(t, "old text, theirs", string(b))
}

func TestE2EPurgeOriginal_NothingGoesWithoutItsEncryptedCopy(t *testing.T) {
	good := sealedtest.Fxe("a", len(originalText))
	for name, fxe := range map[string]string{
		"no copy":                  "",
		"a copy of something else": sealedtest.Fxe("a", len(originalText)+1),
		"cut short":                good[:len(good)-1],
		"only its header is right": good[:len(good)-len(originalText)-16] + originalText + strings.Repeat(" ", 16),
		"plain text":               originalText,
	} {
		t.Run(name, func(t *testing.T) {
			f := newStagedFixtureWith(t, withVersionsAndTrash)
			var n *model.Node
			if name == "cut short" || name == "only its header is right" || name == "plain text" {
				// No door of filex takes such a file; somebody with the disk can.
				n = f.original(t, good)
				require.NoError(t, os.WriteFile(filepath.Join(f.rootDir, "Belge", "a.txt.fxe"), []byte(fxe), 0o600))
			} else {
				n = f.original(t, fxe)
			}
			code, out := f.purgeOriginal(t, n.ID)
			require.Equal(t, http.StatusConflict, code, "%v", out)
			require.Equal(t, "E2E_COPY_NOT_VERIFIED", out["code"])
			f.stillThere(t, n.ID)
		})
	}
}

func TestE2EPurgeOriginal_NotForWhatIsNotTheCallers(t *testing.T) {
	f := newStagedFixtureWith(t, withVersionsAndTrash)
	fxe := sealedtest.Fxe("a", len(originalText))
	n := f.original(t, fxe)
	ed := f.asEditor(t)
	code, out := ed.purgeOriginal(t, n.ID)
	require.Equal(t, http.StatusForbidden, code, "%v", out)
	f.stillThere(t, n.ID)

	key, _ := f.withKey(t, "read,write", 0)
	code, out = key.purgeOriginal(t, n.ID)
	require.Equal(t, http.StatusForbidden, code, "%v", out)
	f.stillThere(t, n.ID)

	code, out = f.purgeOriginal(t, n.ID+1000)
	require.Equal(t, http.StatusOK, code, "%v", out)
	require.EqualValues(t, 0, out["trash_purged"])
	f.stillThere(t, n.ID)
}

func TestE2EPurgeOriginal_NotAFileThatIsNotInTheTrash(t *testing.T) {
	f := newStagedFixtureWith(t, withVersionsAndTrash)
	f.stagedAt(t, "Belge", "a.txt", []byte(originalText), false)
	f.stagedAt(t, "Belge", "a.txt.fxe", []byte(sealedtest.Fxe("a", len(originalText))), false)
	code, out := f.purgeOriginal(t, f.rowAt(t, "Belge/a.txt").ID)
	require.Equal(t, http.StatusNotFound, code, "%v", out)
	require.Equal(t, originalText, f.fileText(t, "Belge/a.txt"))
}
