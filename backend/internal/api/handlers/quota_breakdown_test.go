package handlers_test

// Storage space (GitHub #212): what fills a quota, the open uploads, and an
// administrator ending one - whose they may see, what a cancel leaves behind,
// and that a commit under way is never cut.

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/quotastore"
)

func uploadIDs(body map[string]any) []string {
	out := []string{}
	rows, _ := body["uploads"].([]any)
	for _, r := range rows {
		out = append(out, r.(map[string]any)["id"].(string))
	}
	return out
}

func TestStorageSpace_EachAdministratorSeesTheirOwn(t *testing.T) {
	f := newMTFix(t, true)
	ctx := context.Background()
	asA := quotastore.WithOwner(ctx, f.UserA)
	n, err := f.Store.CreateNode(asA, &model.Node{StorageID: f.StA.ID, Name: "a.txt", Path: "/a.txt", PathHash: "qa", StorageKey: "/a.txt", Type: model.NodeTypeFile, Size: 700})
	require.NoError(t, err)
	_, err = f.Store.CreateNode(quotastore.WithOwner(ctx, f.UserB), &model.Node{StorageID: f.StB.ID, Name: "b.txt", Path: "/b.txt", PathHash: "qb", StorageKey: "/b.txt", Type: model.NodeTypeFile, Size: 90})
	require.NoError(t, err)
	_, err = f.Store.CreateNodeVersion(ctx, &model.NodeVersion{NodeID: n.ID, VersionN: 1, StorageKey: "v", Size: 33})
	require.NoError(t, err)
	upA := mtStagedBegin(t, f, f.A, "alpha://docs", "a-part.bin", 5000)
	upB := mtStagedBegin(t, f, f.B, "bravo://docs", "b-part.bin", 6000)

	const parts, uploads = "/api/admin/quota/breakdown", "/api/admin/quota/uploads"
	tenantQ := func(id int64) string { return "?tenant=" + strconv.FormatInt(id, 10) }

	code, own := doJSON(t, f.AdminA, http.MethodGet, f.URL+parts, nil)
	require.Equal(t, http.StatusOK, code, "%v", own)
	assert.Equal(t, "tenant", own["scope"])
	assert.EqualValues(t, 700, own["used_bytes"])
	assert.EqualValues(t, 5000, own["pending_bytes"])
	assert.EqualValues(t, 5700, own["counted_bytes"])
	assert.EqualValues(t, 33, own["version_bytes"])
	assert.NotContains(t, own, "unowned_bytes", "a figure about the whole server")
	code, me := doJSON(t, f.AdminA, http.MethodGet, f.URL+"/api/files/quota/me", nil)
	require.Equal(t, http.StatusOK, code)
	mine := me["tenant"].(map[string]any)
	assert.Equal(t, mine["used_bytes"], own["used_bytes"], "the figure the quota line shows")
	assert.Equal(t, mine["pending_bytes"], own["pending_bytes"])

	code, list := doJSON(t, f.AdminA, http.MethodGet, f.URL+uploads, nil)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, []string{upA}, uploadIDs(list))
	assert.EqualValues(t, 1, list["total"])
	row := list["uploads"].([]any)[0].(map[string]any)
	assert.Equal(t, "alpha", row["storage_name"])
	assert.Equal(t, "/docs/a-part.bin", row["path"])
	assert.EqualValues(t, 5000, row["reserved_bytes"])
	assert.EqualValues(t, 0, row["received_bytes"])
	assert.NotEmpty(t, row["cleanup_at"])
	assert.EqualValues(t, 86400, list["idle_ttl_seconds"])

	// Another tenant: not there, whichever way it is asked.
	for _, path := range []string{parts, uploads} {
		code, body := doJSON(t, f.AdminA, http.MethodGet, f.URL+path+tenantQ(f.ProvB), nil)
		assert.Equal(t, http.StatusNotFound, code, "%s: %v", path, body)
		missing, gone := doJSON(t, f.AdminA, http.MethodGet, f.URL+path+"?tenant=999999", nil)
		assert.Equal(t, code, missing)
		assert.Equal(t, body, gone, "the two are not told apart")
	}
	code, foreign := doJSON(t, f.AdminA, http.MethodDelete, f.URL+uploads+"/"+upB, nil)
	assert.Equal(t, http.StatusNotFound, code)
	_, unknown := doJSON(t, f.AdminA, http.MethodDelete, f.URL+uploads+"/11111111-2222-3333-4444-555555555555", nil)
	assert.Equal(t, foreign, unknown, "another tenant's upload answers as one that does not exist")
	_, err = f.Store.GetStagedUpload(ctx, upB)
	require.NoError(t, err, "bravo's upload was touched")

	// A person of the tenant is no administrator.
	for method, path := range map[string]string{http.MethodGet: parts, http.MethodDelete: uploads + "/" + upA} {
		code, _ := doJSON(t, f.A, method, f.URL+path, nil)
		assert.Equal(t, http.StatusForbidden, code, "%s %s", method, path)
	}

	// The platform operator: all of it, or one tenant.
	_, all := doJSON(t, f.Super, http.MethodGet, f.URL+uploads, nil)
	assert.ElementsMatch(t, []string{upA, upB}, uploadIDs(all))
	_, server := doJSON(t, f.Super, http.MethodGet, f.URL+parts, nil)
	assert.Equal(t, "server", server["scope"])
	assert.EqualValues(t, 790, server["used_bytes"])
	assert.EqualValues(t, 11000, server["pending_bytes"])
	_, one := doJSON(t, f.Super, http.MethodGet, f.URL+parts+tenantQ(f.ProvB), nil)
	assert.EqualValues(t, 90, one["used_bytes"])
	_, ofB := doJSON(t, f.Super, http.MethodGet, f.URL+uploads+tenantQ(f.ProvB), nil)
	assert.Equal(t, []string{upB}, uploadIDs(ofB))
}

