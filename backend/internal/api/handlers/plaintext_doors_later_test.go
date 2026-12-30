package handlers_test

import (
	"context"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
)

// makeEncrypted puts a key file into alpha://<dir>, as the explorer does when
// it encrypts a folder that is there.
func makeEncrypted(t *testing.T, f *mtFix, dir string) {
	t.Helper()
	ctx := context.Background()
	const key = `{"v":2,"salt":"c2FsdA=="}`
	parent, err := f.Store.GetNodeByPath(ctx, f.StA.ID, pathkey.Hash(f.StA.ID, "/"+dir))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(f.RootA, dir, e2eKeyFile), []byte(key), 0o644))
	p := path.Join("/"+dir, e2eKeyFile)
	_, err = f.Store.CreateNode(ctx, &model.Node{
		StorageID: f.StA.ID, ParentID: &parent.ID, Name: e2eKeyFile, Path: p, PathHash: pathkey.Hash(f.StA.ID, p),
		Type: model.NodeTypeFile, Size: int64(len(key)), Etag: "key",
	})
	require.NoError(t, err)
}

// besideTheKey is everything in alpha://<dir> on the disk but its key file.
func besideTheKey(t *testing.T, f *mtFix, dir string) map[string]string {
	t.Helper()
	got := diskOf(t, filepath.Join(f.RootA, dir))
	delete(got, e2eKeyFile)
	return got
}

func TestPlaintextDoors_AddingToAnArchive(t *testing.T) {
	f := newMTFix(t, false)
	tok := issueToken(t, f.Store, f.UserA, fullScopes, nil)
	newDocFolder(t, f, f.A, "Kasa")
	f.seedFile(t, f.StA, f.RootA, "a.txt", "the words")
	add := func(dest string) (int, string) {
		return fxPost(t, f.URL+"/api/files/archive/add", tok, map[string]any{"path": dest, "files": []map[string]any{{"name": "a.txt", "source": "alpha://a.txt"}}})
	}
	status, body := add("alpha://Kasa/once.zip")
	require.Equal(t, http.StatusOK, status, body)
	before, _ := onDisk(f.RootA, "Kasa/once.zip")
	require.NotEmpty(t, before)

	makeEncrypted(t, f, "Kasa")
	for _, name := range []string{"yeni.zip", "once.zip"} {
		status, body = add("alpha://Kasa/" + name)
		assert.Equal(t, http.StatusConflict, status, body)
		assert.Contains(t, body, "E2E_PLAINTEXT_REFUSED")
	}
	assert.Equal(t, map[string]string{"once.zip": before}, besideTheKey(t, f, "Kasa"))
}

// The archive is packed later, by the queue: the folder is looked at again.
func TestPlaintextDoors_AQueuedArchiveMeetsAFolderEncryptedMeanwhile(t *testing.T) {
	f := newMTFix(t, false)
	tok := issueToken(t, f.Store, f.UserA, fullScopes, nil)
	newDocFolder(t, f, f.A, "Kasa")
	f.seedFile(t, f.StA, f.RootA, "a.txt", "the words")
	status, body := fxPost(t, f.URL+"/api/files/archive/create", tok, map[string]any{"sources": []string{"alpha://a.txt"}, "dest": "alpha://Kasa/paket.zip", "format": "zip"})
	require.Equal(t, http.StatusAccepted, status, body)
	makeEncrypted(t, f, "Kasa")
	f.drainOps(t)
	assert.Empty(t, besideTheKey(t, f, "Kasa"))
	list, err := f.Ops.List(context.Background(), "")
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.EqualValues(t, "failed", list[0].Status)
}

func TestPlaintextDoors_ADraftSavedIntoAFolderEncryptedMeanwhile(t *testing.T) {
	f := newMTFix(t, false)
	newDocFolder(t, f, f.A, "Docs")
	d := createDraft(t, f, f.A, "alpha://Docs", "notes.txt", "txt")
	status, body := saveText(t, f, f.A, d.Path, "the words")
	require.Equal(t, http.StatusOK, status, body)
	makeEncrypted(t, f, "Docs")

	status, body = draftReq(t, f.A, "POST", f.URL+"/api/files/drafts/"+d.Key+"/save", nil, nil)
	assert.Equal(t, http.StatusConflict, status, body)
	assert.Contains(t, body, "E2E_PLAINTEXT_REFUSED")
	assert.Empty(t, besideTheKey(t, f, "Docs"))
	kept, _ := onDisk(f.RootA, strings.TrimPrefix(d.Path, "alpha://"))
	assert.Equal(t, "the words", kept, "the draft is still there")
}

func TestPlaintextDoors_AFileRequestOfAFolderEncryptedMeanwhile(t *testing.T) {
	f := newMTFix(t, false)
	ctx := context.Background()
	newDocFolder(t, f, f.A, "Gelen")
	dir, err := f.Store.GetNodeByPath(ctx, f.StA.ID, pathkey.Hash(f.StA.ID, "/Gelen"))
	require.NoError(t, err)
	link, err := share.NewService(f.Store).Create(ctx, share.CreateOpts{NodeID: dir.ID, Kind: model.ShareKindDrop, CreatedBy: &f.UserA})
	require.NoError(t, err)
	status, body := dropFile(t, f, link.Token, "once.txt", "before")
	require.Equal(t, http.StatusOK, status, body)
	before := besideTheKey(t, f, "Gelen")
	require.Len(t, before, 1)

	makeEncrypted(t, f, "Gelen")
	status, body = dropFile(t, f, link.Token, "sonra.txt", "the words")
	assert.Equal(t, http.StatusNotFound, status, body)
	assert.NotContains(t, strings.ToLower(body), "encrypt", "the visitor learns nothing of the folder")
	assert.Equal(t, before, besideTheKey(t, f, "Gelen"))
}

func TestPlaintextDoors_AnAppsResultInAFolderEncryptedMeanwhile(t *testing.T) {
	f := newMTFix(t, false)
	ctx := context.Background()
	newDocFolder(t, f, f.A, "Docs")
	f.seedFile(t, f.StA, f.RootA, "Docs/a.txt", "as it was")
	apps := appsWithTheRule(t, f)
	makeEncrypted(t, f, "Docs")

	_, err := apps.CommitSibling(ctx, f.StA.ID, "Docs", "out.txt", strings.NewReader("the words"), 9, &f.UserA)
	assert.Error(t, err)
	assert.Error(t, apps.CommitVersion(ctx, f.StA.ID, "Docs/a.txt", strings.NewReader("the words"), 9, &f.UserA))
	assert.Equal(t, map[string]string{"a.txt": "as it was"}, besideTheKey(t, f, "Docs"))

	// What the browser encrypted for the app goes in, whole.
	sealed := sealedtest.File("one", 40)
	require.NoError(t, apps.CommitVersion(ctx, f.StA.ID, "Docs/a.txt", strings.NewReader(sealed), int64(len(sealed)), &f.UserA))
	assert.Equal(t, map[string]string{"a.txt": sealed}, besideTheKey(t, f, "Docs"))
}
