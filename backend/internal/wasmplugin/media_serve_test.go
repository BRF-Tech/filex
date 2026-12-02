package wasmplugin

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── The stream address and the loopback source (task #385) ─────────────

func mediaServer(t *testing.T, f *mediaFix) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(f.reg.MediaHandler())
	t.Cleanup(srv.Close)
	return srv
}

func mediaGet(t *testing.T, url string, hdr map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	require.NoError(t, err)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res, body
}

// direct: the file as it is, with byte ranges, under headers that make the
// answer nothing but media.
func TestMediaServe_DirectWithRanges(t *testing.T) {
	f := newMediaFix(t)
	srv := mediaServer(t, f)
	ms := f.openDirect(t, "video", 7, 41)

	res, body := mediaGet(t, srv.URL+ms.URL, nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, f.film, body)
	assert.Equal(t, "video/mp4", res.Header.Get("Content-Type"))
	assert.Equal(t, "bytes", res.Header.Get("Accept-Ranges"))
	assert.Equal(t, "no-store", res.Header.Get("Cache-Control"))
	assert.Equal(t, "nosniff", res.Header.Get("X-Content-Type-Options"))
	assert.Equal(t, "default-src 'none'; sandbox", res.Header.Get("Content-Security-Policy"))
	assert.Equal(t, "no-referrer", res.Header.Get("Referrer-Policy"))
	assert.Empty(t, res.Header.Get("Access-Control-Allow-Origin"), "a <video> plays it without CORS; no page may fetch() it")
	assert.Empty(t, res.Header.Values("Set-Cookie"))

	res, body = mediaGet(t, srv.URL+ms.URL, map[string]string{"Range": "bytes=1000-1099"})
	require.Equal(t, http.StatusPartialContent, res.StatusCode)
	assert.Equal(t, f.film[1000:1100], body)
	assert.Equal(t, "bytes 1000-1099/262144", res.Header.Get("Content-Range"))

	res, body = mediaGet(t, srv.URL+ms.URL, map[string]string{"Range": "bytes=-10"})
	require.Equal(t, http.StatusPartialContent, res.StatusCode)
	assert.Equal(t, f.film[len(f.film)-10:], body, "the end, as a player asks for the index of an MP4")

	st, err := f.m.state("video", mediaWho(41), ms.Session)
	require.NoError(t, err)
	assert.Equal(t, int64(len(f.film)+100+10), st.BytesSent)
}

// One answer - 404 - for an unknown token, an ended session, another app's
// path, a path with more after the token; a cookie or a bearer is never read.
func TestMediaServe_OneAnswerForWhatIsNotASession(t *testing.T) {
	f := newMediaFix(t)
	srv := mediaServer(t, f)
	ms := f.openDirect(t, "video", 7, 41)
	tok := tokenOf(ms.URL)
	closed := f.openDirect(t, "video", 7, 41)
	require.NoError(t, f.m.closeSession("video", mediaWho(41), closed.Session))

	for why, path := range map[string]string{
		"an unknown token":        "/filex/_appui/_media/video/" + strings.Repeat("A", 43),
		"an ended session":        closed.URL,
		"another app's path":      "/filex/_appui/_media/drawio/" + tok,
		"more after the token":    ms.URL + "/x",
		"no token":                "/filex/_appui/_media/video/",
		"not the stream route":    "/filex/_appui/video/" + tok,
		"a name that is no app's": "/filex/_appui/_media/Video/" + tok,
	} {
		res, _ := mediaGet(t, srv.URL+path, map[string]string{
			"Cookie":        "filex_session=a-real-session-of-the-person",
			"Authorization": "Bearer fx_live_token",
		})
		assert.Equal(t, http.StatusNotFound, res.StatusCode, why)
		assert.Equal(t, "no-store", res.Header.Get("Cache-Control"), why)
	}
	res, _ := mediaGet(t, srv.URL+ms.URL, nil)
	assert.Equal(t, http.StatusOK, res.StatusCode, "the token alone is the credential")

	req, _ := http.NewRequest(http.MethodPost, srv.URL+ms.URL, nil)
	pres, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	pres.Body.Close()
	assert.Equal(t, http.StatusMethodNotAllowed, pres.StatusCode)
}

