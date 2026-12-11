package handlers_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/httpx"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/share"
)

// Every door that hands a file's own bytes out from filex's origin — the
// explorer's preview and download, /api/files/read, a share's `?inline=1` and
// a shared folder's entries — answers an active kind (HTML, SVG, XML) with a
// script-less sandbox and a Content-Type it names itself, and a PDF, a
// picture, sound, video and plain text as before (the app link's exposed
// copies: public_exposed_copy_csp_test.go), and the S3 gateway's and
// WebDAV's GET and HEAD. One policy for all of them: httpx.ProtectServedFile
// (httpx.ProtectServedResponse where a library picks the type).

type servedCase struct {
	name, mime, body string
	sandboxed        bool
}

var servedCases = []servedCase{
	{"page.html", "text/html", "<!doctype html><p>page</p>", true},
	{"pic.svg", "image/svg+xml", `<svg xmlns="http://www.w3.org/2000/svg"/>`, true},
	{"data.xml", "application/xml", "<a/>", true},
	{"doc.pdf", "application/pdf", "%PDF-1.4\n%%EOF\n", false},
	{"shot.png", "image/png", "\x89PNG\r\n\x1a\n", false},
	{"clip.mp4", "video/mp4", "....", false},
	{"notes.txt", "text/plain", "hello", false},
}

// seedTyped writes rel onto the storage's disk and catalogues it with its
// real type (seedServerFile records every file as text/plain).
func seedTyped(t *testing.T, store db.Store, rel, mime, content string) *model.Node {
	t.Helper()
	ctx := context.Background()
	st, err := store.GetStorageByName(ctx, "main")
	require.NoError(t, err)
	var cfg struct {
		Root string `json:"root"`
	}
	require.NoError(t, json.Unmarshal(st.ConfigJSON, &cfg))
	full := filepath.Join(cfg.Root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(t, os.WriteFile(full, []byte(content), 0o644))
	require.True(t, protocolsync.New(store, nil, nil, "test").Write(ctx, st, rel, int64(len(content)), mime))
	n, err := store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, "/"+rel))
	require.NoError(t, err)
	require.NotNil(t, n)
	return n
}

func servedGet(t *testing.T, u, tok string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, u, nil)
	require.NoError(t, err)
	if tok != "" {
		req.Header.Set("X-Filex-Token", tok)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp
}

func assertServedPolicy(t *testing.T, where string, c servedCase, resp *http.Response) {
	t.Helper()
	require.Equal(t, http.StatusOK, resp.StatusCode, where)
	csp := resp.Header.Get("Content-Security-Policy")
	ct := resp.Header.Get("Content-Type")
	assert.NotEmpty(t, ct, "%s: a type is always named", where)
	assert.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"), where)
	if !c.sandboxed {
		// The kinds a person looks at every day keep their type and no sandbox.
		assert.Empty(t, httpx.InertPolicy(ct), "%s keeps a type the browser shows as itself (%s)", where, ct)
		assert.NotContains(t, csp, "sandbox", "%s is shown as itself", where)
		return
	}
	// An active file may be answered with a passive type (a driver that
	// records SVG as text/plain): with nosniff that shows as text. What may
	// never happen is an active type answered without the sandbox.
	if httpx.InertPolicy(ct) == "" {
		return
	}
	assert.Contains(t, csp, "sandbox", "%s must not run as a filex page", where)
	assert.Contains(t, csp, "default-src 'none'", where)
	assert.NotContains(t, csp, "allow-scripts", where)
	assert.NotContains(t, csp, "allow-same-origin", where)
}

func TestServedFiles_ExplorerPreviewDownloadAndRead(t *testing.T) {
	srv, _, store, tok := aiFixture(t)
	for _, c := range servedCases {
		n := seedTyped(t, store, "docs/"+c.name, c.mime, c.body)
		wire := url.QueryEscape("main://docs/" + c.name)
		for _, u := range []string{
			srv.URL + "/api/files/manager?action=preview&path=" + wire,
			srv.URL + "/api/files/manager?action=download&path=" + wire,
			srv.URL + fmt.Sprintf("/api/files/read?id=%d", n.ID),
			srv.URL + fmt.Sprintf("/api/files/read?storage=%d&path=%s", n.StorageID, url.QueryEscape("docs/"+c.name)),
		} {
			assertServedPolicy(t, strings.TrimPrefix(u, srv.URL), c, servedGet(t, u, tok))
		}
	}
}