// The uploader is the tenant's, the storage went to another one meanwhile:
// the upload is still theirs to end, what is on that storage is not theirs to
// read - in the list or in the audit log.
func TestStorageSpace_AStorageMovedAwayIsNotNamed(t *testing.T) {
	f := newMTFix(t, true)
	ctx := context.Background()
	id := mtStagedBegin(t, f, f.A, "alpha://secret-folder", "part.bin", 5000)
	require.NoError(t, f.Store.UnlinkProviderStorage(ctx, f.ProvA, f.StA.ID))
	require.NoError(t, f.Store.LinkProviderStorage(ctx, f.ProvB, f.StA.ID))

	_, list := doJSON(t, f.AdminA, http.MethodGet, f.URL+"/api/admin/quota/uploads", nil)
	require.Equal(t, []string{id}, uploadIDs(list))
	row := list["uploads"].([]any)[0].(map[string]any)
	assert.Empty(t, row["storage_name"])
	assert.Empty(t, row["path"])
	code, out := doJSON(t, f.AdminA, http.MethodDelete, f.URL+"/api/admin/quota/uploads/"+id, nil)
	require.Equal(t, http.StatusOK, code, "%v", out)
	rows, err := f.Store.ListAuditRecent(ctx, 20)
	require.NoError(t, err)
	for _, r := range rows {
		raw, _ := json.Marshal(r)
		assert.NotContains(t, string(raw), "secret-folder")
	}
}

func TestStorageSpace_SingleTenantIsTheWholeServer(t *testing.T) {
	f := newMTFix(t, false)
	id := mtStagedBegin(t, f, f.A, "alpha://docs", "part.bin", 5000)
	code, b := doJSON(t, f.AdminA, http.MethodGet, f.URL+"/api/admin/quota/breakdown", nil)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "server", b["scope"])
	assert.EqualValues(t, 5000, b["pending_bytes"])
	code, _ = doJSON(t, f.AdminA, http.MethodGet, f.URL+"/api/admin/quota/breakdown?tenant=1", nil)
	assert.Equal(t, http.StatusConflict, code)
	code, _ = doJSON(t, f.AdminA, http.MethodDelete, f.URL+"/api/admin/quota/uploads/"+id, nil)
	assert.Equal(t, http.StatusOK, code)
}

func (f *stagedFixture) adminCancel(t *testing.T, id string) (int, map[string]any) {
	t.Helper()
	return doJSON(t, f.client, http.MethodDelete, f.srv.URL+"/api/admin/quota/uploads/"+id, nil)
}

