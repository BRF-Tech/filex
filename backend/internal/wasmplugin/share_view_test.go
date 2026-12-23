package wasmplugin

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── An app's viewer on a share link (share_view.go, filex 0.63) ─────────

// settingsStore is the settings table alone: what "Run on share links"
// reads and writes. Every other method of db.Store is nil and panics, so a
// test that reaches one finds out.
type settingsStore struct {
	db.Store
	mu   sync.Mutex
	vals map[string]string
}

func (s *settingsStore) GetSetting(_ context.Context, key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.vals[key]
	if !ok {
		return "", sql.ErrNoRows
	}
	return v, nil
}

func (s *settingsStore) UpsertSetting(_ context.Context, key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vals[key] = value
	return nil
}

// GetNodeByPath: the catalogue knows no file (a stream session is bound to
// what the storage says of it).
func (s *settingsStore) GetNodeByPath(context.Context, int64, string) (*model.Node, error) {
	return nil, sql.ErrNoRows
}

func (s *settingsStore) DeleteSettingsWithPrefix(_ context.Context, prefix string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.vals {
		if strings.HasPrefix(k, prefix) {
			delete(s.vals, k)
		}
	}
	return nil
}

// newShareFix is the media fixture with a player view and a settings table.
func newShareFix(t *testing.T) *mediaFix {
	t.Helper()
	f := newMediaFix(t)
	f.app.Manifest.Views = []wire.View{{ID: "player", Placement: "viewer", UI: "index.html", Applies: wire.Applies{Kind: "file", Ext: []string{"mp4"}}}}
	f.app.state = StateRunning
	f.reg.opts.Store = &settingsStore{vals: map[string]string{}}
	return f
}

// openShare opens a session for one visit of a share link.
func (f *mediaFix) openShare(shareID int64, visit, mode string, alive func(context.Context) bool) (*wire.MediaStream, error) {
	o := mediaOpen{
		app: "video", pluginID: 7, shareID: shareID, visit: visit, alive: alive,
		file: mediaFile{storageID: 1, rel: mediaFilm, size: int64(len(f.film))},
		mode: mode, contentType: "video/mp4",
	}
	if mode == wire.MediaModeTranscode {
		o.hwaccel = wire.MediaHWNone
	}
	return f.m.open(o)
}

func linkAlways(context.Context) bool { return true }

// linkScope is the share scope of a visit, with the film as in:0 told by
// its place in the link.
func (f *mediaFix) linkScope(shareID int64, visit string, claim func(context.Context) bool) *Scope {
	s := &Scope{
		plugin: f.app, reg: f.reg, storageID: 1, drv: f.drv,
		files: map[string]*scopeFile{}, handles: map[uint64]*handle{},
		share: &shareScope{id: shareID, visit: visit, alive: func(context.Context, string) bool { return true }, claim: claim},
	}
	ref := s.AddInput(mediaFilm, int64(len(f.film)), "video/mp4")
	s.files[ref.Ref].Shown = "clip.mp4"
	return s
}

// Off until an administrator turns it on, and only for a viewer with an
// interface of its own that needs no user permission. The manifest has no
// say; a stored switch without such a view is off.
func TestShareLinks_OffUntilTheAdministratorTurnsItOn(t *testing.T) {
	f := newShareFix(t)
	ctx := context.Background()

	ans, err := f.reg.ShareLinks(ctx, 7)
	require.NoError(t, err)
	assert.False(t, ans.Enabled)
	assert.Equal(t, []string{"player"}, ans.Viewers)
	assert.False(t, f.reg.shareLinksOnName(ctx, "video"))
	assert.Empty(t, f.reg.ShareViewers(ctx, nil))
	_, _, err = f.reg.ShareView(ctx, nil, "video", "player")
	var ce *CallError
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, CodeUnsupported, ce.Code)

	ans, err = f.reg.PutShareLinks(ctx, 7, true)
	require.NoError(t, err)
	assert.True(t, ans.Enabled)
	_, v, err := f.reg.ShareView(ctx, nil, "video", "player")
	require.NoError(t, err)
	assert.Equal(t, "player", v.ID)

	f.app.Manifest.Views = append(f.app.Manifest.Views,
		wire.View{ID: "editor", Placement: "modal", UI: "editor.html"},
		wire.View{ID: "surface", Placement: "viewer"},
		wire.View{ID: "private", Placement: "viewer", UI: "private.html", Requires: "watch"},
	)
	for _, id := range []string{"editor", "surface", "private", "nope"} {
		_, _, err := f.reg.ShareView(ctx, nil, "video", id)
		assert.Error(t, err, id)
	}

	f.app.Manifest.Views = nil
	_, err = f.reg.PutShareLinks(ctx, 7, true)
	var ie *InstallError
	require.ErrorAs(t, err, &ie)
	assert.Equal(t, ErrCodeNoShareViewer, ie.Code)
	assert.False(t, f.reg.shareLinksOnName(ctx, "video"), "a stored switch is not enough without a viewer")
}

