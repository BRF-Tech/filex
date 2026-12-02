package wasmplugin

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/enginebin"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── What a stream is held to (task #388) ──────────────────────────────

// sessionOf is the session behind a stream address.
func (f *mediaFix) sessionOf(t *testing.T, ms *wire.MediaStream) *mediaSession {
	t.Helper()
	s := f.m.byBrowserToken("video", tokenOf(ms.URL))
	require.NotNil(t, s)
	return s
}

// ⚠ M2: a link with a download limit does not stream. A stream serves the
// file for hours, any number of times over: it spent one download and
// handed out as many as the visitor liked. Refused before anything is
// counted.
func TestMediaOpen_ACappedLinkDoesNotStream(t *testing.T) {
	f := newShareFix(t)
	var claimed atomic.Int32
	s := f.linkScope(5, "visit-a", func(context.Context) bool { claimed.Add(1); return true })
	s.share.capped = true
	for _, req := range []map[string]any{
		{"ref": "in:0", "mode": "direct"},
		{"ref": "in:0", "mode": "transcode", "hwaccel": "none"},
	} {
		_, err := callMedia(t, hfMediaStreamOpen, s, req)
		assert.Equal(t, wire.ErrLinkCapped, hostCode(err), "%v", req)
	}
	assert.Zero(t, claimed.Load(), "no download was counted")
	f.m.mu.Lock()
	assert.Empty(t, f.m.byID, "no session was opened")
	f.m.mu.Unlock()

	s.share.capped = false
	_, err := callMedia(t, hfMediaStreamOpen, s, map[string]any{"ref": "in:0", "mode": "direct"})
	require.NoError(t, err, "a link with no download limit streams")
}

// ⚠ L3: a person's stream is bound to what their request was made with
// (MediaGrant: the session or the token, the root); a call that carries
// none - nothing of filex's makes one - opens nothing, and the grant is
// what the 30-second question is asked with.
func TestMediaOpen_APersonsStreamCarriesTheirGrant(t *testing.T) {
	f := newMediaFix(t)
	req := []byte(`{"ref":"in:0","mode":"direct"}`)
	_, err := hfMediaStreamOpen(context.Background(), f.scope(nil), req)
	assert.Equal(t, wire.ErrPermissionDenied, hostCode(err), "no grant, no stream")

	var got MediaAccessQuery
	f.reg.SetMediaAccess(func(_ context.Context, q MediaAccessQuery) bool { got = q; return true })
	ctx := WithMediaGrant(context.Background(), MediaGrant{TokenID: 9, Root: "main://films"})
	out, err := hfMediaStreamOpen(ctx, f.scope(nil), req)
	require.NoError(t, err)
	f.advance(mediaAccessEvery)
	require.True(t, f.m.checkAccess(context.Background(), f.sessionOf(t, out.(*wire.MediaStream))))
	assert.Equal(t, int64(9), got.Grant.TokenID)
	assert.Equal(t, "main://films", got.Grant.Root)
}

// ⚠ L1: share links have a pool of their own. Visitors nobody signed in
// take at most half the server's transcodes (never its last one) and
// mediaLinkSessions sessions in all, one link at most mediaShareSessions;
// the people signed in keep the rest.
func TestMediaOpen_LinksHaveAPoolOfTheirOwn(t *testing.T) {
	t.Run("a server that runs one transcode runs none for links", func(t *testing.T) {
		f := newShareFix(t)
		f.reg.SetMediaLimits(MediaLimits{MaxTranscodes: 1, MaxTranscodesPerUser: 1, MaxSessionsPerUser: 8, IdleTimeout: time.Minute, SessionTTL: time.Hour})
		_, err := f.openShare(5, "visit-a", wire.MediaModeTranscode, linkAlways)
		assert.Equal(t, wire.ErrUnavailable, hostCode(err))
		_, err = f.openTranscode("video", 7, 41)
		require.NoError(t, err, "the person signed in has it")
	})
	t.Run("half of four", func(t *testing.T) {
		f := newShareFix(t)
		f.reg.SetMediaLimits(MediaLimits{MaxTranscodes: 4, MaxTranscodesPerUser: 1, MaxSessionsPerUser: 8, IdleTimeout: time.Minute, SessionTTL: time.Hour})
		_, err := f.openShare(5, "visit-a", wire.MediaModeTranscode, linkAlways)
		require.NoError(t, err)
		_, err = f.openShare(6, "visit-a", wire.MediaModeTranscode, linkAlways)
		require.NoError(t, err)
		_, err = f.openShare(7, "visit-a", wire.MediaModeTranscode, linkAlways)
		assert.Equal(t, wire.ErrBusy, hostCode(err), "links run two of the four")
		_, err = f.openTranscode("video", 7, 41)
		require.NoError(t, err)
		_, err = f.openTranscode("video", 7, 42)
		require.NoError(t, err, "the people signed in keep the other two")
	})
	t.Run("sessions per link and in all", func(t *testing.T) {
		f := newShareFix(t)
		for _, v := range []string{"visit-a", "visit-b", "visit-c", "visit-d"} {
			_, err := f.openShare(5, v, wire.MediaModeDirect, linkAlways)
			require.NoError(t, err, v)
		}
		_, err := f.openShare(5, "visit-e", wire.MediaModeDirect, linkAlways)
		assert.Equal(t, wire.ErrBusy, hostCode(err), "one link holds %d", mediaShareSessions)

		for link := int64(10); link < 17; link++ {
			for _, v := range []string{"visit-a", "visit-b", "visit-c", "visit-d"} {
				_, err := f.openShare(link, v, wire.MediaModeDirect, linkAlways)
				require.NoError(t, err)
			}
		}
		_, err = f.openShare(99, "visit-a", wire.MediaModeDirect, linkAlways)
		assert.Equal(t, wire.ErrBusy, hostCode(err), "links hold %d in all", mediaLinkSessions)
		f.openDirect(t, "video", 7, 41)
	})
}