func TestUploadCancel_FreesTheSpaceAndEndsTheUpload(t *testing.T) {
	f := newStagedFixture(t)
	ctx := context.Background()
	const chunk, total = 4096, 10000
	body := randomBytes(total)
	require.NoError(t, f.store.SetUserQuota(ctx, f.userID, total))
	begin := func(name string) (int, string) {
		code, out := f.begin(t, map[string]any{"path": "main://", "name": name, "size": total, "chunk_size": chunk})
		id, _ := out["id"].(string)
		return code, id
	}
	code, id := begin("first.bin")
	require.Equal(t, http.StatusOK, code)
	code, _ = f.putChunk(t, id, 0, chunk, total, body[:chunk])
	require.Equal(t, http.StatusOK, code)
	_, list := doJSON(t, f.client, http.MethodGet, f.srv.URL+"/api/admin/quota/uploads", nil)
	row := list["uploads"].([]any)[0].(map[string]any)
	assert.EqualValues(t, chunk, row["received_bytes"])
	assert.EqualValues(t, total, row["reserved_bytes"])
	code, _ = begin("second.bin")
	require.Equal(t, http.StatusRequestEntityTooLarge, code, "the first upload holds the whole quota")
	_, before := doJSON(t, f.client, http.MethodGet, f.srv.URL+"/api/admin/quota/breakdown", nil)
	require.EqualValues(t, total, before["pending_bytes"])

	code, out := f.adminCancel(t, id)
	require.Equal(t, http.StatusOK, code, "%v", out)
	assert.EqualValues(t, total, out["released_bytes"])

	_, after := doJSON(t, f.client, http.MethodGet, f.srv.URL+"/api/admin/quota/breakdown", nil)
	assert.EqualValues(t, 0, after["pending_bytes"], "the figure on the page, not one from before the cancel")
	_, err := os.Stat(filepath.Join(f.dataDir, "uploads", id))
	assert.True(t, os.IsNotExist(err), "what had arrived is still on the disk")
	code, _ = f.putChunk(t, id, chunk, chunk, total, body[chunk:2*chunk])
	assert.Equal(t, http.StatusNotFound, code, "a cancelled upload took another part")
	code, _ = f.commit(t, id)
	assert.Equal(t, http.StatusNotFound, code)
	code, _ = f.adminCancel(t, id)
	assert.Equal(t, http.StatusNotFound, code)
	code, _ = begin("second.bin")
	assert.Equal(t, http.StatusOK, code, "the space is free at once")

	rows, err := f.store.ListAuditRecent(ctx, 20)
	require.NoError(t, err)
	found := 0
	for _, r := range rows {
		if r.Action != "upload.cancel" {
			continue
		}
		found++
		raw, _ := json.Marshal(r)
		for _, want := range []string{id, "first.bin", `"upload"`, "received_bytes", "owner"} {
			assert.Contains(t, string(raw), want)
		}
	}
	assert.Equal(t, 1, found, "one row for the one cancel; the refused ones wrote none")
}

func TestUploadCancel_RefusesOneThatIsStoredOrAFile(t *testing.T) {
	f := newStagedFixture(t)
	ctx := context.Background()
	for state, want := range map[string]string{model.StagedUploadCommitting: "upload_being_stored", model.StagedUploadFailed: "upload_already_file"} {
		_, out := f.begin(t, map[string]any{"path": "main://", "name": state + ".bin", "size": 5000})
		id := out["id"].(string)
		require.NoError(t, f.store.UpdateStagedUploadState(ctx, id, state, ""))
		code, body := f.adminCancel(t, id)
		assert.Equal(t, http.StatusConflict, code)
		assert.Equal(t, want, body["error"])
		assert.NotEmpty(t, body["message"], "a sentence, not a bare code")
		_, err := f.store.GetStagedUpload(ctx, id)
		assert.NoError(t, err)
		_, err = os.Stat(filepath.Join(f.dataDir, "uploads", id))
		assert.NoError(t, err, "its bytes are being read")
	}
}

// cancelMeanwhileStore is another instance on the database: it cancels the
// upload after this one judged the commit and before it writes the file.
type cancelMeanwhileStore struct {
	db.Store
	on atomic.Bool
}

func (s *cancelMeanwhileStore) PublishStagedUpload(ctx context.Context, id string, node int64) (bool, error) {
	if s.on.Load() {
		if _, err := s.Store.CancelStagedUpload(ctx, id); err != nil {
			return false, err
		}
	}
	return s.Store.PublishStagedUpload(ctx, id, node)
}

func TestUploadCancel_ACommitOnAnotherInstanceWritesNoFile(t *testing.T) {
	var other *cancelMeanwhileStore
	f := newStagedFixtureWith(t, func(d *api.Deps) {
		other = &cancelMeanwhileStore{Store: d.Store}
		d.Store = other
	})
	body := randomBytes(5000)
	_, out := f.begin(t, map[string]any{"path": "main://", "name": "late.bin", "size": len(body), "chunk_size": 8192})
	id := out["id"].(string)
	code, _ := f.putChunk(t, id, 0, 5000, 5000, body)
	require.Equal(t, http.StatusOK, code)
	other.on.Store(true)
	code, answer := f.commit(t, id)
	assert.Equal(t, http.StatusNotFound, code, "%v", answer)
	assert.Equal(t, "upload not found", answer["error"])
	var files int
	list, err := f.store.AllNodesForIndex(context.Background())
	require.NoError(t, err)
	for _, n := range list {
		if n.Name == "late.bin" {
			files++
		}
	}
	assert.Zero(t, files, "a file with no bytes is listed")
	used, _, err := f.store.GetUserUsage(context.Background(), f.userID)
	require.NoError(t, err)
	assert.Zero(t, used, "a file that was never written is counted")
}