// The share scope reaches reading the file, the settings and media_* - and
// a host function added later is refused there until somebody adds it to
// the list on purpose.
func TestShareScope_ReadsAndPlaysAndNothingElse(t *testing.T) {
	allowed := map[string]bool{
		"file_open": true, "file_read": true, "file_close": true, "file_read_at": true,
		"settings_get": true, "engine_available": true,
		"media_capabilities": true, "media_probe": true,
		"media_stream_open": true, "media_stream_state": true, "media_stream_close": true,
	}
	names := map[string]bool{}
	for _, fn := range hostFunctions() {
		names[fn.Name] = true
		assert.Equal(t, allowed[fn.Name], shareHostFns[fn.Name], fn.Name)
	}
	for n := range shareHostFns {
		assert.True(t, names[n], "%s is not a host function", n)
	}
	for _, n := range []string{"file_create", "file_write", "state_set", "state_get", "data_put", "notify_send", "mail_send", "http_request", "asset_fetch", "share_create", "engine_run", "file_lock", "host_sign"} {
		assert.False(t, shareHostFns[n], n)
	}
}

// A visitor is told where the file is in the link, never where it is on
// the server, and the file is read-only to them.
func TestShareScope_TellsTheFileByItsPlaceInTheLink(t *testing.T) {
	f := newShareFix(t)
	s := f.linkScope(5, "visit-aaaaaaaaaaaa", linkAlways)
	in := s.Inputs()
	require.Len(t, in, 1)
	assert.Equal(t, "clip.mp4", in[0].PathRel)
	assert.Empty(t, in[0].Path)
	assert.True(t, in[0].ReadOnly)
	assert.NotContains(t, in[0].PathRel, "films")
}

// One transcode per link, every visit of it together; one visit's new
// stream never ends another visit's, and a visit's sessions are its own to
// read and close. Links run half the server's transcodes (task #388): of
// the default two, one, and the other is the people's.
func TestMediaShare_OneTranscodePerLinkVisitsApart(t *testing.T) {
	f := newShareFix(t)
	a := mediaOwner{shareID: 5, visit: "visit-a"}

	a1, err := f.openShare(5, "visit-a", wire.MediaModeTranscode, linkAlways)
	require.NoError(t, err)
	_, err = f.openShare(5, "visit-b", wire.MediaModeTranscode, linkAlways)
	assert.Equal(t, wire.ErrBusy, hostCode(err), "the link's one transcode is taken")
	st, err := f.m.state("video", a, a1.Session)
	require.NoError(t, err)
	assert.True(t, st.Open, "and the first visitor's is not ended to make room")

	a2, err := f.openShare(5, "visit-a", wire.MediaModeTranscode, linkAlways)
	require.NoError(t, err, "the same visit's new transcode replaces its old one")
	st, _ = f.m.state("video", a, a1.Session)
	assert.Equal(t, wire.MediaEndedReplaced, st.Ended)

	_, err = f.openShare(6, "visit-c", wire.MediaModeTranscode, linkAlways)
	assert.Equal(t, wire.ErrBusy, hostCode(err), "the links' one transcode is taken")
	_, err = f.openTranscode("video", 7, 41)
	require.NoError(t, err, "the last one is kept for the people signed in")
	_, err = f.openTranscode("video", 7, 42)
	assert.Equal(t, wire.ErrBusy, hostCode(err), "the server's two are running")
	assert.Equal(t, wire.MediaActive{Transcodes: 2, Mine: 1}, f.m.active(mediaOwner{shareID: 5, visit: "visit-z"}))

	_, err = f.m.state("video", mediaOwner{shareID: 5, visit: "visit-b"}, a2.Session)
	assert.Equal(t, wire.ErrNotFound, hostCode(err), "another visit's session is no session")
	assert.Equal(t, wire.ErrNotFound, hostCode(f.m.closeSession("video", mediaWho(41), a2.Session)))
	assert.Equal(t, wire.ErrNotFound, hostCode(f.m.closeSession("video", mediaOwner{shareID: 6, visit: "visit-a"}, a2.Session)))
	require.NoError(t, f.m.closeSession("video", a, a2.Session))
}