// ⚠ L1: a transcode's address starts ffmpeg again at most mediaRunBurst
// times in a row and once every mediaRunEvery after that; asked more often
// it is answered 429 with Retry-After, and the run it has goes on.
func TestMediaServe_ARestartLoopIsAnswered429(t *testing.T) {
	f := newMediaFix(t)
	ms, err := f.openTranscode("video", 7, 41)
	require.NoError(t, err)
	s := f.sessionOf(t, ms)
	stopped := 0
	for i := 0; i < mediaRunBurst; i++ {
		require.Equal(t, runTaken, f.m.takeRun(s, &mediaRun{cancel: func() { stopped++ }}), "start %d", i+1)
	}
	assert.Equal(t, mediaRunBurst-1, stopped, "each start replaced the one before")
	assert.Equal(t, runTooSoon, f.m.takeRun(s, &mediaRun{cancel: func() {}}))
	assert.Equal(t, mediaRunBurst-1, stopped, "a refused start stops nothing")

	t.Cleanup(enginebin.SetForTest(map[string]string{"ffmpeg": filepath.Join(t.TempDir(), "ffmpeg")}))
	srv := mediaServer(t, f)
	res, _ := mediaGet(t, srv.URL+ms.URL+"?start=30", nil)
	assert.Equal(t, http.StatusTooManyRequests, res.StatusCode)
	assert.Equal(t, "4", res.Header.Get("Retry-After"))

	f.advance(mediaRunEvery)
	assert.Equal(t, runTaken, f.m.takeRun(s, &mediaRun{cancel: func() {}}), "one more after %v", mediaRunEvery)
	assert.Equal(t, runTooSoon, f.m.takeRun(s, &mediaRun{cancel: func() {}}))
	f.advance(time.Hour)
	for i := 0; i < mediaRunBurst; i++ {
		require.Equal(t, runTaken, f.m.takeRun(s, &mediaRun{cancel: func() {}}), "the burst again, never more")
	}
	assert.Equal(t, runTooSoon, f.m.takeRun(s, &mediaRun{cancel: func() {}}))
}

// nodeStore is the settings table and a catalogue that knows the film as
// one node.
type nodeStore struct {
	*settingsStore
	node atomic.Int64
}

func (s *nodeStore) GetNodeByPath(context.Context, int64, string) (*model.Node, error) {
	return &model.Node{ID: s.node.Load()}, nil
}

// ⚠ L4: a session is bound to the file it was opened on - its size, its
// modification time and etag, its node in the catalogue. Rewritten,
// replaced or gone, the session ends ("changed") at its next question: up
// to the first 0.63 candidates it went on serving whatever the path held.
func TestMediaSession_AChangedFileEndsTheSession(t *testing.T) {
	ctx := context.Background()
	open := func(t *testing.T, f *mediaFix) *mediaSession {
		t.Helper()
		f.reg.SetMediaAccess(func(context.Context, MediaAccessQuery) bool { return true })
		out, err := callMedia(t, hfMediaStreamOpen, f.scope(nil), map[string]any{"ref": "in:0", "mode": "direct"})
		require.NoError(t, err)
		s := f.sessionOf(t, out.(*wire.MediaStream))
		f.advance(mediaAccessEvery)
		require.True(t, f.m.checkAccess(ctx, s), "the same file")
		return s
	}
	endedChanged := func(t *testing.T, f *mediaFix, s *mediaSession) {
		t.Helper()
		f.advance(mediaAccessEvery)
		assert.False(t, f.m.checkAccess(ctx, s))
		f.m.mu.Lock()
		defer f.m.mu.Unlock()
		assert.Equal(t, wire.MediaEndedChanged, s.ended)
	}
	full := func(f *mediaFix) string { return filepath.Join(f.root, filepath.FromSlash(mediaFilm)) }

	t.Run("rewritten, the same size", func(t *testing.T) {
		f := newMediaFix(t)
		s := open(t, f)
		later := time.Now().Add(time.Hour)
		require.NoError(t, os.Chtimes(full(f), later, later))
		endedChanged(t, f, s)
	})
	t.Run("another size", func(t *testing.T) {
		f := newMediaFix(t)
		s := open(t, f)
		f.write(t, mediaFilm, append(f.film, 1))
		endedChanged(t, f, s)
	})
	t.Run("gone", func(t *testing.T) {
		f := newMediaFix(t)
		s := open(t, f)
		require.NoError(t, os.Remove(full(f)))
		endedChanged(t, f, s)
	})
	t.Run("another node at the path", func(t *testing.T) {
		f := newMediaFix(t)
		ns := &nodeStore{settingsStore: &settingsStore{vals: map[string]string{}}}
		ns.node.Store(100)
		f.reg.opts.Store = ns
		s := open(t, f)
		ns.node.Store(101)
		endedChanged(t, f, s)
	})
}

