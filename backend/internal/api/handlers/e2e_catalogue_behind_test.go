package handlers_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
)

// awayDriver is a storage that does not answer: for a key file always, for a
// listing when lists is set.
type awayDriver struct {
	*local.Driver
	lists bool
}

var errAway = errors.New("503 slow down")

func (d awayDriver) Stat(ctx context.Context, p string) (storage.Object, error) {
	if path.Base(p) == e2eKeyFile {
		return storage.Object{}, errAway
	}
	return d.Driver.Stat(ctx, p)
}

func (d awayDriver) List(ctx context.Context, p string) ([]storage.Object, error) {
	if d.lists {
		return nil, errAway
	}
	return d.Driver.List(ctx, p)
}

func (f *lazyFx) indexRaw(t *testing.T, wire string) map[string]any {
	t.Helper()
	status, body := fxReq(t, "GET", f.srv.URL+"/api/files/manager?action=index&path="+url.QueryEscape(wire), f.tok, nil, "")
	require.Equal(t, http.StatusOK, status, body)
	out := map[string]any{}
	require.NoError(t, json.Unmarshal([]byte(body), &out), body)
	return out
}

// catalogued opens dir of a lazy storage and waits until the catalogue
// answers for it.
func (f *lazyFx) catalogued(t *testing.T, dir string) {
	t.Helper()
	require.Eventually(t, func() bool { lazy, _ := f.worker.CatalogueCurrent(f.st.ID, "/"); return lazy }, 5*time.Second, 10*time.Millisecond)
	f.indexRaw(t, "main://"+dir)
	require.Eventually(t, func() bool {
		_, cur := f.worker.CatalogueCurrent(f.st.ID, "/"+dir)
		return cur
	}, 10*time.Second, 20*time.Millisecond)
}

// upload sends one file as the explorer does.
func (f *lazyFx) upload(t *testing.T, dir, name, content string) (int, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	require.NoError(t, mw.WriteField("path", "main://"+dir))
	w, err := mw.CreateFormFile("file[]", name)
	require.NoError(t, err)
	_, _ = w.Write([]byte(content))
	require.NoError(t, mw.Close())
	return fxReq(t, http.MethodPost, f.srv.URL+"/api/files/manager?action=upload", f.tok, &buf, mw.FormDataContentType())
}

const aKeyFile = `{"v":2,"salt":"c2FsdA=="}`

// A link straight into Secret/sub: the catalogue comes to know that folder and
// not the one above it, whose key file nobody has listed yet.
func TestE2eListing_ADeepLinkOnALazyStorage(t *testing.T) {
	f := newListingFixture(t, model.SyncModeLazy, map[string]any{"lazy_fill": "on_open"})
	f.write(t, "gizli/"+e2eKeyFile, aKeyFile)
	f.write(t, "gizli/alt/derin/a.md", "filexe2e\x01sealed")
	f.write(t, "acik/alt/a.md", "a")
	f.catalogued(t, "gizli/alt")
	f.catalogued(t, "acik/alt")
	got := f.indexRaw(t, "main://gizli/alt")
	assert.Equal(t, "main://gizli", got["e2e_root"], "by the catalogue, the second time")
	assert.Equal(t, false, got["e2e"])
	for _, plain := range []string{"main://acik/alt", "main://acik", "main://"} {
		got = f.indexRaw(t, plain)
		assert.NotContains(t, got, "e2e_root", plain)
		assert.NotContains(t, got, "e2e_unknown", plain)
	}
}

