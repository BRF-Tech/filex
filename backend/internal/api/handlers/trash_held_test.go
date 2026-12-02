package handlers_test

// Admin → Trash: the deleted folders the purge keeps (issue #383).
//
// ⚠⚠ Measured on a live install (2026-12-02, read only): nine folders an
// older scan deleted alone, 194 live files bound to their rows, a new row for
// each folder at the same path, and the daily purge refusing each one with a
// WARN the error tracker filed every day. Nothing listed them for an
// administrator; nothing offered a way out. GET /api/admin/trash/held lists
// them, and the two POSTs are the two ways out - neither deletes anything
// for good.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/tenant"
)

// heldFixture is the live install's shape on the queue rig's storage: folder
// dtc/playbooks deleted where it stood, two files on the disk and live under
// the deleted row, and the folder's new row at the same path.
type heldFixture struct {
	*queueRig
	held, twin *model.Node
	files      []*model.Node
}

func newHeldFixture(t *testing.T) *heldFixture {
	t.Helper()
	q := newQueueRig(t)
	q.dir(t, "dtc")
	held := q.dir(t, "dtc/playbooks")
	files := []*model.Node{q.file(t, "dtc/playbooks/site.yml", "a"), q.file(t, "dtc/playbooks/hosts.yml", "b")}
	require.NoError(t, q.store.SoftDeleteNode(context.Background(), held.ID))
	twin := q.row(t, "dtc/playbooks", model.NodeTypeDirectory, 0)
	return &heldFixture{queueRig: q, held: held, twin: twin, files: files}
}

// heldReq is a request to one of the held endpoints, as an administrator, in
// scope (nil: the platform's own administrator, every storage).
func heldReq(method, target, id string, scope *tenant.Scope) *http.Request {
	req := httptest.NewRequest(method, target+"?lang=en", nil)
	ctx := auth.WithUser(req.Context(), &model.User{ID: 1, Role: model.RoleAdmin})
	if scope != nil {
		ctx = tenant.WithScope(ctx, scope)
	}
	if id != "" {
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", id)
		ctx = context.WithValue(ctx, chi.RouteCtxKey, rctx)
	}
	return req.WithContext(ctx)
}

func heldCall(t *testing.T, h http.HandlerFunc, req *http.Request) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h(rec, req)
	out := map[string]any{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	return rec.Code, out
}

func (f *heldFixture) kidsOf(t *testing.T, id int64) []int64 {
	t.Helper()
	kids, err := f.store.ListNodesByParent(context.Background(), f.st.ID, &id)
	require.NoError(t, err)
	out := make([]int64, 0, len(kids))
	for _, k := range kids {
		out = append(out, k.ID)
	}
	return out
}

func TestTrashHeld_TheListNamesTheFolderAndTheFolderFoundAgain(t *testing.T) {
	f := newHeldFixture(t)

	code, body := heldCall(t, f.th.HeldList, heldReq(http.MethodGet, "/api/admin/trash/held", "", nil))
	require.Equal(t, http.StatusOK, code, body)
	require.EqualValues(t, 1, body["total"])
	e := body["folders"].([]any)[0].(map[string]any)
	assert.EqualValues(t, f.held.ID, e["id"])
	assert.Equal(t, "/dtc/playbooks", e["path"])
	assert.Equal(t, "main", e["storage_name"])
	assert.EqualValues(t, 2, e["live_rows"])
	assert.Equal(t, false, e["in_trash"])
	assert.EqualValues(t, f.twin.ID, e["replaced_by"])
}

// Put back: the files are in the folder the file manager shows, the held row
// stays as it was, and a second press finds nothing to do.
func TestTrashHeld_ReattachPutsTheFilesInTheFolderFoundAgain(t *testing.T) {
	f := newHeldFixture(t)
	id := strconv.FormatInt(f.held.ID, 10)

	code, body := heldCall(t, f.th.HeldReattach, heldReq(http.MethodPost, "/api/admin/trash/held/"+id+"/reattach", id, nil))
	require.Equal(t, http.StatusOK, code, body)
	assert.EqualValues(t, 2, body["moved"])
	assert.EqualValues(t, 0, body["skipped"])
	assert.Equal(t, false, body["revived"])
	assert.EqualValues(t, f.twin.ID, body["folder_id"])
	assert.ElementsMatch(t, []int64{f.files[0].ID, f.files[1].ID}, f.kidsOf(t, f.twin.ID))
	assert.FileExists(t, filepath.Join(f.root, "dtc", "playbooks", "site.yml"))

	code, body = heldCall(t, f.th.HeldReattach, heldReq(http.MethodPost, "/api/admin/trash/held/"+id+"/reattach", id, nil))
	assert.Equal(t, http.StatusNotFound, code, body)
	assert.Equal(t, "folder_not_held", body["error"])
	assert.Equal(t, "NOT_HELD", body["code"])
	assert.NotEmpty(t, body["message"], "the server's sentence, in the reader's language")

	code, body = heldCall(t, f.th.HeldList, heldReq(http.MethodGet, "/api/admin/trash/held", "", nil))
	require.Equal(t, http.StatusOK, code, body)
	assert.EqualValues(t, 0, body["total"])
}

