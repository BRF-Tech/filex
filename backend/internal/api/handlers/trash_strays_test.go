package handlers_test

// Admin → Trash: files without an entry (task #586). The list and the two
// ways out over HTTP: whose storage it is, where a file may go, and that
// nothing already there is replaced.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/tenant"
)

type strayFixture struct {
	*queueRig
	folder string
}

// newStrayFixture has a folder in the trash nobody has a row for.
func newStrayFixture(t *testing.T) *strayFixture {
	t.Helper()
	f := &strayFixture{queueRig: newQueueRig(t)}
	f.folder = fmt.Sprintf(".filex-trash/%d-0a1b2c__Acme", time.Now().Add(-3*time.Hour).Unix())
	f.put(t, f.folder+"/a.txt", "one")
	f.put(t, f.folder+"/sub/b.txt", "two")
	return f
}

func (f *strayFixture) put(t *testing.T, rel, body string) {
	t.Helper()
	abs := filepath.Join(f.root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0o755))
	require.NoError(t, os.WriteFile(abs, []byte(body), 0o644))
}

func (f *strayFixture) there(rel string) bool {
	_, err := os.Stat(filepath.Join(f.root, filepath.FromSlash(rel)))
	return err == nil
}

func (f *strayFixture) ask(t *testing.T, method, what string, body map[string]any, scope *tenant.Scope) (int, map[string]any) {
	t.Helper()
	target := "/api/admin/trash/strays" + what + "?lang=en"
	h := f.th.StraysList
	switch what {
	case "/restore":
		h = f.th.StraysRestore
	case "/delete":
		h = f.th.StraysDelete
	default:
		target += "&storage_id=" + strconv.FormatInt(f.st.ID, 10)
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(method, target, bytes.NewReader(raw))
	ctx := auth.WithUser(req.Context(), &model.User{ID: 1, Role: model.RoleAdmin})
	if scope != nil {
		ctx = tenant.WithScope(ctx, scope)
	}
	return heldCall(t, h, req.WithContext(ctx))
}

func (f *strayFixture) body(dest string, keys ...string) map[string]any {
	return map[string]any{"storage_id": f.st.ID, "keys": keys, "dest": dest}
}

func TestTrashStrays_ListedAndPutIntoAFolder(t *testing.T) {
	f := newStrayFixture(t)
	f.dir(t, "Found")
	f.dir(t, "Found/Acme")
	f.file(t, "Found/Acme/a.txt", "somebody's")

	code, body := f.ask(t, http.MethodGet, "", nil, nil)
	require.Equal(t, http.StatusOK, code, body)
	require.Len(t, body["entries"], 2)
	assert.EqualValues(t, f.st.ID, body["storage_id"])

	code, body = f.ask(t, http.MethodPost, "/restore", f.body("main://Found", f.folder+"/a.txt", f.folder+"/sub/b.txt"), nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.EqualValues(t, 2, body["done"], body)
	assert.Equal(t, "somebody's", f.read(t, "Found/Acme/a.txt"), "what was there was replaced")
	assert.Equal(t, "one", f.read(t, "Found/Acme/a (2).txt"))
	assert.Equal(t, "two", f.read(t, "Found/Acme/sub/b.txt"))
	assert.False(t, f.there(f.folder), "the emptied trash folder stays")
	n, err := f.store.GetNodeByPath(context.Background(), f.st.ID, pathkey.Hash(f.st.ID, "Found/Acme/sub/b.txt"))
	require.NoError(t, err, "the file is not in the catalogue")
	assert.EqualValues(t, 3, n.Size)
	require.NotNil(t, n.ParentID)

	code, body = f.ask(t, http.MethodGet, "", nil, nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.Empty(t, body["entries"])
}

func TestTrashStrays_DeleteSaysWhichFileItLeft(t *testing.T) {
	f := newStrayFixture(t)
	f.file(t, "live.txt", "live")
	code, body := f.ask(t, http.MethodPost, "/delete", f.body("", f.folder+"/a.txt", "live.txt"), nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.EqualValues(t, 1, body["done"])
	assert.EqualValues(t, 1, body["failed"])
	fail := body["failures"].([]any)[0].(map[string]any)
	assert.Equal(t, "live.txt", fail["key"])
	assert.Equal(t, "stray_gone", fail["error"])
	assert.NotEmpty(t, fail["message"])
	assert.False(t, f.there(f.folder+"/a.txt"))
	assert.True(t, f.there(f.folder+"/sub/b.txt"))
	assert.True(t, f.there("live.txt"))
}

// A tenant's administrator reaches their own storages only; an embedded
// client's root none of it, since nobody knows whether a file was inside it.
func TestTrashStrays_AnotherTenantsStorageIsNotThere(t *testing.T) {
	f := newStrayFixture(t)
	f.dir(t, "Found")
	elsewhere := &tenant.Scope{ProviderID: 77, Slug: "baska", StorageIDs: []int64{f.st.ID + 1000}}
	keys := []string{f.folder + "/a.txt"}
	for what, method := range map[string]string{"": http.MethodGet, "/restore": http.MethodPost, "/delete": http.MethodPost} {
		code, body := f.ask(t, method, what, f.body("main://Found", keys...), elsewhere)
		assert.Equal(t, http.StatusNotFound, code, "%s: %v", what, body)
	}
	assert.True(t, f.there(f.folder+"/a.txt"))

	own := &tenant.Scope{ProviderID: 5, Slug: "sahibi", StorageIDs: []int64{f.st.ID}}
	code, body := f.ask(t, http.MethodGet, "", nil, own)
	require.Equal(t, http.StatusOK, code, body)
	assert.Len(t, body["entries"], 2)

	raw, err := json.Marshal(f.body("main://Found", keys...))
	require.NoError(t, err)
	for what, h := range map[string]http.HandlerFunc{"": f.th.StraysList, "/restore": f.th.StraysRestore, "/delete": f.th.StraysDelete} {
		method := http.MethodPost
		if what == "" {
			method = http.MethodGet
		}
		req := httptest.NewRequest(method, "/api/admin/trash/strays"+what+"?storage_id="+strconv.FormatInt(f.st.ID, 10), bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Filex-Root", "main://Found")
		ctx := auth.WithUser(req.Context(), &model.User{ID: 1, Role: model.RoleAdmin})
		rec := httptest.NewRecorder()
		confine.Middleware(h).ServeHTTP(rec, req.WithContext(ctx))
		assert.Equal(t, http.StatusForbidden, rec.Code, "%q: %s", what, rec.Body.String())
	}
	assert.True(t, f.there(keys[0]))
}

// ⚠⚠ The live file behind a link in the trash: an absolute link to a folder of
// the storage, which is where a deleted link ends up.
func TestTrashStrays_ALiveFileBehindALinkStays(t *testing.T) {
	f := newStrayFixture(t)
	f.dir(t, "Found")
	f.dir(t, "Live")
	f.file(t, "Live/x.txt", "live")
	link := fmt.Sprintf(".filex-trash/%d-0d1e2f__Link", time.Now().Add(-3*time.Hour).Unix())
	for _, at := range []string{link, f.folder + "/inner"} {
		if err := os.Symlink(filepath.Join(f.root, "Live"), filepath.Join(f.root, filepath.FromSlash(at))); err != nil {
			t.Skipf("this host cannot create symlinks: %v", err)
		}
	}
	code, body := f.ask(t, http.MethodGet, "", nil, nil)
	require.Equal(t, http.StatusOK, code, body)
	require.Len(t, body["entries"], 2, body)
	assert.EqualValues(t, 2, body["links"])

	keys := []string{link + "/x.txt", f.folder + "/inner/x.txt", link}
	for _, what := range []string{"/delete", "/restore"} {
		code, body = f.ask(t, http.MethodPost, what, f.body("main://Found", keys...), nil)
		require.Equal(t, http.StatusOK, code, body)
		assert.EqualValues(t, 0, body["done"], what)
		assert.Equal(t, "live", f.read(t, "Live/x.txt"), "%s reached the live file", what)
	}
	// And tidying up after the files that are strays stops at the link.
	code, body = f.ask(t, http.MethodPost, "/delete", f.body("", f.folder+"/a.txt", f.folder+"/sub/b.txt"), nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.EqualValues(t, 2, body["done"], body)
	assert.Equal(t, "live", f.read(t, "Live/x.txt"))
	assert.False(t, f.there(f.folder+"/sub"))
}

func TestTrashStrays_AnotherStorageAtTheSamePlaceIsRefused(t *testing.T) {
	f := newStrayFixture(t)
	_, err := f.store.CreateStorage(context.Background(), &model.Storage{
		Name: "secret-twin", Driver: "local", MountPath: "/twin", Enabled: true, ConfigJSON: f.st.ConfigJSON,
	})
	require.NoError(t, err)
	for what, method := range map[string]string{"": http.MethodGet, "/restore": http.MethodPost, "/delete": http.MethodPost} {
		code, body := f.ask(t, method, what, f.body("main://", f.folder+"/a.txt"), nil)
		assert.Equal(t, http.StatusConflict, code, "%q: %v", what, body)
		assert.Equal(t, "stray_shared", body["error"])
		assert.NotContains(t, fmt.Sprint(body), "secret-twin", "names another storage, maybe another tenant's")
	}
	assert.True(t, f.there(f.folder+"/a.txt"))
}

// An encrypted folder's key file turns the folder it lands in into an
// encrypted one.
func TestTrashStrays_AKeyFileGoesIntoAnEmptyFolderOnly(t *testing.T) {
	f := newStrayFixture(t)
	f.dir(t, "Found")
	f.dir(t, "Found/Acme")
	f.file(t, "Found/Acme/plain.txt", "readable")
	key, sealed := f.folder+"/.filex-e2e.json", f.folder+"/sealed.bin"
	f.put(t, key, "{}")
	f.put(t, sealed, "filexe2e-ciphertext")

	code, body := f.ask(t, http.MethodPost, "/restore", f.body("main://Found", key), nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.EqualValues(t, 0, body["done"], body)
	assert.Equal(t, "stray_key_file", body["failures"].([]any)[0].(map[string]any)["error"])
	assert.True(t, f.there(key))
	assert.False(t, f.there("Found/Acme/.filex-e2e.json"))

	f.dir(t, "Sealed")
	f.put(t, "Sealed/.filex-e2e.json", "{}")
	code, body = f.ask(t, http.MethodPost, "/restore", f.body("main://Sealed", key), nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, "stray_key_file", body["failures"].([]any)[0].(map[string]any)["error"], "a key inside an encrypted folder")

	// A whole encrypted folder, its key named last, into an empty place.
	f.dir(t, "New")
	code, body = f.ask(t, http.MethodPost, "/restore", f.body("main://New", f.folder+"/a.txt", sealed, key), nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.EqualValues(t, 2, body["done"], body)
	assert.False(t, f.there("New/Acme/a.txt"), "a readable file went into the encrypted folder")
	assert.True(t, f.there("New/Acme/.filex-e2e.json"))
	assert.True(t, f.there("New/Acme/sealed.bin"))
}

// Files that were put back without their key file open once it follows them;
// one readable file among them, however deep, and it stays out.
func TestTrashStrays_AKeyFileFollowsItsFiles(t *testing.T) {
	f := newStrayFixture(t)
	key := f.folder + "/.filex-e2e.json"
	f.put(t, key, "{}")
	f.dir(t, "Found")
	f.dir(t, "Found/Acme")
	f.dir(t, "Found/Acme/sub")
	f.put(t, "Found/Acme/one.bin", "filexe2e-ciphertext")
	f.put(t, "Found/Acme/sub/two.bin", "filexe2e-ciphertext")
	f.put(t, "Found/Acme/sub/plain.txt", "readable")

	code, body := f.ask(t, http.MethodPost, "/restore", f.body("main://Found", key), nil)
	require.Equal(t, http.StatusOK, code, body)
	require.EqualValues(t, 0, body["done"], body)
	assert.Equal(t, "stray_key_file", body["failures"].([]any)[0].(map[string]any)["error"])

	f.put(t, "Found/Acme/sub/plain.txt", "filexe2e-ciphertext")
	code, body = f.ask(t, http.MethodPost, "/restore", f.body("main://Found", key), nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.EqualValues(t, 1, body["done"], body)
	assert.True(t, f.there("Found/Acme/.filex-e2e.json"))
}

// The audit row says what was done and what was not, apart.
func TestTrashStrays_TheAuditRowTellsDoneFromNotDone(t *testing.T) {
	f := newStrayFixture(t)
	f.dir(t, "Found")
	done, gone := f.folder+"/a.txt", f.folder+"/none.txt"
	for what, h := range map[string]http.HandlerFunc{"/restore": f.th.StraysRestore, "/delete": f.th.StraysDelete} {
		f.put(t, done, "one")
		raw, err := json.Marshal(f.body("main://Found", gone, done))
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/admin/trash/strays"+what, bytes.NewReader(raw))
		ctx, d := auth.WithAuditDetail(auth.WithUser(req.Context(), &model.User{ID: 1, Role: model.RoleAdmin}))
		rec := httptest.NewRecorder()
		h(rec, req.WithContext(ctx))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		target, meta := d.ApplyTarget("", nil)
		meta = d.Into(meta)
		assert.Equal(t, strconv.FormatInt(f.st.ID, 10), target, what)
		assert.Equal(t, []string{done}, meta["done"], what)
		assert.Equal(t, []string{gone}, meta["not_done"], what)
	}
}

func TestTrashStrays_WhereAFileMayNotGo(t *testing.T) {
	f := newStrayFixture(t)
	f.dir(t, "Secret")
	f.put(t, "Secret/.filex-e2e.json", "{}")
	key := f.folder + "/a.txt"
	for _, c := range []struct {
		dest string
		code int
		err  string
	}{
		{"main://Nowhere", http.StatusNotFound, "stray_folder_missing"},
		{"other://", http.StatusNotFound, "stray_folder_missing"},
		{"main://.versions", http.StatusForbidden, "reserved_name"},
	} {
		code, body := f.ask(t, http.MethodPost, "/restore", f.body(c.dest, key), nil)
		assert.Equal(t, c.code, code, "%s: %v", c.dest, body)
		assert.Equal(t, c.err, body["error"], c.dest)
	}
	code, body := f.ask(t, http.MethodPost, "/restore", f.body("main://Secret", key), nil)
	require.Equal(t, http.StatusOK, code, body)
	assert.EqualValues(t, 0, body["done"])
	assert.Equal(t, "plaintext_into_encrypted", body["failures"].([]any)[0].(map[string]any)["error"])

	code, body = f.ask(t, http.MethodPost, "/delete", f.body(""), nil)
	assert.Equal(t, http.StatusBadRequest, code, body)
	assert.Equal(t, "stray_batch", body["error"])

	st := *f.st
	st.ReadOnly = true
	require.NoError(t, f.store.UpdateStorage(context.Background(), &st))
	for _, what := range []string{"/restore", "/delete"} {
		code, body = f.ask(t, http.MethodPost, what, f.body("main://", key), nil)
		assert.Equal(t, http.StatusForbidden, code, body)
		assert.Equal(t, "read_only", body["error"])
	}
	assert.True(t, f.there(key))
}

// The queue's own delete: while one is not over, what it may have put in the
// trash since it was asked for is not offered.
func TestTrashStrays_TheQueueSaysSinceWhenItDeletes(t *testing.T) {
	f := newStrayFixture(t)
	f.file(t, "x.txt", "x")
	ctx := context.Background()
	_, waiting, err := f.svc.DeletesSince(ctx, f.st.ID)
	require.NoError(t, err)
	assert.False(t, waiting)

	op, err := f.svc.Submit(ctx, ops.OpDelete, f.st.ID, []string{"x.txt"}, "")
	require.NoError(t, err)
	since, waiting, err := f.svc.DeletesSince(ctx, f.st.ID)
	require.NoError(t, err)
	assert.True(t, waiting)
	assert.WithinDuration(t, time.Now(), since, time.Minute)
	_, waiting, err = f.svc.DeletesSince(ctx, f.st.ID+1)
	require.NoError(t, err)
	assert.False(t, waiting, "another storage's delete")

	require.Equal(t, ops.StatusOK, f.drain(t, op.ID).Status)
	_, waiting, err = f.svc.DeletesSince(ctx, f.st.ID)
	require.NoError(t, err)
	assert.False(t, waiting, "a delete that is over")
}