func TestServedFiles_ShareInlineAndSharedFolderEntries(t *testing.T) {
	srv, _, store, _ := aiFixture(t)
	svc := share.NewService(store)
	ctx := context.Background()
	for _, c := range servedCases {
		n := seedTyped(t, store, "pub/"+c.name, c.mime, c.body)
		sh, err := svc.Create(ctx, share.CreateOpts{NodeID: n.ID})
		require.NoError(t, err)
		for _, q := range []string{"?inline=1", ""} {
			assertServedPolicy(t, "/s/<file>"+q+" "+c.name, c, servedGet(t, srv.URL+"/s/"+sh.Token+q, ""))
		}
	}
	st, err := store.GetStorageByName(ctx, "main")
	require.NoError(t, err)
	dir, err := store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, "/pub"))
	require.NoError(t, err)
	require.NotNil(t, dir, "the folder is catalogued with its files")
	folder, err := svc.Create(ctx, share.CreateOpts{NodeID: dir.ID})
	require.NoError(t, err)
	for _, c := range servedCases {
		for _, q := range []string{"?inline=1", ""} {
			assertServedPolicy(t, "/s/<folder>/f/"+c.name+q, c, servedGet(t, srv.URL+"/s/"+folder.Token+"/f/"+c.name+q, ""))
		}
	}
}

// The protocol doors the router mounts answer the same way: an object the S3
// gateway serves (under /s3 on the app's host, and at the root of a dedicated
// S3 host) and a file WebDAV serves, to a GET and to a HEAD. A signed S3
// address or a /dav address opened in a browser is a page of filex's origin.
// The type stays the one the door names today (the S3 gateway the recorded
// one, WebDAV the one http.ServeContent picks), so a client of either
// protocol reads what it always read.
func TestServedFiles_S3AndWebDAV(t *testing.T) {
	f := newStagedFixtureWith(t, func(d *api.Deps) {
		// A secret box is what lets an S3 access key be issued at all.
		d.Cfg.SecretKey = "served-files-protocol-doors"
		d.Cfg.S3.Domain = "s3.test.local"
	})
	ctx := context.Background()
	admin, err := f.store.GetUser(ctx, f.userID)
	require.NoError(t, err)
	key, err := f.deps.ProtocolAuth.Issue(ctx, protocolauth.IssueRequest{User: admin, Label: "served"})
	require.NoError(t, err)
	for _, c := range servedCases {
		full := filepath.Join(f.rootDir, "doors", c.name)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(c.body), 0o644))
	}

	s3 := func(method, host, path string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, f.srv.URL+path, nil)
		require.NoError(t, err)
		if host != "" {
			req.Host = host
		}
		sum := sha256.Sum256(nil)
		hash := hex.EncodeToString(sum[:])
		req.Header.Set("X-Amz-Content-Sha256", hash)
		signer := v4.NewSigner(func(o *v4.SignerOptions) { o.DisableURIPathEscaping = true })
		creds := aws.Credentials{AccessKeyID: key.Key.AccessKeyID, SecretAccessKey: key.Secret}
		require.NoError(t, signer.SignHTTP(ctx, creds, req, hash, "s3", "us-east-1", time.Now()))
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp
	}
	dav := func(method, path string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, f.srv.URL+path, nil)
		require.NoError(t, err)
		req.SetBasicAuth(f.adminEml, f.adminPw)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp
	}

	for _, c := range servedCases {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			app := s3(method, "", "/s3/main/doors/"+c.name)
			assertServedPolicy(t, method+" /s3/main/doors/"+c.name, c, app)
			host := s3(method, "s3.test.local", "/main/doors/"+c.name)
			assertServedPolicy(t, method+" s3.test.local/main/doors/"+c.name, c, host)
			assert.Equal(t, app.Header.Get("Content-Type"), host.Header.Get("Content-Type"), "one type on both S3 addresses")
			d := dav(method, "/dav/main/doors/"+c.name)
			assertServedPolicy(t, method+" /dav/main/doors/"+c.name, c, d)
		}
	}
	// A page is a page on every door (the local disk names it text/html from
	// its bytes, WebDAV from its extension), and so is an SVG on WebDAV: each
	// is answered inert, never left to assertServedPolicy's passive-type pass.
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		for where, resp := range map[string]*http.Response{
			"/s3 page.html":           s3(method, "", "/s3/main/doors/page.html"),
			"s3.test.local page.html": s3(method, "s3.test.local", "/main/doors/page.html"),
			"/dav page.html":          dav(method, "/dav/main/doors/page.html"),
			"/dav pic.svg":            dav(method, "/dav/main/doors/pic.svg"),
		} {
			assert.Contains(t, []string{"text/html; charset=utf-8", "image/svg+xml"}, resp.Header.Get("Content-Type"), method+" "+where)
			assert.Contains(t, resp.Header.Get("Content-Security-Policy"), "sandbox", method+" "+where)
		}
	}
	// The two kinds a person opens most keep their exact type on every door.
	for _, c := range servedCases {
		if c.name != "doc.pdf" && c.name != "shot.png" {
			continue
		}
		for where, resp := range map[string]*http.Response{
			"/s3":           s3(http.MethodGet, "", "/s3/main/doors/"+c.name),
			"s3.test.local": s3(http.MethodGet, "s3.test.local", "/main/doors/"+c.name),
			"/dav":          dav(http.MethodGet, "/dav/main/doors/"+c.name),
		} {
			assert.Equal(t, c.mime, resp.Header.Get("Content-Type"), where+" "+c.name)
			assert.Empty(t, resp.Header.Get("Content-Security-Policy"), where+" "+c.name)
		}
	}
}