// What the server writes itself goes by the same look at the storage.
func TestPlaintextDoors_AFolderTheCatalogueHasNotMet(t *testing.T) {
	f := newListingFixture(t, model.SyncModeLazy, map[string]any{"lazy_fill": "on_open"})
	f.write(t, "gizli/"+e2eKeyFile, aKeyFile)
	f.write(t, "gizli/alt/a.md", "filexe2e\x01sealed")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("gizli/alt/uye.txt")
	require.NoError(t, err)
	_, _ = w.Write([]byte("the words"))
	require.NoError(t, zw.Close())
	f.write(t, "p.zip", buf.String())
	f.catalogued(t, "gizli/alt")

	status, body := fxPost(t, f.srv.URL+"/api/files/manager?action=newfile", f.tok, map[string]any{"path": "main://gizli/alt", "name": "yeni", "type": "txt"})
	assert.Equal(t, http.StatusConflict, status, body)
	status, body = fxPost(t, f.srv.URL+"/api/files/archive/add", f.tok, map[string]any{"path": "main://gizli/alt/p.zip", "files": []map[string]any{{"name": "p.zip", "source": "main://p.zip"}}})
	assert.Equal(t, http.StatusConflict, status, body)
	status, body = fxPost(t, f.srv.URL+"/api/files/archive/extract", f.tok, map[string]any{"path": "main://p.zip", "dest": "main://"})
	assert.Less(t, status, 300, body)
	status, body = fxPost(t, f.srv.URL+"/api/ai/unzip", f.tok, map[string]any{"src": "main://p.zip", "dest": "main://"})
	assert.Equal(t, http.StatusConflict, status, body)
	assert.Contains(t, body, "E2E_PLAINTEXT_REFUSED")
	status, body = f.upload(t, "gizli/alt", "yeni.txt", "the words")
	assert.Equal(t, http.StatusConflict, status, body)
	left, err := os.ReadDir(filepath.Join(f.root, "gizli", "alt"))
	require.NoError(t, err)
	require.Len(t, left, 1)
	assert.Equal(t, "a.md", left[0].Name())
}

// A key file at the top of the storage encrypts all of it.
func TestE2eListing_AKeyFileAtTheTopOfTheStorage(t *testing.T) {
	f := newListingFixture(t, "", nil)
	f.write(t, e2eKeyFile, aKeyFile)
	f.write(t, "alt/derin/a.md", "filexe2e\x01sealed")
	for _, p := range []string{"main://", "main://alt", "main://alt/derin"} {
		assert.Equal(t, "main://", f.indexRaw(t, p)["e2e_root"], p)
	}
}

// A storage that does not answer has not said "no key file".
func TestE2eListing_AStorageThatDoesNotAnswer(t *testing.T) {
	f := newListingFixture(t, "", nil)
	f.write(t, "gizli/"+e2eKeyFile, aKeyFile)
	f.write(t, "gizli/alt/a.md", "filexe2e\x01sealed")
	f.write(t, "acik/a.md", "a")
	disk := f.drv.(*local.Driver)

	f.drv = awayDriver{Driver: disk}
	got := f.indexRaw(t, "main://gizli/alt")
	assert.Equal(t, true, got["e2e_unknown"], "the key file above could not be looked for")
	assert.NotContains(t, got, "e2e_root")

	// Nor listed: the catalogue answers with what the first scan has reached.
	require.True(t, protocolsync.New(f.store, nil, nil, "test").Write(context.Background(), f.st, "gizli/alt/a.md", 1, "text/plain"))
	f.drv = awayDriver{Driver: disk, lists: true}
	got = f.indexRaw(t, "main://gizli/alt")
	assert.Equal(t, true, got["e2e_unknown"], "listed by a catalogue that does not vouch for it")

	f.drv = awayDriver{Driver: disk}
	status, body := fxPost(t, f.srv.URL+"/api/files/manager?action=newfile", f.tok, map[string]any{"path": "main://gizli/alt", "name": "yeni", "type": "txt"})
	assert.Equal(t, http.StatusServiceUnavailable, status, body)
	assert.Contains(t, body, `"error":"encryption_unknown"`)
	assert.NoFileExists(t, filepath.Join(f.root, "gizli", "alt", "yeni.txt"))
	status, body = fxPost(t, f.srv.URL+"/api/ai/upload", f.tok, map[string]any{"path": "main://gizli/alt/yeni.txt", "content": "the words"})
	assert.Equal(t, http.StatusServiceUnavailable, status, body)
	assert.Contains(t, body, "E2E_UNKNOWN")
	assert.NotContains(t, body, "slow down", "the storage's own words go to the log")

	status, body = f.upload(t, "acik", "b.md", "b")
	assert.Equal(t, http.StatusServiceUnavailable, status, body)
	assert.Contains(t, body, `"error":"encryption_unknown"`)
	assert.NoFileExists(t, filepath.Join(f.root, "acik", "b.md"))
	status, body = f.upload(t, "gizli/alt", "b.md", sealedtest.File("one", 40))
	assert.Equal(t, http.StatusOK, status, "ciphertext needs no answer: %s", body)

	// Once the first scan is over the catalogue vouches: no question per
	// listing, nor per upload.
	require.NoError(t, f.store.UpdateStorageSyncCursor(context.Background(), f.st.ID, time.Now(), ""))
	assert.NotContains(t, f.indexRaw(t, "main://gizli/alt"), "e2e_unknown")
	status, body = f.upload(t, "acik", "b.md", "b")
	assert.Equal(t, http.StatusOK, status, body)
	status, body = fxPost(t, f.srv.URL+"/api/files/save-text", f.tok, map[string]any{"path": "main://acik/b.md", "content": "c"})
	assert.Equal(t, http.StatusOK, status, body)
	status, body = fxPost(t, f.srv.URL+"/api/files/manager?action=newfile", f.tok, map[string]any{"path": "main://acik", "name": "yeni", "type": "txt"})
	assert.Equal(t, http.StatusOK, status, body)
}

