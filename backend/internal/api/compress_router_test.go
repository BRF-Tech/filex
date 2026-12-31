package api_test

// Compression through the real router: what a browser loads arrives smaller,
// what a person stored arrives as it was stored.

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

func TestCompressRouter_TheWebAppArrivesCompressed(t *testing.T) {
	js := strings.Repeat("export const x=1;", 500)
	page := strings.Replace(fakeIndex, "</body>", "<!--"+strings.Repeat("filex ", 400)+"--></body>", 1)
	// Under a base path: the middleware's exclusions name the paths without it.
	srv, _, _ := testutil.NewTestServerWith(t, func(c *config.Config) {
		c.BasePath = "/filex"
		c.PublicURL = "http://test.local/filex"
	}, func(d *api.Deps) {
		b := fakeBuild()
		for _, name := range []string{"admin/assets/index-AbC123.js", "admin/notify-sw.js", "web/filex.js", "web/Chunk-Ab12.js"} {
			b[name] = &fstest.MapFile{Data: []byte(js)}
		}
		b["admin/index.html"] = &fstest.MapFile{Data: []byte(page)}
		d.Embed = b
	})
	c := bpNoFollow(t)
	for _, path := range []string{
		"/admin/", "/drive/explore", "/admin/notify-sw.js", "/admin/assets/index-AbC123.js",
		"/embed.js", "/embed/Chunk-Ab12.js", "/Chunk-Ab12.js",
	} {
		url := srv.URL + "/filex" + path
		plainResp, plain := rawAsk(t, c, http.MethodGet, url)
		require.Equal(t, http.StatusOK, plainResp.StatusCode, path)
		require.Empty(t, plainResp.Header.Get("Content-Encoding"), path)
		assert.Contains(t, plainResp.Header.Values("Vary"), "Accept-Encoding", path)

		resp, gz := rawAsk(t, c, http.MethodGet, url, "Accept-Encoding", "gzip, deflate, br")
		require.Equal(t, "gzip", resp.Header.Get("Content-Encoding"), path)
		assert.Equal(t, string(plain), string(gunzip(t, gz)), path)
		// The layers around it see the answer they always saw.
		for _, h := range []string{"Content-Type", "Cache-Control", "Content-Security-Policy", "X-Content-Type-Options"} {
			assert.Equal(t, plainResp.Header.Get(h), resp.Header.Get(h), "%s %s", path, h)
		}
		assert.Equal(t, plainResp.Header.Values("Vary"), resp.Header.Values("Vary"), path)
	}
}

func TestCompressRouter_StoredFilesArriveAsStored(t *testing.T) {
	srv, client, store := homeFolderServer(t)
	uid, email := testutil.SeedAdminUser(t, store)
	testutil.LoginAs(t, srv, client, email, "TestAdminPass!1")
	root := t.TempDir()
	homeFolderStorage(t, store, "main", root)
	token := testutil.NewAPIToken(t, store, uid, "read,write")
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte(email+":TestAdminPass!1"))

	body := strings.Repeat(`{"filex": 1} `, 1000)
	files := []string{"data.json", "page.html", "drawing.svg", "app.js", "style.css"}
	for _, n := range files {
		require.NoError(t, os.WriteFile(filepath.Join(root, n), []byte(body), 0o600))
	}
	for i := range 20 { // a listing worth compressing
		require.NoError(t, os.WriteFile(filepath.Join(root, fmt.Sprintf("other-%d.txt", i)), nil, 0o600))
	}

	for _, n := range files {
		for _, door := range []string{
			"/api/files/manager?q=preview&path=main://" + n,
			"/api/files/manager?q=download&path=main://" + n,
			"/api/ai/download?path=main://" + n,
			"/dav/main/" + n,
		} {
			c, hdr := client, []string{"Accept-Encoding", "gzip"}
			switch {
			case strings.HasPrefix(door, "/api/ai"):
				c, hdr = http.DefaultClient, append(hdr, "Authorization", "Bearer "+token)
			case strings.HasPrefix(door, "/dav"):
				c, hdr = http.DefaultClient, append(hdr, "Authorization", basic)
			}
			resp, got := rawAsk(t, c, http.MethodGet, srv.URL+door, hdr...)
			require.Equal(t, http.StatusOK, resp.StatusCode, "%s: %s", door, got)
			assert.Empty(t, resp.Header.Get("Content-Encoding"), door)
			assert.EqualValues(t, len(body), resp.ContentLength, door)
			assert.Equal(t, body, string(got), door)
		}
	}

	// The listing of the same folder is filex's own answer.
	resp, got := rawAsk(t, client, http.MethodGet, srv.URL+"/api/files/manager?q=index&path=main://", "Accept-Encoding", "gzip")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "gzip", resp.Header.Get("Content-Encoding"))
	assert.Contains(t, string(gunzip(t, got)), "drawing.svg")
}

func TestCompressRouter_TheRealtimeSocketStillOpens(t *testing.T) {
	srv, client, store := testutil.NewTestServer(t)
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, srv.URL+"/api/ws", &websocket.DialOptions{
		HTTPClient: client, HTTPHeader: http.Header{"Accept-Encoding": {"gzip"}},
	})
	require.NoError(t, err)
	_ = c.CloseNow()
}