// The document server's download of a document (GET
// /api/files/onlyoffice/fetch) is signed, not secret: the editor's descriptor
// hands its address to the browser of whoever opens the document, and the
// address works without a session. It answers like every other door: the
// type the document server reads stays the recorded one, an active kind is
// inert - a recorded type that names several values included, since a
// browser takes the last one it understands.
func TestServedFiles_TheDocumentServersFetch(t *testing.T) {
	f := newXTFixture(t, false)
	ctx := context.Background()
	page := "<!doctype html><script>document.title='x'</script>"
	for _, c := range []servedCase{
		{"page.html", "text/html; charset=utf-8", page, true},
		{"mixed.html", "image/png, text/html", page, true},
		{"notes.txt", "text/plain; charset=utf-8", "hello", false},
	} {
		require.NoError(t, os.WriteFile(filepath.Join(f.mine.root, c.name), []byte(c.body), 0o644))
		n, err := f.store.CreateNode(ctx, &model.Node{
			StorageID: f.mine.storage.ID, Name: c.name, Path: c.name, Type: model.NodeTypeFile,
			Size: int64(len(c.body)), Etag: c.name, Mime: c.mime,
			PathHash: mutTestPathHash(f.mine.storage.ID, c.name), SeenAt: time.Now(),
		})
		require.NoError(t, err)
		status, cfg := f.do(t, http.MethodGet, "/api/files/onlyoffice/config?id="+xtItoa(n.ID)+"&mode=view", nil)
		require.Equal(t, http.StatusOK, status, "%v", cfg)
		doc, _ := cfg["config"].(map[string]any)["document"].(map[string]any)
		u, err := url.Parse(doc["url"].(string))
		require.NoError(t, err)

		resp := servedGet(t, f.srv.URL+"/api/files/onlyoffice/fetch?"+u.RawQuery, "")
		assertServedPolicy(t, "fetch "+c.name, c, resp)
		assert.Equal(t, c.mime, resp.Header.Get("Content-Type"), "%s: the document server reads the recorded type", c.name)
		if c.sandboxed {
			assert.Contains(t, resp.Header.Get("Content-Security-Policy"), "sandbox", "%s must not run as a filex page", c.name)
		}
	}
}