// The access asked again on a request: gone, the address answers 404 and
// the session ends.
func TestMediaServe_AccessGoneIsNotFound(t *testing.T) {
	f := newMediaFix(t)
	srv := mediaServer(t, f)
	f.reg.SetMediaAccess(func(context.Context, MediaAccessQuery) bool { return false })
	ms := f.openDirect(t, "video", 7, 41)
	res, _ := mediaGet(t, srv.URL+ms.URL, nil)
	assert.Equal(t, http.StatusOK, res.StatusCode, "asked again after 30 seconds, not at once")
	f.advance(31e9)
	res, _ = mediaGet(t, srv.URL+ms.URL, nil)
	assert.Equal(t, http.StatusNotFound, res.StatusCode)
	st, _ := f.m.state("video", mediaWho(41), ms.Session)
	assert.Equal(t, wire.MediaEndedAccess, st.Ended)
}

// A bad start is a 400; a HEAD of a transcode starts nothing.
func TestMediaServe_TranscodeStartAndHead(t *testing.T) {
	f := newMediaFix(t)
	srv := mediaServer(t, f)
	ms, err := f.openTranscode("video", 7, 41)
	require.NoError(t, err)
	for _, bad := range []string{"-1", "1e3", "abc", "99999999", "1.1234567"} {
		res, _ := mediaGet(t, srv.URL+ms.URL+"?start="+bad, nil)
		assert.Equal(t, http.StatusBadRequest, res.StatusCode, bad)
	}
	req, _ := http.NewRequest(http.MethodHead, srv.URL+ms.URL, nil)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	res.Body.Close()
	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, "video/mp4", res.Header.Get("Content-Type"))
	assert.Equal(t, "none", res.Header.Get("Accept-Ranges"))
	st, _ := f.m.state("video", mediaWho(41), ms.Session)
	assert.Equal(t, 0, st.Runs, "HEAD runs no ffmpeg")
}

func TestSplitMediaPath(t *testing.T) {
	f := newMediaFix(t) // base path /filex
	for p, want := range map[string][2]string{
		"/_appui/_media/video/abc":       {"video", "abc"},
		"/filex/_appui/_media/video/abc": {"video", "abc"},
		"/_appui/_media/video/abc/":      {"", ""},
		"/_appui/_media/video":           {"", ""},
		"/_appui/_media/_x/abc":          {"", ""},
		"/_appui/video/abc":              {"", ""},
		// Exactly two segments from the start (task #388): an address under
		// one app's media-src never names another app's session.
		"/_appui/_media/video/x/_appui/_media/other/abc":       {"", ""},
		"/filex/_appui/_media/video/x/_appui/_media/other/abc": {"", ""},
		"/elsewhere/_appui/_media/video/abc":                   {"", ""},
		"/filex/x/_appui/_media/video/abc":                     {"", ""},
	} {
		app, tok, ok := f.reg.splitMediaPath(p)
		assert.Equal(t, want[0] != "", ok, p)
		assert.Equal(t, want[0], app, p)
		assert.Equal(t, want[1], tok, p)
	}
}

// ── the loopback source ─────────────────────────────────────────────────

