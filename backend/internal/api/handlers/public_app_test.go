package handlers_test

// An app's viewer on a share link (public_app.go, wasmplugin/share_view.go,
// filex 0.63): off until the administrator turns it on, and then behind
// every gate the link already has - the PIN before anything, the expiry,
// the download cap, a folder link's own members - and nothing outside the
// link.

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/wasmplugin"
)

// playerAppManifest is an interface-only player for .mp4.
const playerAppManifest = `{"manifest_version":1,"name":"player","version":"1.0.0","label":{"en":"Player"},
 "permissions":["files:read"],"ui":{"bundle":{}},
 "views":[{"id":"player","placement":"viewer","ui":"index.html","label":{"en":"Player"},"applies":{"ext":["mp4"]}}]}`

const playerFilm = "a film's bytes"

func (f *appFixture) installPlayerApp(t *testing.T) int64 {
	t.Helper()
	st, _, err := f.reg.Install(context.Background(), &wasmplugin.InstallInput{
		Manifest: []byte(playerAppManifest), UI: bytes.NewReader(uiBundleZip(t)), Source: "upload",
		Granted: []string{"files:read", "ui", "ui-viewer:.mp4"},
	})
	require.NoError(t, err)
	return st.ID
}

// linkTarget catalogues rel (a file, or a folder when content is "") so a
// link can point at it.
func (f *appFixture) linkTarget(t *testing.T, rel, content string) *model.Node {
	t.Helper()
	n := &model.Node{
		StorageID: f.st.ID, Name: rel, Path: "/" + rel,
		PathHash: pathkey.Hash(f.st.ID, "/"+rel), SeenAt: time.Now(),
	}
	if content == "" {
		n.Type = model.NodeTypeDirectory
	} else {
		f.writeFile(t, rel, content)
		n.Type, n.Size, n.Mime = model.NodeTypeFile, int64(len(content)), "video/mp4"
	}
	got, err := f.store.CreateNode(context.Background(), n)
	require.NoError(t, err)
	return got
}

func (f *appFixture) link(t *testing.T, node *model.Node, opts share.CreateOpts) *model.Share {
	t.Helper()
	svc := share.NewService(f.store)
	svc.AttachSecret("0123456789abcdef0123456789abcdef")
	uid := f.adminID(t)
	opts.NodeID, opts.CreatedBy = node.ID, &uid
	sh, err := svc.Create(context.Background(), opts)
	require.NoError(t, err)
	return sh
}

func (f *appFixture) shareLinks(t *testing.T, id int64, on bool) (int, string) {
	t.Helper()
	status, raw := doReq(t, f.admin, http.MethodPut, f.srv.URL+"/api/admin/app-plugins/"+strconv.FormatInt(id, 10)+"/share-links", map[string]any{"enabled": on})
	return status, string(raw)
}

func viewerGet(t *testing.T, client *http.Client, u string) (int, string) {
	t.Helper()
	res, err := client.Get(u)
	require.NoError(t, err)
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return res.StatusCode, string(b)
}

func TestShareViewer_OffUntilTheAdministratorTurnsItOn(t *testing.T) {
	f := newAppFixture(t, nil)
	id := f.installPlayerApp(t)
	sh := f.link(t, f.linkTarget(t, "clip.mp4", playerFilm), share.CreateOpts{})
	visitor := freshClient(t)
	base := f.srv.URL + "/api/public/s/" + sh.Token

	status, raw := viewerGet(t, visitor, base+"/viewers")
	require.Equal(t, http.StatusOK, status, raw)
	assert.JSONEq(t, `{"views":[]}`, raw)
	status, _ = viewerGet(t, visitor, base+"/app/player/player/read")
	assert.Equal(t, http.StatusNotFound, status, "not on links until the administrator says so")

	got, _ := doReq(t, f.admin, http.MethodGet, f.srv.URL+"/api/admin/app-plugins/"+strconv.FormatInt(id, 10)+"/share-links", nil)
	require.Equal(t, http.StatusOK, got)
	status, raw = f.shareLinks(t, id, true)
	require.Equal(t, http.StatusOK, status, raw)
	assert.Contains(t, raw, `"enabled":true`)

	status, raw = viewerGet(t, visitor, base+"/viewers")
	require.Equal(t, http.StatusOK, status, raw)
	assert.Contains(t, raw, `"plugin":"player"`)
	status, raw = viewerGet(t, visitor, base+"/app/player/player/read")
	require.Equal(t, http.StatusOK, status, raw)
	assert.Equal(t, playerFilm, raw)

	for _, u := range []string{"/app/player/nope/read", "/app/nope/player/read"} {
		status, _ = viewerGet(t, visitor, base+u)
		assert.Equal(t, http.StatusNotFound, status, u)
	}
	// No module: the call is no call, and the visitor is told nothing more.
	req, _ := http.NewRequest(http.MethodPost, base+"/app/player/player/call", bytes.NewReader([]byte(`{"method":"x","visit":"aaaaaaaaaaaaaaaaaaaa"}`)))
	req.Header.Set("Content-Type", "application/json")
	res, err := visitor.Do(req)
	require.NoError(t, err)
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	assert.Equal(t, http.StatusNotFound, res.StatusCode, string(b))
	assert.NotContains(t, string(b), "detail")

	status, raw = f.shareLinks(t, id, false)
	require.Equal(t, http.StatusOK, status, raw)
	status, _ = viewerGet(t, visitor, base+"/app/player/player/read")
	assert.Equal(t, http.StatusNotFound, status, "off again")
}

