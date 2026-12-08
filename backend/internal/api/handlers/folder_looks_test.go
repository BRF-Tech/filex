package handlers_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/folderlook"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// The pictures are served as pictures: an SVG opened by itself is a document
// in filex's origin, so the headers keep it inert (no script, nothing
// fetched, type not guessed) even though the explorer only ever paints it as
// a mask.
func requirePictureHeaders(t *testing.T, h http.Header) {
	t.Helper()
	require.Equal(t, "image/svg+xml", h.Get("Content-Type"))
	require.Equal(t, "nosniff", h.Get("X-Content-Type-Options"))
	csp := h.Get("Content-Security-Policy")
	require.Contains(t, csp, "default-src 'none'")
	require.Contains(t, csp, "sandbox")
	require.NotContains(t, csp, "script-src")
	require.Equal(t, "inline", h.Get("Content-Disposition"))
	require.Contains(t, h.Get("Cache-Control"), "immutable")
}

func TestFolderLookPictures_ServedInertAndOnlyToSignedInCallers(t *testing.T) {
	srv, client, store, _ := newThumbServer(t, false)
	_, email := testutil.SeedAdminUser(t, store)

	// Nobody signed in: refused.
	status, _, _ := getRaw(t, srv.URL+"/api/folder-looks/emblems/star.svg", nil)
	require.Equal(t, http.StatusUnauthorized, status)

	testutil.LoginAs(t, srv, client, email, "TestAdminPass!1")
	resp, err := client.Get(srv.URL + folderlook.IconURL(0, "star"))
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	requirePictureHeaders(t, resp.Header)

	// Asked by name alone (the picker): the same picture, inert the same
	// way, but not pinned for a year.
	resp, err = client.Get(srv.URL + "/api/folder-looks/emblems/star.svg")
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "image/svg+xml", resp.Header.Get("Content-Type"))
	require.NotContains(t, resp.Header.Get("Cache-Control"), "immutable")

	resp, err = client.Get(srv.URL + "/api/folder-looks/emblems/rocket.svg")
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusNotFound, resp.StatusCode)

	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="M0 0h1"/></svg>`)
	sha := folderlook.HashSVG(svg)
	require.NoError(t, store.PutFolderLookIcon(context.Background(), 0, sha, svg, 1))
	resp, err = client.Get(srv.URL + folderlook.IconURL(0, folderlook.SVGPrefix+sha))
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	requirePictureHeaders(t, resp.Header)

	for _, bad := range []string{
		"/api/folder-looks/icons/0/" + strings.Repeat("00", 32) + ".svg", // no such picture
		"/api/folder-looks/icons/0/" + sha,                               // no .svg
		"/api/folder-looks/icons/0/" + strings.ToUpper(sha) + ".svg",     // not a key
		"/api/folder-looks/icons/x/" + sha + ".svg",                      // not a tenant
	} {
		resp, err = client.Get(srv.URL + bad)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, http.StatusNotFound, resp.StatusCode, bad)
	}
}

// An uploaded picture is its tenant's: a person of another tenant is told
// 404 whatever sha they name, exactly as for a picture that does not exist.
func TestFolderLookPictures_AnotherTenantsPictureIsNotFound(t *testing.T) {
	srv, client, store, _ := newThumbServer(t, true)
	ctx := context.Background()
	minePID, _, _ := seedTenant(t, store, "globex", "admin@globex.test", false)
	theirsPID, _, _ := seedTenant(t, store, "initech", "admin@initech.test", false)
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle cx="12" cy="12" r="5"/></svg>`)
	sha := folderlook.HashSVG(svg)
	require.NoError(t, store.PutFolderLookIcon(ctx, minePID, sha, svg, 1))
	require.NoError(t, store.PutFolderLookIcon(ctx, theirsPID, sha, svg, 1))

	seedUserIn(t, store, minePID, "user@globex.test")
	testutil.LoginAs(t, srv, client, "user@globex.test", xtUserPass)

	resp, err := client.Get(srv.URL + folderlook.IconURL(minePID, folderlook.SVGPrefix+sha))
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, "one's own tenant's picture")

	resp, err = client.Get(srv.URL + folderlook.IconURL(theirsPID, folderlook.SVGPrefix+sha))
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusNotFound, resp.StatusCode, "another tenant's picture")
}