// A link's session asks again whether the link still serves the file and
// whether the app may still run on links; a revoke, or the administrator
// turning the app off on links, ends the link's sessions at once - and a
// person's are not touched.
func TestMediaShare_TheLinkIsAskedAgain(t *testing.T) {
	f := newShareFix(t)
	ctx := context.Background()
	_, err := f.reg.PutShareLinks(ctx, 7, true)
	require.NoError(t, err)

	var live atomic.Bool
	live.Store(true)
	ms, err := f.openShare(5, "visit-a", wire.MediaModeDirect, func(context.Context) bool { return live.Load() })
	require.NoError(t, err)
	s := f.m.byBrowserToken("video", tokenOf(ms.URL))
	require.NotNil(t, s)
	f.advance(mediaAccessEvery)
	assert.True(t, f.m.checkAccess(ctx, s), "the link still serves the file")
	live.Store(false)
	f.advance(mediaAccessEvery)
	assert.False(t, f.m.checkAccess(ctx, s))
	st, _ := f.m.state("video", mediaOwner{shareID: 5, visit: "visit-a"}, ms.Session)
	assert.Equal(t, wire.MediaEndedAccess, st.Ended)

	onLink, err := f.openShare(5, "visit-a", wire.MediaModeDirect, linkAlways)
	require.NoError(t, err)
	mine := f.openDirect(t, "video", 7, 41)
	_, err = f.reg.PutShareLinks(ctx, 7, false)
	require.NoError(t, err)
	st, _ = f.m.state("video", mediaOwner{shareID: 5, visit: "visit-a"}, onLink.Session)
	assert.Equal(t, wire.MediaEndedAccess, st.Ended, "turned off: the link's sessions end")
	st, _ = f.m.state("video", mediaWho(41), mine.Session)
	assert.True(t, st.Open, "a person's do not")

	_, err = f.reg.PutShareLinks(ctx, 7, true)
	require.NoError(t, err)
	nine, err := f.openShare(9, "visit-a", wire.MediaModeDirect, linkAlways)
	require.NoError(t, err)
	ten, err := f.openShare(10, "visit-a", wire.MediaModeDirect, linkAlways)
	require.NoError(t, err)
	f.reg.EndShareMedia(9)
	st, _ = f.m.state("video", mediaOwner{shareID: 9, visit: "visit-a"}, nine.Session)
	assert.Equal(t, wire.MediaEndedAccess, st.Ended, "revoked")
	st, _ = f.m.state("video", mediaOwner{shareID: 10, visit: "visit-a"}, ten.Session)
	assert.True(t, st.Open, "another link")

	// Without the switch the link's session ends at its next check, even
	// while the link serves the file.
	tens := f.m.byBrowserToken("video", tokenOf(ten.URL))
	require.NotNil(t, tens)
	f.reg.opts.Store.(*settingsStore).vals[shareLinksKey("video")] = ""
	f.advance(mediaAccessEvery)
	assert.False(t, f.m.checkAccess(ctx, tens))
}

// Through the host function: a visitor's open spends one of the link's
// downloads; a link with none left gets no session, and nothing stays open.
func TestMediaShare_AnOpenSpendsADownload(t *testing.T) {
	f := newShareFix(t)
	req := map[string]any{"ref": "in:0", "mode": "direct"}
	var spent atomic.Int32
	left := int32(1)
	claim := func(context.Context) bool { return spent.Add(1) <= left }

	out, err := callMedia(t, hfMediaStreamOpen, f.linkScope(5, "visit-a", claim), req)
	require.NoError(t, err)
	ms := out.(*wire.MediaStream)
	assert.EqualValues(t, 1, spent.Load())

	_, err = callMedia(t, hfMediaStreamOpen, f.linkScope(5, "visit-a", claim), req)
	assert.Equal(t, wire.ErrPermissionDenied, hostCode(err), "no downloads left")
	assert.Equal(t, wire.MediaActive{}, f.m.active(mediaOwner{}), "direct sessions are no transcodes")
	open := 0
	f.m.mu.Lock()
	for _, s := range f.m.byID {
		if s.ended == "" {
			open++
		}
	}
	f.m.mu.Unlock()
	assert.Equal(t, 1, open, "the refused one was closed")

	st, err := callMedia(t, hfMediaStreamState, f.linkScope(5, "visit-a", claim), map[string]any{"session": ms.Session})
	require.NoError(t, err)
	assert.True(t, st.(*wire.MediaStreamState).Open)
	_, err = callMedia(t, hfMediaStreamState, f.linkScope(5, "visit-b", claim), map[string]any{"session": ms.Session})
	assert.Equal(t, wire.ErrNotFound, hostCode(err))
	_, err = callMedia(t, hfMediaStreamState, f.scope(nil), map[string]any{"session": ms.Session})
	assert.Equal(t, wire.ErrNotFound, hostCode(err), "a person is not the link")
}

// A link's viewer opens the kinds it names and nothing else.
func TestShareViewOpens_TheKindsItNames(t *testing.T) {
	v := &wire.View{Applies: wire.Applies{Kind: "file", Ext: []string{"mp4", "MKV"}, Mime: []string{"audio/*", "video/webm"}}}
	for name, mime := range map[string]string{"a.mp4": "", "A.MP4": "", "b.mkv": "", "c.ogg": "audio/ogg", "d": "video/webm; codecs=vp9"} {
		assert.True(t, ShareViewOpens(v, name, mime), name)
	}
	for name, mime := range map[string]string{"a.pdf": "application/pdf", "mp4": "", "a.mp4.txt": "text/plain", "e.mov": "video/quicktime", "f.": "", "g.bin": "audiox/y", ".mp4": ""} {
		assert.False(t, ShareViewOpens(v, name, mime), name)
	}
	assert.False(t, ShareViewOpens(nil, "a.mp4", ""))
}
