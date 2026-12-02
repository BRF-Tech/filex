package wasmplugin

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── media:stream and ui:media-stream: the manifest, the review, the page's
// policy (task #385) ──────────────────────────────────────────────────────

const mediaPkg = "https://files.example.com/filex/_appui/video/0123456789abcdef/"

func mediaManifest(t *testing.T, perms []any, ui map[string]any) []byte {
	t.Helper()
	return uiManifest(t, func(m map[string]any) {
		m["name"] = "video"
		if perms != nil {
			m["permissions"] = perms
		}
		block := map[string]any{"bundle": map[string]any{}}
		for k, v := range ui {
			block[k] = v
		}
		m["ui"] = block
	})
}

// `ui.media_stream` derives ui:media-stream, and only beside media:stream:
// an interface that plays streams nothing can open is a grant for nothing.
// Both say at the review what they do, in plain words.
func TestMediaStream_ManifestAndReview(t *testing.T) {
	m := mustParse(t, mediaManifest(t, []any{"files:read", "media:stream"}, map[string]any{"media_stream": true}))
	assert.Contains(t, m.Perms, PermMediaStream)
	assert.Contains(t, m.Perms, PermUIMediaStream)
	assert.True(t, m.NeedsModule(), "media:stream is the module's: it opens the sessions")

	labels := map[string]map[Permission]string{}
	for _, lang := range []string{"en", "tr"} {
		labels[lang] = map[Permission]string{}
		for _, r := range PermissionRows(m, lang) {
			labels[lang][Permission(r.ID)] = r.Label
		}
	}
	assert.Equal(t, "Streams videos and sound it opens to your browser, and can convert them on the server while you watch, using the server's processor or graphics card",
		labels["en"][PermMediaStream])
	assert.Equal(t, "Its interface plays the streams filex makes for it from files you open with it, and may play them full screen",
		labels["en"][PermUIMediaStream])
	assert.Equal(t, "Açtığı videoları ve sesleri tarayıcınıza akıtır; izlerken bunları sunucuda, sunucunun işlemcisini ya da ekran kartını kullanarak dönüştürebilir",
		labels["tr"][PermMediaStream])
	assert.Equal(t, "Arayüzü, onunla açtığınız dosyalardan filex'in onun için hazırladığı akışları oynatır ve tam ekran oynatabilir",
		labels["tr"][PermUIMediaStream])

	_, err := ParseManifest(mediaManifest(t, []any{"files:read"}, map[string]any{"media_stream": true}))
	require.Error(t, err, "ui.media_stream without media:stream")
	assert.Contains(t, err.Error(), "media:stream")

	plain := mustParse(t, mediaManifest(t, []any{"files:read", "media:stream"}, nil))
	assert.Contains(t, plain.Perms, PermMediaStream, "a module may probe and open without an interface of its own")
	assert.NotContains(t, plain.Perms, PermUIMediaStream, "off unless the manifest asks")

	_, err = ParseManifest(mediaManifest(t, []any{"files:read", "media:stream", "ui:media-stream"}, nil))
	assert.Error(t, err, "ui:media-stream is derived from the ui block: never written into permissions")
}

// The module's describe carries it like the rest of the ui block: a module
// that does not say it cannot have it granted by a manifest beside it.
func TestMediaStream_IsPartOfTheDescribedInterface(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	want := mustParse(t, uiManifest(t, func(m map[string]any) {
		m["permissions"] = []any{"files:read", "media:stream"}
		m["ui"] = map[string]any{"bundle": map[string]any{"sha256": sum}, "media_stream": true}
	}))
	r := &Registry{}
	got := &wire.Manifest{UI: &wire.UISpec{Bundle: wire.UIBundle{SHA256: sum}}}
	assert.Error(t, r.checkDescribedUI(want, got))
	got.UI.MediaStream = true
	assert.NoError(t, r.checkDescribedUI(want, got))
}