// It listens on the loopback only, answers a token a session or a probe
// holds, with ranges read from the storage, and nothing else.
func TestMediaSource_ServesTheSessionsFileOnLoopback(t *testing.T) {
	f := newMediaFix(t)
	ms := f.openDirect(t, "video", 7, 41)
	f.m.mu.Lock()
	src := f.m.byID[ms.Session].src
	f.m.mu.Unlock()

	base, err := f.m.sourceBase()
	require.NoError(t, err)
	host, _, err := net.SplitHostPort(strings.TrimPrefix(base, "http://"))
	require.NoError(t, err)
	assert.True(t, net.ParseIP(strings.Trim(host, "[]")).IsLoopback(), base)
	again, _ := f.m.sourceBase()
	assert.Equal(t, base, again, "one listener")

	res, body := mediaGet(t, base+mediaSourcePrefix+src, map[string]string{"Range": "bytes=100-199"})
	require.Equal(t, http.StatusPartialContent, res.StatusCode)
	assert.Equal(t, f.film[100:200], body)

	far := len(f.film) - 64
	res, body = mediaGet(t, base+mediaSourcePrefix+src, map[string]string{"Range": "bytes=" + strconv.Itoa(far) + "-"})
	require.Equal(t, http.StatusPartialContent, res.StatusCode)
	assert.Equal(t, f.film[far:], body, "a seek far in is a ranged read, not a copy")

	for why, path := range map[string]string{
		"the browser token": mediaSourcePrefix + tokenOf(ms.URL),
		"no token":          mediaSourcePrefix,
		"another path":      "/api/files/list",
		"more after":        mediaSourcePrefix + src + "/x",
	} {
		res, _ := mediaGet(t, base+path, nil)
		assert.Equal(t, http.StatusNotFound, res.StatusCode, why)
	}

	require.NoError(t, f.m.closeSession("video", mediaWho(41), ms.Session))
	res, _ = mediaGet(t, base+mediaSourcePrefix+src, nil)
	assert.Equal(t, http.StatusNotFound, res.StatusCode, "an ended session's source token stops answering")
}

// A probe's token lives for the probe.
func TestMediaSource_AProbesTokenIsLent(t *testing.T) {
	f := newMediaFix(t)
	tok, give := f.m.lendSource(mediaFile{storageID: 1, rel: mediaFilm, size: int64(len(f.film))})
	base, err := f.m.sourceBase()
	require.NoError(t, err)
	res, body := mediaGet(t, base+mediaSourcePrefix+tok, nil)
	require.Equal(t, http.StatusOK, res.StatusCode)
	assert.Equal(t, f.film, body)
	give()
	res, _ = mediaGet(t, base+mediaSourcePrefix+tok, nil)
	assert.Equal(t, http.StatusNotFound, res.StatusCode)
}

// A peer that is not this machine is refused even with a good token (the
// listener is on the loopback, so this is the handler's own second wall).
func TestMediaSource_RefusesAPeerElsewhere(t *testing.T) {
	f := newMediaFix(t)
	ms := f.openDirect(t, "video", 7, 41)
	f.m.mu.Lock()
	src := f.m.byID[ms.Session].src
	f.m.mu.Unlock()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, mediaSourcePrefix+src, nil)
	req.RemoteAddr = "203.0.113.9:40000"
	f.m.serveSource(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	for addr, want := range map[string]bool{
		"127.0.0.1:1": true, "[::1]:1": true, "[::ffff:127.0.0.1]:1": true,
		"10.0.0.1:1": false, "172.17.0.1:1": false, "garbage": false,
	} {
		assert.Equal(t, want, loopbackPeer(addr), addr)
	}
}

// A storage without a ranged read is read from the start up to the offset:
// slow for a far seek, never wrong.
func TestMediaSource_SkipRangeWithoutRangedRead(t *testing.T) {
	f := newMediaFix(t)
	rs := skipRange{drv: plainDriver{f.drv}, rel: mediaFilm}
	rc, err := rs.ReadRange(context.Background(), 5000, 10)
	require.NoError(t, err)
	b, _ := io.ReadAll(rc)
	rc.Close()
	assert.Equal(t, f.film[5000:5010], b)
	_, err = rs.ReadRange(context.Background(), int64(len(f.film)+10), 10)
	assert.ErrorIs(t, err, io.EOF)
	_, isRange := rangeOf(plainDriver{f.drv}, mediaFilm).(skipRange)
	assert.True(t, isRange)
}

// plainDriver hides the local driver's ranged read: only storage.Driver's
// own methods.
type plainDriver struct{ storage.Driver }
