package handlers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

type opFlags struct {
	ID        int64  `json:"id"`
	Status    string `json:"status"`
	Transfer  bool   `json:"transfer"`
	CanPause  bool   `json:"can_pause"`
	CanResume bool   `json:"can_resume"`
	CanRetry  bool   `json:"can_retry"`
}

// Every door that answers an op says what THIS caller may do with it: the
// tray draws its pause, resume and retry buttons from it. Resume and retry
// are the submitter's alone (an administrator who sees the row is answered
// 403 for them), pause is anyone's who sees the row, as Cancel is.
func TestOpsHTTP_ControlFlagsAreTheCallers(t *testing.T) {
	f := newCrossHTTPFixture(t, false)
	ctx := context.Background()
	mkUser := func(email, role string) *model.User {
		u, err := f.oh.Store.CreateUser(ctx, email, "x", role, "en", "UTC")
		require.NoError(t, err)
		return u
	}
	asOwner := auth.WithUser(ctx, mkUser("owner@example.test", model.RoleUser))
	asAdmin := auth.WithUser(ctx, mkUser("admin@example.test", model.RoleAdmin))
	asOther := auth.WithUser(ctx, mkUser("other@example.test", model.RoleUser))

	op, err := f.svc.SubmitTo(asOwner, ops.OpCopy, f.stA.ID, f.stB.ID, []string{"missing"}, "/")
	require.NoError(t, err)
	local, err := f.svc.SubmitTo(asOwner, ops.OpCopy, f.stA.ID, f.stA.ID, []string{"missing"}, "elsewhere/")
	require.NoError(t, err)

	router := chi.NewRouter()
	router.Get("/", f.oh.List)
	router.Get("/{id}", f.oh.Status)
	router.Post("/{id}/pause", f.oh.Pause)
	router.Post("/{id}/resume", f.oh.Resume)
	call := func(ctx context.Context, method, path string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, method, path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		return rec
	}
	get := func(ctx context.Context, id int64) opFlags {
		t.Helper()
		rec := call(ctx, http.MethodGet, "/"+strconv.FormatInt(id, 10))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var v opFlags
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &v))
		return v
	}
	listed := func(ctx context.Context, id int64) opFlags {
		t.Helper()
		rec := call(ctx, http.MethodGet, "/")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body struct {
			Ops []opFlags `json:"ops"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		for _, row := range body.Ops {
			if row.ID == id {
				return row
			}
		}
		t.Fatalf("op %d not listed", id)
		return opFlags{}
	}
	control := func(ctx context.Context, action string, want int) opFlags {
		t.Helper()
		rec := call(ctx, http.MethodPost, "/"+strconv.FormatInt(op.ID, 10)+"/"+action)
		require.Equal(t, want, rec.Code, rec.Body.String())
		var body struct {
			Op opFlags `json:"op"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return body.Op
	}

	// Queued: the submitter and an administrator may pause it, nobody resume
	// or retry it; another user does not see it at all.
	require.Equal(t, opFlags{ID: op.ID, Status: ops.StatusPending, Transfer: true, CanPause: true}, get(asOwner, op.ID))
	require.Equal(t, opFlags{ID: op.ID, Status: ops.StatusPending, Transfer: true, CanPause: true}, get(asAdmin, op.ID))
	require.Equal(t, http.StatusNotFound, call(asOther, http.MethodGet, "/"+strconv.FormatInt(op.ID, 10)).Code)
	require.Equal(t, opFlags{ID: local.ID, Status: ops.StatusPending}, get(asOwner, local.ID), "a same-storage copy is no transfer")

	// The administrator pauses it; resuming is the submitter's.
	paused := control(asAdmin, "pause", http.StatusOK)
	require.Equal(t, opFlags{ID: op.ID, Status: ops.StatusPaused, Transfer: true}, paused, "the administrator is not offered Resume")
	require.Equal(t, opFlags{ID: op.ID, Status: ops.StatusPaused, Transfer: true, CanResume: true}, listed(asOwner, op.ID))
	require.Equal(t, opFlags{ID: op.ID, Status: ops.StatusPaused, Transfer: true}, listed(asAdmin, op.ID))
	control(asAdmin, "resume", http.StatusForbidden)
	resumed := control(asOwner, "resume", http.StatusOK)
	require.Equal(t, opFlags{ID: op.ID, Status: ops.StatusPending, Transfer: true, CanPause: true}, resumed)

	// Failed: retrying is the submitter's too.
	f.drain(t)
	require.Equal(t, opFlags{ID: op.ID, Status: ops.StatusFailed, Transfer: true, CanRetry: true}, get(asOwner, op.ID))
	require.Equal(t, opFlags{ID: op.ID, Status: ops.StatusFailed, Transfer: true}, get(asAdmin, op.ID))
	require.Equal(t, opFlags{ID: op.ID, Status: ops.StatusFailed, Transfer: true}, listed(asAdmin, op.ID))
}

