package handlers_test

// GitHub #197, task #541: Excel, Word and PowerPoint save through `filex mount`
// by replacement, and the mount sends each step to the explorer's API as it
// comes - an upload, two renames and a delete:
//
//	upload FB12D600            (the new copy)
//	rename x.xlsx -> 70A59A43.tmp
//	rename FB12D600 -> x.xlsx
//	delete 70A59A43.tmp
//
// Measured on 0.73.0 (the report, and this test before the fix): the document
// came back with a new row on every save, had no versions, and every save left
// its previous copy in the trash as `70A59A43.tmp`. The API is the same door
// for anything else that saves this way, so the test drives it directly.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

type officeRig struct {
	mh    *handlers.Manager
	store db.Store
	st    *model.Storage
	root  string
	drv   storage.Driver
}

var (
	officeAlice = &model.User{ID: 41, Email: "alice@example.com"}
	officeBob   = &model.User{ID: 42, Email: "bob@example.com"}
)

// newOfficeRig is the mutate fixture with versions kept on overwrite, as a
// server with its versioning service wires it (api.BuildRouter).
func newOfficeRig(t *testing.T) *officeRig {
	t.Helper()
	mh, store, drv, st, root := newMutateFixture(t)
	resolver := func(int64) (storage.Driver, error) { return drv, nil }
	vs := versioning.New(store, resolver)
	writehook.ConfigureOverwriteGuard(vs.GuardOverwrite)
	writehook.ConfigureKeepAsVersion(vs.KeepAsVersion)
	t.Cleanup(func() {
		writehook.ConfigureOverwriteGuard(nil)
		writehook.ConfigureKeepAsVersion(nil)
	})
	return &officeRig{mh: mh, store: store, st: st, root: root, drv: drv}
}

func (r *officeRig) as(t *testing.T, u *model.User, action string, body []byte, contentType string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/files/manager?action="+action, bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req = req.WithContext(auth.WithUser(req.Context(), u))
	rec := httptest.NewRecorder()
	r.mh.Mutate(rec, req)
	return rec
}

func (r *officeRig) upload(t *testing.T, u *model.User, name, content string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	require.NoError(t, mw.WriteField("path", "main://"))
	part, err := mw.CreateFormFile("file[]", name)
	require.NoError(t, err)
	_, err = io.WriteString(part, content)
	require.NoError(t, err)
	require.NoError(t, mw.Close())
	rec := r.as(t, u, "upload", body.Bytes(), mw.FormDataContentType())
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func (r *officeRig) rename(t *testing.T, u *model.User, item, name string) {
	t.Helper()
	rec := r.as(t, u, "rename", mustJSON(t, map[string]any{
		"path": "main://", "item": "main://" + item, "name": name,
	}), "application/json")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func (r *officeRig) remove(t *testing.T, u *model.User, item string) {
	t.Helper()
	rec := r.as(t, u, "delete", mustJSON(t, map[string]any{
		"path": "main://", "items": []map[string]string{{"path": "main://" + item}},
	}), "application/json")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func (r *officeRig) node(t *testing.T, rel string) *model.Node {
	t.Helper()
	n, _ := r.store.GetNodeByPath(context.Background(), r.st.ID, pathkey.Hash(r.st.ID, "/"+rel))
	return n
}

func (r *officeRig) read(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.root, filepath.FromSlash(rel)))
	require.NoError(t, err)
	return string(b)
}

// save is one save by replacement, every step as u.
func (r *officeRig) save(t *testing.T, u *model.User, doc, newCopy, aside, content string) {
	t.Helper()
	r.upload(t, u, newCopy, content)
	r.rename(t, u, doc, aside)
	r.rename(t, u, newCopy, doc)
	r.remove(t, u, aside)
}

func (r *officeRig) versionBodies(t *testing.T, nodeID int64) []string {
	t.Helper()
	vs, err := r.store.ListNodeVersions(context.Background(), nodeID)
	require.NoError(t, err)
	out := make([]string, 0, len(vs))
	for _, v := range vs {
		rc, err := r.drv.Read(context.Background(), v.StorageKey)
		require.NoError(t, err)
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		require.NoError(t, err)
		out = append(out, string(b))
	}
	return out
}

func (r *officeRig) trashed(t *testing.T) int {
	t.Helper()
	_, total, err := r.store.ListTrashed(context.Background(), &r.st.ID, 50, 0)
	require.NoError(t, err)
	return total
}

func TestOfficeSaveThroughTheAPIKeepsTheDocument(t *testing.T) {
	r := newOfficeRig(t)
	r.upload(t, officeAlice, "rapor.xlsx", "birinci")
	doc := r.node(t, "rapor.xlsx")
	require.NotNil(t, doc)

	r.save(t, officeAlice, "rapor.xlsx", "FB12D600", "70A59A43.tmp", "ikinci sürüm")

	assert.Equal(t, "ikinci sürüm", r.read(t, "rapor.xlsx"))
	now := r.node(t, "rapor.xlsx")
	require.NotNil(t, now)
	assert.Equal(t, doc.ID, now.ID,
		"the save gave the document a new row: its versions, shares, comments, tags and star stayed on the old one")
	assert.Equal(t, int64(len("ikinci sürüm")), now.Size)
	assert.Equal(t, []string{"birinci"}, r.versionBodies(t, doc.ID),
		"the document has no version of what it was before the save")
	assert.Equal(t, 0, r.trashed(t), "the save left its previous copy in the trash as 70A59A43.tmp")
	assert.Nil(t, r.node(t, "FB12D600"))
	assert.Nil(t, r.node(t, "70A59A43.tmp"))

	r.save(t, officeAlice, "rapor.xlsx", "A73EC600", "5CE24B0C.tmp", "üçüncü sürüm")
	again := r.node(t, "rapor.xlsx")
	require.NotNil(t, again)
	assert.Equal(t, doc.ID, again.ID)
	assert.Equal(t, []string{"ikinci sürüm", "birinci"}, r.versionBodies(t, doc.ID))
	assert.Equal(t, 0, r.trashed(t))
}

// Somebody else's steps are never one save: alice moves her document away and
// deletes it, bob puts a file of his own on the name in between. Both stay as
// they are - bob's file a new one, alice's in the trash.
func TestOfficeSaveIsNotStitchedFromTwoPeople(t *testing.T) {
	r := newOfficeRig(t)
	r.upload(t, officeAlice, "rapor.xlsx", "birinci")
	doc := r.node(t, "rapor.xlsx")
	require.NotNil(t, doc)

	r.upload(t, officeBob, "FB12D600", "bob'un dosyası")
	r.rename(t, officeAlice, "rapor.xlsx", "70A59A43.tmp")
	r.rename(t, officeBob, "FB12D600", "rapor.xlsx")
	r.remove(t, officeAlice, "70A59A43.tmp")

	now := r.node(t, "rapor.xlsx")
	require.NotNil(t, now)
	assert.NotEqual(t, doc.ID, now.ID, "bob's file took over alice's document")
	assert.Empty(t, r.versionBodies(t, doc.ID))
	assert.Equal(t, 1, r.trashed(t), "alice's document is not in the trash")
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}
