package handlers_test

/* #240 - a file dragged from a share link's page to the desktop.

   The page puts the file's address in the drag (`DownloadURL`, Chromium), and
   the browser's download stack fetches it on the drop and saves whatever it is
   answered under the file's name. So the address the page drags must be one
   that either serves the file, counted against the link's download limit, or
   fails - never a page:

     - a PIN link is dragged with its unlock cookie and nothing else: the PIN
       never rides in the address. Without the cookie the answer is 401, not
       the PIN form (which a drop would have saved as "report.pdf");
     - a folder's archive is dragged as `?zip=wait`, which waits for the
       archive and serves it, not the "preparing" page;
     - every drop is a download: it takes one off the limit, and a link whose
       limit is spent answers an error. */

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/sharezip"
	"github.com/brf-tech/filex/backend/internal/storage"
)

type dragFixture struct {
	h     *handlers.Share
	svc   *share.Service
	store db.Store
	file  *model.Share // report.txt, PIN 1234
	dir   *model.Share // the folder "drop", PIN 1234
	cap1  *model.Share // report.txt again, no PIN, one download
}

func newDragFixture(t *testing.T) dragFixture {
	t.Helper()
	ctx := context.Background()
	_, store, drv, st, _ := newMutateFixture(t)
	resolver := func(int64) (storage.Driver, error) { return drv, nil }

	const body = "dragged payload\n"
	require.NoError(t, drv.Write(ctx, "report.txt", strings.NewReader(body), int64(len(body))))
	require.NoError(t, drv.Mkdir(ctx, "drop"))
	require.NoError(t, drv.Write(ctx, "drop/a.txt", strings.NewReader(body), int64(len(body))))
	fileNode, err := store.CreateNode(ctx, &model.Node{
		StorageID: st.ID, Name: "report.txt", Path: "/report.txt",
		PathHash: mutTestPathHash(st.ID, "/report.txt"), Type: model.NodeTypeFile, Size: int64(len(body)),
	})
	require.NoError(t, err)
	dirNode, err := store.CreateNode(ctx, &model.Node{
		StorageID: st.ID, Name: "drop", Path: "drop",
		PathHash: mutTestPathHash(st.ID, "drop"), Type: model.NodeTypeDirectory,
	})
	require.NoError(t, err)

	svc := share.NewService(store)
	file, err := svc.Create(ctx, share.CreateOpts{NodeID: fileNode.ID, PIN: "1234"})
	require.NoError(t, err)
	dir, err := svc.Create(ctx, share.CreateOpts{NodeID: dirNode.ID, PIN: "1234"})
	require.NoError(t, err)
	one := 1
	cap1, err := svc.Create(ctx, share.CreateOpts{NodeID: fileNode.ID, MaxDownloads: &one})
	require.NoError(t, err)

	return dragFixture{
		h:     handlers.NewShare(svc, store, resolver, "", sharezip.New(zipCacheDir(t))),
		svc:   svc,
		store: store,
		file:  file,
		dir:   dir,
		cap1:  cap1,
	}
}

// dragGet asks the link the way the browser's download stack does after a
// drop: a GET of the dragged address, with the page's cookie when it has one.
func dragGet(f dragFixture, sh *model.Share, query string, unlocked bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", "/s/"+sh.Token+query, nil)
	if unlocked {
		req.AddCookie(&http.Cookie{Name: share.CookieName(sh.Token), Value: f.svc.MintUnlock(sh.Token)})
	}
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("token", sh.Token)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()
	f.h.HandleDownload(rec, req)
	return rec
}

func downloadsOf(t *testing.T, f dragFixture, sh *model.Share) int {
	t.Helper()
	got, err := f.store.GetShareByToken(context.Background(), sh.Token)
	require.NoError(t, err)
	return got.DownloadCount
}

func TestShareDrag_PINLinkWithoutItsCookieIsAnErrorNotTheForm(t *testing.T) {
	f := newDragFixture(t)

	rec := dragGet(f, f.file, "?download=1&drag=1", false)
	require.Equal(t, http.StatusUnauthorized, rec.Code, "a drop with no unlock must fail, body %q", rec.Body.String())
	require.NotContains(t, strings.ToLower(rec.Body.String()), "<form", "the PIN form would be saved under the file's name")
	require.NotContains(t, rec.Body.String(), "dragged payload")

	rec = dragGet(f, f.dir, "?zip=wait&drag=1", false)
	require.Equal(t, http.StatusUnauthorized, rec.Code, "the folder's archive too, body %q", rec.Body.String())
	require.NotContains(t, strings.ToLower(rec.Body.String()), "<form")

	require.Equal(t, 0, downloadsOf(t, f, f.file), "a refused drop costs nothing")
	require.Equal(t, 0, downloadsOf(t, f, f.dir))

	// A person who follows the plain download link still gets the form.
	rec = dragGet(f, f.file, "?download=1", false)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, strings.ToLower(rec.Body.String()), "<form")
}

func TestShareDrag_PINLinkWithItsCookieServesTheFile_CountedOnce(t *testing.T) {
	f := newDragFixture(t)

	rec := dragGet(f, f.file, "?download=1&drag=1", true)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "dragged payload\n", rec.Body.String())
	require.Contains(t, rec.Header().Get("Content-Disposition"), "report.txt")
	require.Equal(t, 1, downloadsOf(t, f, f.file))

	// The folder's archive: waited for, then served - never the wait page.
	rec = dragGet(f, f.dir, "?zip=wait&drag=1", true)
	require.Equal(t, http.StatusOK, rec.Code, "body %q", rec.Body.String())
	require.Equal(t, "application/zip", rec.Header().Get("Content-Type"))
	require.True(t, strings.HasPrefix(rec.Body.String(), "PK"), "a zip, not a page")
	require.Contains(t, rec.Header().Get("Content-Disposition"), "drop.zip")
	require.Equal(t, 1, downloadsOf(t, f, f.dir))
}

func TestShareDrag_EveryDropIsADownload_ASpentLinkFails(t *testing.T) {
	f := newDragFixture(t)

	rec := dragGet(f, f.cap1, "?download=1&drag=1", false)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "dragged payload\n", rec.Body.String())
	require.Equal(t, 1, downloadsOf(t, f, f.cap1))

	rec = dragGet(f, f.cap1, "?download=1&drag=1", false)
	require.GreaterOrEqual(t, rec.Code, 400, "the second drop of a one-download link must fail, got %d", rec.Code)
	require.NotContains(t, rec.Body.String(), "dragged payload")
	require.Equal(t, 1, downloadsOf(t, f, f.cap1))
}