// Move to trash: the rows are put back, then the folder's ordinary delete is
// a job of the queue - and the folder is in the trash, restorable, with its
// files.
func TestTrashHeld_DiscardQueuesTheOrdinaryDelete(t *testing.T) {
	f := newHeldFixture(t)
	id := strconv.FormatInt(f.held.ID, 10)

	code, body := heldCall(t, f.th.HeldDiscard, heldReq(http.MethodPost, "/api/admin/trash/held/"+id+"/discard", id, nil))
	require.Equal(t, http.StatusAccepted, code, body)
	op := body["op"].(map[string]any)
	assert.Equal(t, string(ops.OpDelete), op["kind"])

	done := f.drain(t, int64(op["id"].(float64)))
	require.Equal(t, ops.StatusOK, done.Status, done.Error)
	_, err := os.Stat(filepath.Join(f.root, "dtc", "playbooks"))
	assert.True(t, os.IsNotExist(err), "the folder is still where it was")
	tw, err := f.store.GetNode(context.Background(), f.twin.ID)
	require.NoError(t, err)
	assert.NotNil(t, tw.DeletedAt, "the folder went to the trash")
	for _, file := range f.files {
		got, err := f.store.GetNode(context.Background(), file.ID)
		require.NoError(t, err, "a discard deleted a file row for good")
		assert.NotNil(t, got.DeletedAt, "the folder's files went with it, into the trash")
	}
}

// The purge's refusal of a held folder says so, in the server's words.
func TestTrashHeld_PurgeOfAHeldFolderIsAConflictThatSaysWhy(t *testing.T) {
	f := newHeldFixture(t)
	id := strconv.FormatInt(f.held.ID, 10)

	code, body := heldCall(t, f.th.Purge, heldReq(http.MethodDelete, "/api/admin/trash/"+id, id, nil))
	assert.Equal(t, http.StatusConflict, code, body)
	assert.Equal(t, "folder_held", body["error"])
	assert.Equal(t, "HELD", body["code"])
	_, err := f.store.GetNode(context.Background(), f.files[0].ID)
	assert.NoError(t, err)
}

// A tenant's administrator never sees or touches another tenant's held
// folder: not listed, and both ways out answer 404 with nothing moved.
func TestTrashHeld_AnotherTenantsFolderIsNotThere(t *testing.T) {
	f := newHeldFixture(t)
	id := strconv.FormatInt(f.held.ID, 10)
	elsewhere := &tenant.Scope{ProviderID: 77, Slug: "baska", StorageIDs: []int64{f.st.ID + 1000}}

	code, body := heldCall(t, f.th.HeldList, heldReq(http.MethodGet, "/api/admin/trash/held", "", elsewhere))
	require.Equal(t, http.StatusOK, code, body)
	assert.EqualValues(t, 0, body["total"])

	code, _ = heldCall(t, f.th.HeldReattach, heldReq(http.MethodPost, "/api/admin/trash/held/"+id+"/reattach", id, elsewhere))
	assert.Equal(t, http.StatusNotFound, code)
	code, _ = heldCall(t, f.th.HeldDiscard, heldReq(http.MethodPost, "/api/admin/trash/held/"+id+"/discard", id, elsewhere))
	assert.Equal(t, http.StatusNotFound, code)
	assert.Empty(t, f.kidsOf(t, f.twin.ID), "another tenant moved the rows")
	assert.Empty(t, f.queued(t), "another tenant queued a delete")

	// Its own tenant does.
	own := &tenant.Scope{ProviderID: 5, Slug: "sahibi", StorageIDs: []int64{f.st.ID}}
	code, body = heldCall(t, f.th.HeldList, heldReq(http.MethodGet, "/api/admin/trash/held", "", own))
	require.Equal(t, http.StatusOK, code, body)
	assert.EqualValues(t, 1, body["total"])
}
