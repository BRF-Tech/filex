package wasmplugin

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── Stream sessions: tokens, limits, life (task #385) ──────────────────

// A session's address is path-absolute under the base path, names the app,
// and carries a token of 32 random bytes that is kept only as its hash.
func TestMediaSession_TheAddressAndItsToken(t *testing.T) {
	f := newMediaFix(t)
	a := f.openDirect(t, "video", 7, 41)
	b := f.openDirect(t, "video", 7, 41)

	assert.True(t, strings.HasPrefix(a.URL, "/filex/_appui/_media/video/"), a.URL)
	tok := tokenOf(a.URL)
	assert.Len(t, tok, 43, "32 bytes, base64url")
	assert.NotEqual(t, tok, tokenOf(b.URL), "unguessable: never the same twice")
	assert.True(t, strings.HasPrefix(a.Session, "ms_"))
	assert.NotEqual(t, a.Session, b.Session)
	assert.Equal(t, wire.MediaModeDirect, a.Mode)
	assert.Equal(t, "video/mp4", a.ContentType)
	assert.Equal(t, 300, a.IdleTimeoutS)
	assert.Equal(t, time.Unix(0, f.clock.Load()).UTC().Add(240*time.Minute), a.ExpiresAt)

	f.m.mu.Lock()
	s := f.m.byID[a.Session]
	for k := range f.m.byToken {
		assert.NotContains(t, string(k[:]), tok, "the token is not kept, only its hash")
	}
	f.m.mu.Unlock()
	require.NotNil(t, s)
	assert.Equal(t, tokenKey(tok), s.tokenKey)
	assert.NotEqual(t, s.src, tok, "the source token is another token")

	assert.Same(t, s, f.m.byBrowserToken("video", tok))
	assert.Nil(t, f.m.byBrowserToken("other", tok), "another app's path: the same answer as no session")
	assert.Nil(t, f.m.byBrowserToken("video", tok[:42]+"x"), "one character off")
	assert.Nil(t, f.m.byBrowserToken("video", "short"))

	_, ok := f.m.srcFor(s.src)
	assert.True(t, ok, "the loopback serves the session's file under its source token")
	_, ok = f.m.srcFor(tok)
	assert.False(t, ok, "the browser token is no source token")
}

// The base path is the registry's: "" at the root.
func TestMediaSession_AddressAtTheRoot(t *testing.T) {
	f := newMediaFix(t)
	f.reg.opts.BasePath = ""
	a := f.openDirect(t, "video", 7, 41)
	assert.True(t, strings.HasPrefix(a.URL, "/_appui/_media/video/"), a.URL)
}

// A person over a limit in the SAME app replaces their oldest session there;
// sessions of another app are never touched (busy); the server's transcode
// limit is busy too, and a refused open ends nothing.
func TestMediaSession_Limits(t *testing.T) {
	f := newMediaFix(t)
	f.m.setLimits(MediaLimits{MaxTranscodes: 2, MaxTranscodesPerUser: 1, MaxSessionsPerUser: 8, IdleTimeout: time.Minute, SessionTTL: time.Hour})

	first, err := f.openTranscode("video", 7, 41)
	require.NoError(t, err)
	f.advance(time.Second)
	second, err := f.openTranscode("video", 7, 41)
	require.NoError(t, err, "the same app: the oldest makes way")
	st, err := f.m.state("video", mediaWho(41), first.Session)
	require.NoError(t, err)
	assert.False(t, st.Open)
	assert.Equal(t, wire.MediaEndedReplaced, st.Ended)
	assert.Nil(t, f.m.byBrowserToken("video", tokenOf(first.URL)), "a replaced session's address stops answering")

	// Another person fills the server's second transcode.
	_, err = f.openTranscode("video", 7, 42)
	require.NoError(t, err)
	_, err = f.openTranscode("video", 7, 43)
	assert.Equal(t, wire.ErrBusy, hostCode(err), "the server's limit: %v", err)
	assert.Equal(t, wire.MediaActive{Transcodes: 2, Mine: 1}, f.m.active(mediaWho(41)))

	// The person's transcode held by another app: busy, and theirs stays.
	f.m.setLimits(MediaLimits{MaxTranscodes: 4, MaxTranscodesPerUser: 1, MaxSessionsPerUser: 8, IdleTimeout: time.Minute, SessionTTL: time.Hour})
	_, err = f.openTranscode("other", 9, 41)
	assert.Equal(t, wire.ErrBusy, hostCode(err), "%v", err)
	st, err = f.m.state("video", mediaWho(41), second.Session)
	require.NoError(t, err)
	assert.True(t, st.Open, "a refused open ends nothing")

	// An app removed and installed again is another app (its row id).
	_, err = f.openTranscode("video", 8, 41)
	assert.Equal(t, wire.ErrBusy, hostCode(err), "same name, another row: not the same app")

	// Server full, own session could make way: still busy when making way
	// does not bring the count under the limit... and nothing ends.
	f.m.setLimits(MediaLimits{MaxTranscodes: 2, MaxTranscodesPerUser: 2, MaxSessionsPerUser: 8, IdleTimeout: time.Minute, SessionTTL: time.Hour})
	_, err = f.openTranscode("video", 7, 41)
	assert.Equal(t, wire.ErrBusy, hostCode(err), "the server runs two and none of the person's had to make way")
	st, _ = f.m.state("video", mediaWho(41), second.Session)
	assert.True(t, st.Open)
}

// Transcoding switched off (0) refuses a transcode and leaves direct alone.
func TestMediaSession_TranscodingOff(t *testing.T) {
	f := newMediaFix(t)
	f.m.setLimits(MediaLimits{MaxTranscodes: 0, MaxTranscodesPerUser: 1, MaxSessionsPerUser: 8, IdleTimeout: time.Minute, SessionTTL: time.Hour})
	_, err := f.openTranscode("video", 7, 41)
	assert.Equal(t, wire.ErrUnavailable, hostCode(err))
	assert.Contains(t, err.Error(), "switched off")
	f.openDirect(t, "video", 7, 41)
}

// The sessions of either mode: the person's oldest in the app makes way.
func TestMediaSession_SessionsPerPerson(t *testing.T) {
	f := newMediaFix(t)
	f.m.setLimits(MediaLimits{MaxTranscodes: 2, MaxTranscodesPerUser: 1, MaxSessionsPerUser: 2, IdleTimeout: time.Minute, SessionTTL: time.Hour})
	a := f.openDirect(t, "video", 7, 41)
	f.advance(time.Second)
	b := f.openDirect(t, "video", 7, 41)
	f.advance(time.Second)
	c := f.openDirect(t, "video", 7, 41)
	sa, _ := f.m.state("video", mediaWho(41), a.Session)
	sb, _ := f.m.state("video", mediaWho(41), b.Session)
	sc, _ := f.m.state("video", mediaWho(41), c.Session)
	assert.Equal(t, wire.MediaEndedReplaced, sa.Ended, "the oldest")
	assert.True(t, sb.Open)
	assert.True(t, sc.Open)

	_, err := f.m.open(mediaOpen{app: "other", pluginID: 9, userID: 41, file: mediaFile{storageID: 1, rel: mediaFilm, size: 1}, mode: wire.MediaModeDirect, contentType: "video/mp4"})
	assert.Equal(t, wire.ErrBusy, hostCode(err), "both are another app's")
}

// State and close answer only the same person in the same app; somebody
// else's session is "no such session", like one that never was.
func TestMediaSession_StateAndCloseAreThePersonsInTheApp(t *testing.T) {
	f := newMediaFix(t)
	a := f.openDirect(t, "video", 7, 41)

	_, err := f.m.state("video", mediaWho(42), a.Session)
	assert.Equal(t, wire.ErrNotFound, hostCode(err), "another person")
	_, err = f.m.state("other", mediaWho(41), a.Session)
	assert.Equal(t, wire.ErrNotFound, hostCode(err), "another app")
	assert.Equal(t, wire.ErrNotFound, hostCode(f.m.closeSession("video", mediaWho(42), a.Session)))
	assert.Equal(t, wire.ErrNotFound, hostCode(f.m.closeSession("video", mediaWho(41), "ms_nope")))

	st, err := f.m.state("video", mediaWho(41), a.Session)
	require.NoError(t, err)
	assert.True(t, st.Open)
	assert.False(t, st.Running)
	assert.Nil(t, st.LastExit)

	require.NoError(t, f.m.closeSession("video", mediaWho(41), a.Session))
	st, err = f.m.state("video", mediaWho(41), a.Session)
	require.NoError(t, err)
	assert.Equal(t, wire.MediaEndedClosed, st.Ended)
	assert.Nil(t, f.m.byBrowserToken("video", tokenOf(a.URL)))
	f.m.mu.Lock()
	assert.Empty(t, f.m.bySrc, "the loopback token went with it")
	f.m.mu.Unlock()
	require.NoError(t, f.m.closeSession("video", mediaWho(41), a.Session), "closing twice is fine")
	st, _ = f.m.state("video", mediaWho(41), a.Session)
	assert.Equal(t, wire.MediaEndedClosed, st.Ended, "the first reason stays")
}

// Idle ends a session that delivered nothing for the idle time; the life
// ends any session; an ended one is answered for a minute, then forgotten.
func TestMediaSession_IdleLifeAndForgetting(t *testing.T) {
	f := newMediaFix(t)
	f.m.setLimits(MediaLimits{MaxTranscodes: 2, MaxTranscodesPerUser: 1, MaxSessionsPerUser: 8, IdleTimeout: time.Minute, SessionTTL: 10 * time.Minute})
	idle := f.openDirect(t, "video", 7, 41)
	busy := f.openDirect(t, "video", 7, 41)
	f.m.mu.Lock()
	bs := f.m.byID[busy.Session]
	f.m.mu.Unlock()

	for i := 0; i < 3; i++ {
		f.advance(30 * time.Second)
		bs.touch(f.m.now(), 1024)
		f.m.sweep()
	}
	si, _ := f.m.state("video", mediaWho(41), idle.Session)
	sb, _ := f.m.state("video", mediaWho(41), busy.Session)
	assert.Equal(t, wire.MediaEndedIdle, si.Ended)
	assert.True(t, sb.Open, "it kept delivering")
	assert.Equal(t, int64(3*1024), sb.BytesSent)

	f.advance(9 * time.Minute)
	bs.touch(f.m.now(), 1)
	f.m.sweep()
	sb, _ = f.m.state("video", mediaWho(41), busy.Session)
	assert.Equal(t, wire.MediaEndedExpired, sb.Ended, "ten minutes is the most, delivering or not")

	f.advance(time.Minute)
	more, _ := f.m.sweep()
	_, err := f.m.state("video", mediaWho(41), idle.Session)
	assert.Equal(t, wire.ErrNotFound, hostCode(err), "forgotten a minute after it ended")
	assert.False(t, more, "nothing left: the reaper stops")
}

// ⚠ Task #385: the limits are live (Admin → Settings → Plugins), and the
// reaper read the idle timeout in force, so lowering it ended the sessions
// open sooner than the idle_timeout_s their app was told. A session keeps the
// idle timeout and the end time it was opened with; the sessions opened after
// the change get the new ones.
func TestMediaSession_AChangedIdleTimeoutHoldsTheNextSessions(t *testing.T) {
	f := newMediaFix(t)
	f.m.setLimits(MediaLimits{MaxTranscodes: 2, MaxTranscodesPerUser: 1, MaxSessionsPerUser: 8, IdleTimeout: 5 * time.Minute, SessionTTL: time.Hour})
	before := f.openDirect(t, "video", 7, 41)
	assert.Equal(t, 300, before.IdleTimeoutS)

	f.m.setLimits(MediaLimits{MaxTranscodes: 2, MaxTranscodesPerUser: 1, MaxSessionsPerUser: 8, IdleTimeout: time.Minute, SessionTTL: time.Hour})
	after := f.openDirect(t, "video", 7, 41)
	assert.Equal(t, 60, after.IdleTimeoutS)

	f.advance(2 * time.Minute)
	f.m.sweep()
	sb, _ := f.m.state("video", mediaWho(41), before.Session)
	sa, _ := f.m.state("video", mediaWho(41), after.Session)
	assert.True(t, sb.Open, "opened with five minutes, told five minutes")
	assert.Equal(t, wire.MediaEndedIdle, sa.Ended, "opened with one minute")

	f.advance(3 * time.Minute)
	f.m.sweep()
	sb, _ = f.m.state("video", mediaWho(41), before.Session)
	assert.Equal(t, wire.MediaEndedIdle, sb.Ended)
}

// An address read after its life is over ends the session there and then.
func TestMediaSession_AnExpiredAddressEndsItsSession(t *testing.T) {
	f := newMediaFix(t)
	a := f.openDirect(t, "video", 7, 41)
	f.advance(241 * time.Minute)
	assert.Nil(t, f.m.byBrowserToken("video", tokenOf(a.URL)))
	st, _ := f.m.state("video", mediaWho(41), a.Session)
	assert.Equal(t, wire.MediaEndedExpired, st.Ended)
}

// The access is asked again every 30 seconds while a session is read: the
// app still installed (the same row), running and granted media:stream, the
// person still allowed the file. Gone, the session ends ("access").
func TestMediaSession_AccessIsAskedAgain(t *testing.T) {
	f := newMediaFix(t)
	allowed := true
	asked := 0
	f.reg.SetMediaAccess(func(_ context.Context, q MediaAccessQuery) bool {
		asked++
		assert.Equal(t, int64(41), q.UserID)
		assert.Equal(t, int64(1), q.StorageID)
		assert.Equal(t, mediaFilm, q.Rel)
		return allowed
	})
	a := f.openDirect(t, "video", 7, 41)
	f.m.mu.Lock()
	s := f.m.byID[a.Session]
	f.m.mu.Unlock()

	assert.True(t, f.m.checkAccess(context.Background(), s))
	assert.Equal(t, 0, asked, "not before 30 seconds")
	f.advance(31 * time.Second)
	assert.True(t, f.m.checkAccess(context.Background(), s))
	assert.Equal(t, 1, asked)

	f.advance(31 * time.Second)
	allowed = false
	assert.False(t, f.m.checkAccess(context.Background(), s))
	st, _ := f.m.state("video", mediaWho(41), a.Session)
	assert.Equal(t, wire.MediaEndedAccess, st.Ended)

	for why, change := range map[string]func(){
		"the grant is gone": func() { f.app.Grants = NewGrants([]Permission{PermFilesRead}) },
		"the app stopped":   func() { f.app.compiled = nil },
		"another row, same name": func() {
			f.reg.byName["video"] = &Installed{Row: &model.AppPlugin{ID: 8, Name: "video"}, Grants: f.app.Grants, compiled: &Compiled{}}
		},
	} {
		allowed = true
		f.app.Grants = NewGrants([]Permission{PermFilesRead, PermMediaStream})
		f.app.compiled = &Compiled{}
		f.reg.byName["video"] = f.app
		b := f.openDirect(t, "video", 7, 41)
		f.m.mu.Lock()
		bs := f.m.byID[b.Session]
		f.m.mu.Unlock()
		change()
		f.advance(31 * time.Second)
		assert.False(t, f.m.checkAccess(context.Background(), bs), why)
		st, _ := f.m.state("video", mediaWho(41), b.Session)
		assert.Equal(t, wire.MediaEndedAccess, st.Ended, why)
	}
}

// The reaper asks the access of a session being read, not only when a
// request starts: a film is one request that lasts two hours.
func TestMediaSession_TheReaperAsksTheSessionsBeingRead(t *testing.T) {
	f := newMediaFix(t)
	f.reg.SetMediaAccess(func(context.Context, MediaAccessQuery) bool { return false })
	a := f.openDirect(t, "video", 7, 41)
	idle := f.openDirect(t, "video", 7, 41)
	f.m.mu.Lock()
	s := f.m.byID[a.Session]
	cancelled := false
	q := &mediaReq{cancel: func() { cancelled = true }}
	s.reqs[q] = struct{}{}
	f.m.mu.Unlock()

	f.advance(31 * time.Second)
	s.touch(f.m.now(), 1)
	_, reading := f.m.sweep()
	require.Len(t, reading, 1, "only the session with a request in flight")
	assert.Same(t, s, reading[0])
	f.m.checkAccess(context.Background(), reading[0])
	st, _ := f.m.state("video", mediaWho(41), a.Session)
	assert.Equal(t, wire.MediaEndedAccess, st.Ended)
	assert.True(t, cancelled, "its request is cut off")
	si, _ := f.m.state("video", mediaWho(41), idle.Session)
	assert.True(t, si.Open, "a session nobody reads is the idle clock's")
}

// Ending a session stops its ffmpeg and every request of it; filex
// stopping ends them all ("stopped") and refuses new ones.
func TestMediaSession_EndingStopsWhatRuns(t *testing.T) {
	f := newMediaFix(t)
	a, err := f.openTranscode("video", 7, 41)
	require.NoError(t, err)
	f.m.mu.Lock()
	s := f.m.byID[a.Session]
	f.m.mu.Unlock()
	stopped := 0
	require.Equal(t, runTaken, f.m.takeRun(s, &mediaRun{cancel: func() { stopped++ }}))
	require.Equal(t, runTaken, f.m.takeRun(s, &mediaRun{cancel: func() { stopped += 10 }}), "a new request replaces the run")
	assert.Equal(t, 1, stopped, "the first run was stopped")
	st, _ := f.m.state("video", mediaWho(41), a.Session)
	assert.True(t, st.Running)
	assert.Equal(t, 2, st.Runs)

	f.m.closeAll()
	assert.Equal(t, 11, stopped)
	st, _ = f.m.state("video", mediaWho(41), a.Session)
	assert.Equal(t, wire.MediaEndedStopped, st.Ended)
	_, err = f.openTranscode("video", 7, 41)
	assert.Equal(t, wire.ErrUnavailable, hostCode(err), "filex is stopping")
	f.m.closeAll()
}

// A run's end is recorded with the error output, the source address
// scrubbed: the source token is filex's alone.
func TestMediaSession_TheErrorOutputNeverCarriesTheSourceToken(t *testing.T) {
	token := "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_AbCd"
	input := "http://127.0.0.1:41234/src/" + token
	tail := newScrubTail(4096, input, token)
	_, _ = tail.Write([]byte(input + ": Invalid data found when processing input"))
	got := tail.String()
	assert.Equal(t, "<input>: Invalid data found when processing input", got)
	assert.NotContains(t, got, "AbCdEf")
}

// The limits are held to their floors whatever a caller passes.
func TestMediaLimits_Floors(t *testing.T) {
	l := MediaLimits{MaxTranscodes: -3, IdleTimeout: time.Second}.normal()
	assert.Equal(t, 0, l.MaxTranscodes)
	assert.Equal(t, 1, l.MaxTranscodesPerUser)
	assert.Equal(t, 1, l.MaxSessionsPerUser)
	assert.Equal(t, 15*time.Second, l.IdleTimeout)
	assert.Equal(t, time.Minute, l.SessionTTL)
	d := DefaultMediaLimits()
	assert.Equal(t, MediaLimits{MaxTranscodes: 2, MaxTranscodesPerUser: 1, MaxSessionsPerUser: 8, IdleTimeout: 300 * time.Second, SessionTTL: 240 * time.Minute}, d)
	assert.Equal(t, wire.MediaLimits{MaxTranscodes: 2, MaxTranscodesPerUser: 1, MaxSessionsPerUser: 8, IdleTimeoutS: 300, SessionTTLS: 14400}, d.wire())
}
