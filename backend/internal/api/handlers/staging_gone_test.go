package handlers_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/filebody"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

const browserAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"

func (f *stagedFixture) getAs(t *testing.T, at, accept, lang string, token ...string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, f.srv.URL+at, nil)
	require.NoError(t, err)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	req.Header.Set("Accept-Language", lang)
	for _, tok := range token {
		req.Header.Set("X-Filex-Token", tok)
	}
	resp, err := f.client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp, string(b)
}

// An upload that did not reach the storage and whose staged copy is gone has
// nothing to serve. Every door says that and what to do, in the reader's
// language; none names the staging session or a server path.
//
// Break: answer err.Error() in writeStagingGone, or take refusalsAsPage off
// listVuefinder or Read.
func TestStagingGone_IsSaidOnEveryDoor(t *testing.T) {
	f := newStagedFixture(t)
	n := f.seedUnstoredFile(t, "rapor.txt", model.TransferStateFailed, 5000, time.Now(), nil, nil)
	doors := map[string]string{
		"preview":  "/api/files/manager?action=preview&path=main://rapor.txt",
		"download": "/api/files/manager?action=download&path=main://rapor.txt",
		"by id":    "/api/files/read?id=" + strconv.FormatInt(n.ID, 10),
		"agent":    "/api/ai/download?path=main://rapor.txt",
	}
	admin, err := f.store.GetUserByEmail(context.Background(), f.adminEml)
	require.NoError(t, err)
	agent := issueToken(t, f.store, admin.ID, "read", nil)
	said := apierr.Text("en", "staging_gone", nil)
	require.NotEmpty(t, said)
	for name, at := range doors {
		t.Run(name, func(t *testing.T) {
			var keys []string
			if name == "agent" {
				keys = []string{agent}
			}
			resp, body := f.getAs(t, at, "", "en", keys...)
			require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode, body)
			assert.NotContains(t, body, "staging session")
			assert.NotContains(t, body, "filebody")
			var got map[string]any
			require.NoError(t, json.Unmarshal([]byte(body), &got), body)
			assert.Equal(t, "STAGING_GONE", got["code"])
			if name == "agent" {
				assert.Equal(t, said, got["error"])
				return
			}
			assert.Equal(t, "staging_gone", got["error"])
			assert.Equal(t, said, got["message"])

			// A browser that went there gets a page, not the envelope.
			page, html := f.getAs(t, at, browserAccept, "en")
			assert.Equal(t, http.StatusServiceUnavailable, page.StatusCode)
			assert.Contains(t, page.Header.Get("Content-Type"), "text/html")
			assert.Contains(t, html, said)
			assert.NotContains(t, html, "STAGING_GONE")
		})
	}
}

// Any refusal of a file is a page to a browser and the same JSON as ever to a
// program; the file itself is untouched.
func TestRefusedDownload_IsAPageOnlyToABrowser(t *testing.T) {
	f := newStagedFixture(t)
	resp, body := f.getAs(t, "/api/files/manager?action=download&path=main://yok.txt", browserAccept, "en")
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	assert.Contains(t, body, srvtext.Text("en", "server.error.file_not_there", nil))
	resp, body = f.getAs(t, "/api/files/manager?action=download&path=main://yok.txt", "", "en")
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	assert.JSONEq(t, `{"error":"not found"}`, body)

	status, raw := uploadMultipart(t, f.client, f.srv.URL+"/api/files/manager?action=upload", "main://", "var.txt", "0123456789")
	require.Equal(t, http.StatusOK, status, "%s", raw)
	resp, body = f.getAs(t, "/api/files/manager?action=download&path=main://var.txt", browserAccept, "en")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "0123456789", body)
}

// Somebody whose session ended opens a download link they had: the sign-in
// layer answers before any handler does, and that is a page too. Data
// addresses keep their JSON for everybody.
//
// Break: take RefusedDocumentPage off the group in routes.go.
func TestRefusedDownload_SignedOutIsAPageToo(t *testing.T) {
	f := newStagedFixture(t)
	f.client = &http.Client{}
	said := srvtext.Text("tr", "server.error.unauthorized", nil)
	require.NotEmpty(t, said)
	for _, at := range []string{
		"/api/files/manager?action=download&path=main://var.txt",
		"/api/files/manager?action=preview&path=main://var.txt",
		"/api/files/read?id=1&download=1",
		"/api/files/pdf/var.pdf?path=main://var.pdf",
	} {
		resp, body := f.getAs(t, at, browserAccept, "tr")
		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, at)
		assert.Contains(t, resp.Header.Get("Content-Type"), "text/html", at)
		assert.Contains(t, body, said, at)
		resp, body = f.getAs(t, at, "", "tr")
		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, at)
		assert.JSONEq(t, `{"error":"unauthorized"}`, body, at)
	}
	_, body := f.getAs(t, "/api/files/manager?action=index&path=main://", browserAccept, "tr")
	assert.JSONEq(t, `{"error":"unauthorized"}`, body)
}

// A visitor of a link can neither upload the file again nor read where filex
// kept it: they are told to say so to whoever sent the link.
func TestStagingGone_OnALinkTellsTheVisitorWhomToAsk(t *testing.T) {
	f := newTransferFixture(t)
	n := f.seedUnstoredFile(t, "rapor.txt", model.TransferStateFailed, 5000, time.Now(), nil, nil)
	at := "/s/" + f.shareToken(t, n.ID)
	for _, lang := range []string{"tr", "en"} {
		said := srvtext.Text(lang, "server.public.err_unavailable_body", nil)
		for _, accept := range []string{browserAccept, ""} {
			resp, body := f.getAs(t, at, accept, lang)
			assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
			assert.Contains(t, body, said, lang)
			assert.NotContains(t, body, "staging session")
			assert.Equal(t, accept != "", strings.Contains(resp.Header.Get("Content-Type"), "text/html"))
		}
	}
}

// A queued job that met such a file (a copy, an archive) is said by its code.
func TestStagingGone_CarriesItsCode(t *testing.T) {
	code, _ := apierr.CodeOf(filebody.ErrStagingGone)
	assert.Equal(t, "staging_gone", code)
}