// ⚠ INFO: ffmpeg's error output is scrubbed of the source address and its
// token BEFORE it is cut to its tail: cut first, a token split by the cut
// or across two writes survived the scrub in part.
func TestScrubTail_NoPartOfASecretSurvives(t *testing.T) {
	token := "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_AbCd"
	input := "http://127.0.0.1:41234/src/" + token
	stream := strings.Repeat("frame=1 ", 20) + input + ": Invalid data found when processing input\n"
	at := strings.Index(stream, input)
	for _, max := range []int{24, 48, 96, 4096} {
		for cut := at - 3; cut <= at+len(input)+3; cut++ {
			tail := newScrubTail(max, input, token)
			_, _ = tail.Write([]byte(stream[:cut]))
			_, _ = tail.Write([]byte(stream[cut:]))
			got := tail.String()
			for i := 0; i+6 <= len(token); i++ {
				if strings.Contains(got, token[i:i+6]) {
					t.Fatalf("max %d, cut %d: %q carries %q", max, cut, got, token[i:i+6])
				}
			}
			assert.LessOrEqual(t, len(got), max, "max %d, cut %d", max, cut)
		}
	}
	tail := newScrubTail(4096, input, token)
	for i := range stream {
		_, _ = tail.Write([]byte{stream[i]})
	}
	assert.Equal(t, strings.TrimSpace(strings.Repeat("frame=1 ", 20)+"<input>: Invalid data found when processing input"), tail.String(), "one byte at a time")
}

// ⚠ INFO: what a host function's failure tells the app has no path of the
// server's in it - a storage's root, the spool, a temporary file - in
// `internal` and `unavailable` everywhere, and in every code on a share
// link (a visitor reads what the app relays). A refusal's own words, and a
// ref or an address, stay.
func TestGuestError_NoServerPaths(t *testing.T) {
	cases := []struct {
		err   error
		share bool
		want  string
	}{
		{hostErr(wire.ErrInternal, "open /srv/filex/spool/7/in.mp4: permission denied"), false, "open <server path>: permission denied"},
		{hostErr(wire.ErrUnavailable, `stage input: open "/var/lib/filex/data/x": no space left`), false, `stage input: open "<server path>": no space left`},
		{hostErr(wire.ErrInternal, `run dir: mkdir C:\ProgramData\filex\plugins\video\run-1: Access is denied.`), false, "run dir: mkdir <server path>: Access is denied."},
		{hostErr(wire.ErrInternal, "path=/home/filex/data/a.txt failed"), false, "path=<server path> failed"},
		{hostErr(wire.ErrInternal, "main://docs/a.txt and http://127.0.0.1:5/src/x stay"), false, "main://docs/a.txt and http://127.0.0.1:5/src/x stay"},
		{hostErr(wire.ErrInternal, "1/2 done, and/or /tmp"), false, "1/2 done, and/or /tmp"},
		{hostErr(wire.ErrInvalid, "bad path /a/b"), false, "bad path /a/b"},
		{hostErr(wire.ErrNotFound, "no /a/b here"), false, "no /a/b here"},
		{hostErr(wire.ErrInvalid, "bad path /srv/filex/a"), true, "bad path <server path>"},
		{hostErr(wire.ErrPermissionDenied, "(/srv/filex/a/b)"), true, "(<server path>)"},
		{errors.New("read /srv/filex/spool/x: EOF"), false, "read <server path>: EOF"},
	}
	for _, c := range cases {
		he := asHostError(guestError(c.err, c.share))
		assert.Equal(t, c.want, he.Message, "%v (share %v)", c.err, c.share)
		assert.Equal(t, asHostError(c.err).Code, he.Code, "the code is kept")
	}
}

// engine_run's output tails name the files of its run directory, not where
// the server keeps it.
func TestHideRunDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "run-3")
	sep := string(os.PathSeparator)
	assert.Equal(t, "out.png: written, in . now", hideRunDir(dir+sep+"out.png: written, in "+dir+" now", dir))
	assert.Equal(t, "nothing here", hideRunDir("nothing here", dir))
	assert.Equal(t, "x "+sep+"y", hideRunDir("x "+sep+"y", ""))
}