// A copy into another storage that the catalogue knows the size of, and that
// would put the person over their quota, is refused when it is asked for:
// not part-way through, with half of it written.
func TestOpsHTTP_TransferRefusedOverQuotaAtSubmit(t *testing.T) {
	f := newCrossHTTPFixture(t, false)
	ctx := context.Background()
	u, err := f.oh.Store.CreateUser(ctx, "full@example.test", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	require.NoError(t, f.oh.Store.SetUserQuota(ctx, u.ID, 10))
	body := strings.Repeat("z", 100)
	require.NoError(t, os.WriteFile(filepath.Join(f.rootA, "big.bin"), []byte(body), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(f.rootA, "small.bin"), []byte("z"), 0o644))
	for name, size := range map[string]int64{"big.bin": 100, "small.bin": 1} {
		_, err = f.oh.Store.CreateNode(ctx, &model.Node{
			StorageID: f.stA.ID, Name: name, Path: name, PathHash: pathkey.Hash(f.stA.ID, name),
			Type: model.NodeTypeFile, Size: size,
		})
		require.NoError(t, err)
	}
	post := func(verb string, sources ...string) *httptest.ResponseRecorder {
		t.Helper()
		buf, err := json.Marshal(map[string]any{"source": sources, "target": "beta://"})
		require.NoError(t, err)
		r := httptest.NewRequestWithContext(auth.WithUser(ctx, u), http.MethodPost, "/api/files/"+verb, bytes.NewReader(buf))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		if verb == "move" {
			f.oh.SubmitMove(rec, r)
		} else {
			f.oh.SubmitCopy(rec, r)
		}
		return rec
	}

	rec := post("copy", "alpha://big.bin")
	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "QUOTA_EXCEEDED")
	list, err := f.svc.ListFor(ctx, "", ops.Viewer{All: true})
	require.NoError(t, err)
	require.Empty(t, list, "nothing was queued")

	rec = post("copy", "alpha://small.bin")
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	rec = post("move", "alpha://big.bin")
	require.Equal(t, http.StatusAccepted, rec.Code, "a move is asked file by file, as it runs: %s", rec.Body.String())
}

// A job the queue does not start by itself any more (the server kept dying
// under it) is resumed by whoever queued it or by an administrator, whatever
// its kind; nobody else, and not with a read-only key.
func TestOpsHTTP_AJobOnHoldIsResumedByItsOwnerOrAnAdministrator(t *testing.T) {
	f := newCrossHTTPFixture(t, false)
	ctx := context.Background()
	as := func(email, role string) context.Context {
		u, err := f.oh.Store.CreateUser(ctx, email, "x", role, "en", "UTC")
		require.NoError(t, err)
		return auth.WithUser(ctx, u)
	}
	asOwner, asAdmin, asOther := as("owner@example.test", model.RoleUser), as("admin@example.test", model.RoleAdmin), as("other@example.test", model.RoleUser)
	readOnly := auth.WithToken(asOwner, &model.APIToken{Scopes: "read"})
	router := chi.NewRouter()
	router.Get("/{id}", f.oh.Status)
	router.Post("/{id}/resume", f.oh.Resume)
	call := func(ctx context.Context, method string, id int64, action string) (int, opFlags) {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, method, "/"+strconv.FormatInt(id, 10)+action, nil))
		var v opFlags
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		return rec.Code, v
	}
	for name, destID := range map[string]int64{"within a storage": f.stA.ID, "between storages": f.stB.ID} {
		for who, caller := range map[string]context.Context{"owner": asOwner, "administrator": asAdmin} {
			t.Run(name+", "+who, func(t *testing.T) {
				op, err := f.svc.SubmitTo(asOwner, ops.OpCopy, f.stA.ID, destID, []string{"missing"}, "elsewhere/")
				require.NoError(t, err)
				_, err = f.db.ExecContext(ctx, `UPDATE pending_ops SET status='paused', error=? WHERE id=?`,
					apierr.Encode(ops.HeldCode, apierr.Params{"count": "5"}, "held"), op.ID)
				require.NoError(t, err)

				code, _ := call(asOther, http.MethodPost, op.ID, "/resume")
				require.Equal(t, http.StatusNotFound, code)
				code, _ = call(readOnly, http.MethodPost, op.ID, "/resume")
				require.Equal(t, http.StatusForbidden, code)
				_, seen := call(readOnly, http.MethodGet, op.ID, "")
				require.False(t, seen.CanResume)

				_, seen = call(caller, http.MethodGet, op.ID, "")
				require.True(t, seen.CanResume)
				require.False(t, seen.CanPause || seen.CanRetry)
				code, _ = call(caller, http.MethodPost, op.ID, "/resume")
				require.Equal(t, http.StatusOK, code)
				now, err := f.svc.Get(ctx, op.ID)
				require.NoError(t, err)
				require.Equal(t, ops.StatusPending, now.Status)
				require.Empty(t, now.Error)
				code, _ = call(caller, http.MethodPost, op.ID, "/resume")
				require.Equal(t, http.StatusConflict, code)
			})
		}
	}
}
