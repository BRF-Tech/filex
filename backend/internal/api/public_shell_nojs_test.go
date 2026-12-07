package api_test

// A public link's page sends a browser that cannot run it to the Go pages
// (GitHub Discussion #154, task #421).
//
// /s/<token> and /d/<token> answer every browser the SPA document, a browser
// with JavaScript turned off included, and the server-rendered pages behind
// `?nojs=1` were reached only by typing it: the document never had the
// <noscript> handlers/public_shell.go said it had, and nothing moved a page
// whose scripts could not load (an authenticating proxy that lets /s/* through
// and sends /admin/assets/* to its sign-in page). Both visitors got an empty
// page. These tests hold the document a public link is answered with to both
// ways on, and keep them off the signed-in app's pages, which have no Go page
// to go to.

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var shellNonceRe = regexp.MustCompile(`'nonce-([^']+)'`)

// nojsWays asserts that body, a public link's document, sends a browser that
// cannot run it to want: the refresh and the sentence for one with no
// JavaScript, the nonce'd script ahead of the app's module for the rest.
func nojsWays(t *testing.T, path, body, want string) {
	t.Helper()
	attr := strings.ReplaceAll(want, "&", "&amp;")
	assert.Contains(t, body, `<noscript><meta http-equiv="refresh" content="0; url=`+attr+`"></noscript>`, "%s: no JavaScript - the refresh", path)
	assert.Contains(t, body, `<noscript id="filex-nojs">`, "%s: no JavaScript - the sentence", path)
	assert.Contains(t, body, `href="`+attr+`"`, "%s: the sentence's link", path)

	m := shellNonceRe.FindStringSubmatch(body)
	require.NotNil(t, m, "%s: the document carries its script policy", path)
	js, err := json.Marshal(want)
	require.NoError(t, err)
	script := `<script nonce="` + m[1] + `">(function(){var to=` + string(js)
	at := strings.Index(body, script)
	require.GreaterOrEqual(t, at, 0, "%s: the fallback script, with this response's nonce (the page's policy runs nothing else)", path)
	module := strings.Index(body, `type="module"`)
	require.GreaterOrEqual(t, module, 0, path)
	assert.Less(t, at, module, "%s: the fallback listens before the app's module can fail", path)
}

func TestPublicShellNojs_ALinkPageSendsABrowserThatCannotRunItToTheGoPage(t *testing.T) {
	srv := newBaseServer(t, "", "http://test.local")
	c := bpNoFollow(t)

	for _, p := range []string{"/s/some-token", "/d/some-token"} {
		resp, body := bpGet(t, c, srv.URL+p, "Accept", "text/html")
		require.Equal(t, http.StatusOK, resp.StatusCode, p)
		require.Contains(t, body, `<div id="app">`, "%s: the SPA document", p)
		nojsWays(t, p, body, p+"?nojs=1")

		// The query the link came with stays, in the visitor's language.
		resp, body = bpGet(t, c, srv.URL+p+"?utm_source=mail&lang=tr", "Accept", "text/html")
		require.Equal(t, http.StatusOK, resp.StatusCode, p)
		nojsWays(t, p, body, p+"?lang=tr&nojs=1&utm_source=mail")
		assert.Contains(t, body, "JavaScript olmadan bu bağlantı sade bir sayfa olarak açılır", p)

		// …and the address it sends to is the Go page, never the document
		// again: a browser that cannot run it would go round forever.
		resp, body = bpGet(t, c, srv.URL+p+"?nojs=1", "Accept", "text/html")
		assert.NotContains(t, body, `<div id="app">`, p)
		assert.NotContains(t, body, "filex-nojs", p)
		assert.NotEqual(t, http.StatusOK, resp.StatusCode, "%s: an unknown token's Go page says so", p)
	}

	_, body := bpGet(t, c, srv.URL+"/s/some-token", "Accept", "text/html", "Accept-Language", "en-US,en;q=0.9")
	assert.Contains(t, body, "Without JavaScript this link opens as a simple page", "the sentence is the catalogue's")

	// The signed-in app is the same index.html, with no Go page behind it.
	for _, p := range []string{"/admin/", "/admin/login", "/drive/", "/drive/explore"} {
		resp, body := bpGet(t, c, srv.URL+p, "Accept", "text/html")
		require.Equal(t, http.StatusOK, resp.StatusCode, p)
		assert.NotContains(t, body, "nojs", p)
		assert.NotContains(t, body, "<noscript", p)
		assert.NotContains(t, body, `http-equiv="refresh"`, p)
	}
}

func TestPublicShellNojs_UnderABasePathTheAddressKeepsTheBase(t *testing.T) {
	srv := newBaseServer(t, "/filex", "http://test.local/filex")
	c := bpNoFollow(t)

	for _, p := range []string{"/s/some-token", "/d/some-token"} {
		resp, body := bpGet(t, c, srv.URL+"/filex"+p, "Accept", "text/html")
		require.Equal(t, http.StatusOK, resp.StatusCode, p)
		nojsWays(t, "/filex"+p, body, "/filex"+p+"?nojs=1")
		assert.NotContains(t, body, `"`+p+"?nojs=1", "%s: no address is left at the host's root", p)
	}
	_, body := bpGet(t, c, srv.URL+"/filex/admin/", "Accept", "text/html")
	assert.NotContains(t, body, "nojs")
}