// The commit and the cancel at the same moment, on this instance: the file
// lands whole and the cancel is refused, or the cancel wins and there is none.
func TestUploadCancel_RacesTheCommit(t *testing.T) {
	f := newStagedFixture(t)
	body := randomBytes(20000)
	size := int64(len(body))
	stored, cancelled := 0, 0
	for i := 0; i < 20; i++ {
		name := "race-" + strconv.Itoa(i) + ".bin"
		_, out := f.begin(t, map[string]any{"path": "main://", "name": name, "size": size, "chunk_size": 32768})
		id := out["id"].(string)
		code, _ := f.putChunk(t, id, 0, size, size, body)
		require.Equal(t, http.StatusOK, code)
		var commitCode, cancelCode int
		var commit map[string]any
		var wg sync.WaitGroup
		wg.Add(2)
		// Even rounds give the cancel up to 20 ms, odd rounds the commit, so
		// both orders and the moments between them are met on any machine.
		late := time.Duration(i) * time.Millisecond
		go func() {
			defer wg.Done()
			if i%2 == 0 {
				time.Sleep(late)
			}
			commitCode, commit = f.commit(t, id)
		}()
		go func() {
			defer wg.Done()
			if i%2 != 0 {
				time.Sleep(late)
			}
			cancelCode, _ = f.adminCancel(t, id)
		}()
		wg.Wait()
		onDisk := filepath.Join(f.rootDir, name)
		switch {
		case commitCode == http.StatusAccepted:
			stored++
			require.Contains(t, []int{http.StatusConflict, http.StatusNotFound}, cancelCode, "round %d", i)
			require.Equal(t, "ok", f.waitForOp(t, num(commit["op_id"])))
			got, err := os.ReadFile(onDisk)
			require.NoError(t, err)
			require.Equal(t, sha256Hex(body), sha256Hex(got), "round %d", i)
		case cancelCode == http.StatusOK:
			cancelled++
			require.Equal(t, http.StatusNotFound, commitCode, "round %d: %v", i, commit)
			_, err := os.Stat(onDisk)
			require.True(t, os.IsNotExist(err), "round %d", i)
		default:
			t.Fatalf("round %d: neither won: commit %d %v, cancel %d", i, commitCode, commit, cancelCode)
		}
	}
	t.Logf("%d stored, %d cancelled", stored, cancelled)
	assert.NotZero(t, stored, "the race only ever went one way")
	assert.NotZero(t, cancelled, "the race only ever went one way")
}

func TestStorageSpace_TheAIDoorIsTheSame(t *testing.T) {
	f := newMTFix(t, true)
	ctx := context.Background()
	upA := mtStagedBegin(t, f, f.A, "alpha://docs", "a.bin", 5000)
	upB := mtStagedBegin(t, f, f.B, "bravo://docs", "b.bin", 6000)
	admin, err := f.Store.GetUserByEmail(ctx, "admin@alpha.test")
	require.NoError(t, err)
	tok := issueToken(t, f.Store, admin.ID, "mcp,admin", nil)

	isErr, sc, text := mcpToolCall(t, f.URL, tok, "admin_quota_breakdown", map[string]any{})
	require.False(t, isErr, text)
	assert.EqualValues(t, 5000, toolResult(t, sc)["pending_bytes"])
	isErr, _, text = mcpToolCall(t, f.URL, tok, "admin_quota_breakdown", map[string]any{"tenant": f.ProvB})
	assert.True(t, isErr, text)
	isErr, sc, text = mcpToolCall(t, f.URL, tok, "admin_uploads_list", map[string]any{"sort": "total_bytes", "dir": "desc", "limit": 10})
	require.False(t, isErr, text)
	assert.Equal(t, []string{upA}, uploadIDs(toolResult(t, sc)))
	isErr, _, text = mcpToolCall(t, f.URL, tok, "admin_upload_cancel", map[string]any{"id": upB})
	assert.True(t, isErr, text)
	assert.Contains(t, text, "upload not found")
	isErr, _, text = mcpToolCall(t, f.URL, tok, "admin_upload_cancel", map[string]any{"id": upA})
	require.False(t, isErr, text)
	_, own := doJSON(t, f.AdminA, http.MethodGet, f.URL+"/api/admin/quota/breakdown", nil)
	assert.EqualValues(t, 0, own["pending_bytes"], "the panel's figure forgot the cancelled upload too")
	assert.Contains(t, auditActions(t, f.Store), "ai.upload.cancel")

	req, err := http.NewRequest(http.MethodGet, f.URL+"/api/ai/admin/quota/uploads", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}
