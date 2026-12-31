package api_test

import (
	"net/http"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// An open page learns from any answer that the server carries another build of
// the web app (packages/core/src/lib/serverBuild.ts): the stamp of the embedded
// index.html, on every /api answer - refused ones too - and on nothing else.
func TestWebBuild_EveryAPIAnswerNamesTheBuildTheServerCarries(t *testing.T) {
	const header = "X-Filex-Web-Build"
	build := pwaBuild()
	index := string(build["admin/index.html"].Data)
	build["admin/index.html"] = &fstest.MapFile{Data: []byte(`<meta name="filex-build" content="0a1b2c3d4e5f6071" />` + index)}
	srv, _, _ := testutil.NewTestServerWith(t, nil, func(d *api.Deps) { d.Embed = build })
	c := bpNoFollow(t)
	for path, status := range map[string]int{"/api/capabilities": http.StatusOK, "/api/auth/me": http.StatusUnauthorized} {
		resp, _ := bpGet(t, c, srv.URL+path)
		assert.Equal(t, status, resp.StatusCode, path)
		assert.Equal(t, "0a1b2c3d4e5f6071", resp.Header.Get(header), path)
		// The page believes only an answer nobody kept.
		assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"), path)
	}
	resp, _ := bpGet(t, c, srv.URL+"/admin/")
	assert.Empty(t, resp.Header.Get(header))

	// A build from before the stamp says nothing, rather than an empty name.
	old, _, _ := testutil.NewTestServerWith(t, nil, func(d *api.Deps) { d.Embed = pwaBuild() })
	resp, _ = bpGet(t, c, old.URL+"/api/capabilities")
	assert.NotContains(t, resp.Header, http.CanonicalHeaderKey(header))
}
