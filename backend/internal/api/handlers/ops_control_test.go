package handlers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
)

func TestOpsHTTP_TransferControls(t *testing.T) {
	f := newCrossHTTPFixture(t, false)
	ctx := context.Background()
	owner, err := f.oh.Store.CreateUser(ctx, "owner@example.test", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	ctx = auth.WithUser(ctx, owner)
	op, err := f.svc.SubmitTo(ctx, ops.OpCopy, f.stA.ID, f.stB.ID, []string{"missing"}, "/")
	require.NoError(t, err)
	router := chi.NewRouter()
	router.Post("/{id}/pause", f.oh.Pause)
	router.Post("/{id}/resume", f.oh.Resume)
	router.Post("/{id}/retry", f.oh.Retry)
	post := func(ctx context.Context, action string, want int) {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/"+strconv.FormatInt(op.ID, 10)+"/"+action, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		require.Equal(t, want, rec.Code, rec.Body.String())
	}
	post(auth.WithUser(ctx, &model.User{ID: owner.ID + 1, Role: model.RoleUser}), "pause", 404)
	post(ctx, "pause", 200)
	post(ctx, "retry", 409)
	post(ctx, "resume", 200)
	f.drain(t)
	failed, err := f.svc.Get(ctx, op.ID)
	require.NoError(t, err)
	require.Equal(t, ops.StatusFailed, failed.Status)
	post(ctx, "retry", 200)
	post(ctx, "retry", 409)
}