// With the grant, the page's media-src (and its allowlist) gains THIS app's
// stream address and nothing else; connect-src does not move.
func TestUIPolicy_MediaStreamAddsTheAppsStreamAddressToMediaSrcOnly(t *testing.T) {
	stream := "https://files.example.com/filex/_appui/_media/video/"
	base, baseAllow := UIPolicy(NewGrants([]Permission{PermUI}), mediaPkg)
	csp, allow := UIPolicy(NewGrants([]Permission{PermUI, PermUIMediaStream}), mediaPkg)

	media := cspSources(csp, "media-src")
	assert.Equal(t, []string{mediaPkg, "blob:", stream}, media)
	assert.Equal(t, cspSources(base, "connect-src"), cspSources(csp, "connect-src"), "the page plays a stream, it cannot fetch one")
	assert.Equal(t, strings.Replace(base, "media-src "+mediaPkg+" blob:;", "media-src "+mediaPkg+" blob: "+stream+";", 1), csp,
		"media-src is the one directive that changes")
	assert.Equal(t, `("`+mediaPkg+`*")`, baseAllow)
	assert.Equal(t, `("`+mediaPkg+`*" "`+stream+`*")`, allow)

	assert.True(t, cspAllows(media, stream+"Zk3s9QxU0bq7nX2mY4cV8aL1pR6tW5eH0jD9gF3kS2o"), "its own session")
	for why, u := range map[string]string{
		"another app's stream":    "https://files.example.com/filex/_appui/_media/drawio/Zk3s9QxU0bq7nX2mY4cV8aL1pR6tW5eH0jD9gF3kS2o",
		"filex's API":             "https://files.example.com/filex/api/files/raw?path=/films/clip.mp4",
		"a share":                 "https://files.example.com/filex/s/abc",
		"the stream route's root": "https://files.example.com/filex/_appui/_media/",
	} {
		assert.False(t, cspAllows(media, u), "%s: %s", why, u)
	}
	assert.Equal(t, []string{mediaPkg, "blob:"}, cspSources(base, "media-src"), "not granted: no stream address")
}

func TestMediaSource(t *testing.T) {
	for pkg, want := range map[string]string{
		mediaPkg: "https://files.example.com/filex/_appui/_media/video/",
		"https://apps.example.net/_appui/video/0123456789abcdef/": "https://apps.example.net/_appui/_media/video/",
		"https://files.example.com/filex/":                        "",
		"https://files.example.com/_appui/Bad_Name/0123/":         "",
	} {
		assert.Equal(t, want, mediaSource(pkg), pkg)
	}
}

// A newer version that asks for media:stream is never installed by itself:
// the server working for an app is a grant the administrator gives.
func TestUpdates_MediaStreamWaitsForApproval(t *testing.T) {
	withHost(t, "0.63.0")
	h, web, st := echoFromURL(t)
	nextEcho(t, web, "0.0.2", func(m map[string]any) {
		m["permissions"] = append(m["permissions"].([]any), "media:stream")
	})
	rep, err := h.reg.CheckUpdates(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"echo"}, rep.NeedsApproval)
	p, _ := h.reg.ByID(st.ID)
	got := h.reg.StatusOf(p)
	assert.Equal(t, "0.0.1", got.Version, "nothing moved")
	assert.Equal(t, []string{"media:stream"}, got.Update.Added)
}

// With ui:media-stream the page may put its own player full screen
// (`fullscreen=(self)`); every other feature stays off, and without the grant
// nothing changes. The validator covers the policy, so a page served before
// the grant changed is not taken for the one after.
func TestUIPolicy_MediaStreamMayGoFullScreen(t *testing.T) {
	plain := uiPermissionsPolicyFor(NewGrants([]Permission{PermUI}))
	assert.Equal(t, uiPermissionsPolicy, plain)
	assert.Contains(t, plain, "fullscreen=()")

	player := uiPermissionsPolicyFor(NewGrants([]Permission{PermUI, PermUIMediaStream}))
	assert.Contains(t, player, "fullscreen=(self)")
	assert.NotContains(t, player, "fullscreen=()")
	assert.Equal(t, strings.Replace(uiPermissionsPolicy, "fullscreen=()", "fullscreen=(self)", 1), player, "the one feature that changes")
	for _, part := range strings.Split(player, ",") {
		part = strings.TrimSpace(part)
		if !strings.HasPrefix(part, "fullscreen=") {
			assert.True(t, strings.HasSuffix(part, "=()"), part)
		}
	}

	doc := []byte("<!doctype html><title>player</title>")
	assert.NotEqual(t, uiPageETag("csp", "allow", plain, doc), uiPageETag("csp", "allow", player, doc), "the policy is part of the validator")
	assert.Equal(t, uiPageETag("csp", "allow", player, doc), uiPageETag("csp", "allow", player, doc))
	assert.NotEqual(t, uiPageETag("csp", "allow", player, doc), uiPageETag("csp2", "allow", player, doc))
}