// The catalogue knows Gizli/alt and has not met the key file above it.
func TestTransferGuard_AFolderTheCatalogueHasNotMet(t *testing.T) {
	f := newMTFix(t, false)
	tok := issueToken(t, f.Store, f.UserA, fullScopes, nil)
	newDocFolder(t, f, f.A, "Gizli")
	status, body := fxMutate(t, f.URL, tok, "newfolder", map[string]any{"path": "alpha://Gizli", "name": "alt"})
	require.Equal(t, http.StatusOK, status, body)
	require.NoError(t, os.WriteFile(filepath.Join(f.RootA, "Gizli", e2eKeyFile), []byte(aKeyFile), 0o644))
	f.seedFile(t, f.StA, f.RootA, "a.txt", "the words")
	for _, verb := range []string{"copy", "move"} {
		status, body = fxPost(t, f.URL+"/api/files/"+verb, tok, map[string]any{"source": []string{"alpha://a.txt"}, "target": "alpha://Gizli/alt"})
		assert.Equal(t, http.StatusConflict, status, "%s: %s", verb, body)
	}
	f.drainOps(t)
	assert.Empty(t, diskOf(t, filepath.Join(f.RootA, "Gizli", "alt")))
}

// A copy or a move waits its turn; the folder is looked at again when it comes.
func TestTransferGuard_AsksAgainWhenTheJobRuns(t *testing.T) {
	f := newMTFix(t, false)
	tok := issueToken(t, f.Store, f.UserA, fullScopes, nil)
	newDocFolder(t, f, f.A, "Kasa")
	f.seedFile(t, f.StA, f.RootA, "a.txt", "the words")
	f.seedFile(t, f.StA, f.RootA, "b.txt", "the words")
	for _, c := range [][2]string{{"copy", "a.txt"}, {"move", "b.txt"}} {
		status, body := fxPost(t, f.URL+"/api/files/"+c[0], tok, map[string]any{"source": []string{"alpha://" + c[1]}, "target": "alpha://Kasa"})
		require.Equal(t, http.StatusAccepted, status, body)
	}
	makeEncrypted(t, f, "Kasa")
	f.drainOps(t)
	assert.Empty(t, besideTheKey(t, f, "Kasa"))
	assert.FileExists(t, filepath.Join(f.RootA, "b.txt"), "nothing was moved away either")
	list, err := f.Ops.List(context.Background(), "")
	require.NoError(t, err)
	require.Len(t, list, 2)
	for _, op := range list {
		assert.EqualValues(t, "failed", op.Status, op.Kind)
	}
}