// Nothing before the PIN; a capped link's read spends a download like its
// page's own inline view; a link past its expiry serves nothing.
func TestShareViewer_TheLinksGatesHold(t *testing.T) {
	f := newAppFixture(t, nil)
	id := f.installPlayerApp(t)
	status, raw := f.shareLinks(t, id, true)
	require.Equal(t, http.StatusOK, status, raw)
	node := f.linkTarget(t, "clip.mp4", playerFilm)

	pinned := f.link(t, node, share.CreateOpts{PIN: "2468"})
	visitor := freshClient(t)
	base := f.srv.URL + "/api/public/s/" + pinned.Token
	for _, u := range []string{"/viewers", "/app/player/player/read"} {
		status, raw := viewerGet(t, visitor, base+u)
		assert.Equal(t, http.StatusUnauthorized, status, u)
		assert.NotContains(t, raw, "player\"", u)
	}
	status, _ = doReq(t, visitor, http.MethodPost, base+"/pin", map[string]any{"pin": "2468"})
	require.Equal(t, http.StatusOK, status)
	status, raw = viewerGet(t, visitor, base+"/app/player/player/read")
	require.Equal(t, http.StatusOK, status, raw)

	one := 1
	capped := f.link(t, node, share.CreateOpts{MaxDownloads: &one})
	status, _ = viewerGet(t, visitor, f.srv.URL+"/api/public/s/"+capped.Token+"/app/player/player/read")
	require.Equal(t, http.StatusOK, status)
	status, _ = viewerGet(t, visitor, f.srv.URL+"/api/public/s/"+capped.Token+"/app/player/player/read")
	assert.Equal(t, http.StatusGone, status, "its one download is spent")

	gone := time.Now().Add(-time.Minute)
	expired := f.link(t, node, share.CreateOpts{ExpiresAt: &gone})
	status, _ = viewerGet(t, visitor, f.srv.URL+"/api/public/s/"+expired.Token+"/app/player/player/read")
	assert.Equal(t, http.StatusGone, status)
}

// A folder link's viewer reads the files under the folder by the link's own
// rules, and nothing beside it or inside filex's own trees.
func TestShareViewer_AFolderLinkServesItsOwnFiles(t *testing.T) {
	f := newAppFixture(t, nil)
	id := f.installPlayerApp(t)
	status, raw := f.shareLinks(t, id, true)
	require.Equal(t, http.StatusOK, status, raw)
	f.writeFile(t, "films/clip.mp4", playerFilm)
	f.writeFile(t, "films/sub/two.mp4", "two")
	f.writeFile(t, "private/secret.mp4", "secret")
	f.writeFile(t, "films/notes.txt", "not a film")
	sh := f.link(t, f.linkTarget(t, "films", ""), share.CreateOpts{})
	visitor := freshClient(t)
	read := func(p string) (int, string) {
		return viewerGet(t, visitor, f.srv.URL+"/api/public/s/"+sh.Token+"/app/player/player/read?path="+url.QueryEscape(p))
	}

	status, raw = read("clip.mp4")
	require.Equal(t, http.StatusOK, status, raw)
	assert.Equal(t, playerFilm, raw)
	status, raw = read("sub/two.mp4")
	require.Equal(t, http.StatusOK, status, raw)
	assert.Equal(t, "two", raw)
	status, raw = read("notes.txt")
	assert.Equal(t, http.StatusNotFound, status, "a kind the player does not name: %s", raw)
	for _, p := range []string{"", "../private/secret.mp4", "/private/secret.mp4", "missing.mp4", "sub", "sub/../../private/secret.mp4"} {
		status, raw := read(p)
		assert.Equal(t, http.StatusNotFound, status, p)
		assert.NotContains(t, raw, "secret", p)
	}
}

// An app with no viewer that could run on a link cannot be switched on.
func TestShareViewer_AnAppWithoutAViewerCannotBeTurnedOn(t *testing.T) {
	f := newAppFixture(t, nil)
	id := f.installEcho(t)
	status, raw := f.shareLinks(t, id, true)
	assert.Equal(t, http.StatusConflict, status, raw)
	assert.Contains(t, raw, wasmplugin.ErrCodeNoShareViewer)
}
