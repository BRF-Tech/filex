package wasmplugin

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── The streaming media tests' fixture (task #385) ─────────────────────
//
// A registry with no runtime: one app ("video", row 7) that holds
// files:read and media:stream and "runs" (a compiled entry nobody calls),
// a local storage with a film in it, a person, and a clock the test moves.
// The session manager is the real one; ffmpeg, ffprobe and the hardware
// are whatever each test puts in their place.

const mediaFilm = "films/clip.mp4"

type mediaFix struct {
	reg   *Registry
	m     *mediaManager
	drv   *local.Driver
	root  string
	app   *Installed
	user  *model.User
	film  []byte
	clock atomic.Int64
}

func newMediaFix(t *testing.T) *mediaFix {
	t.Helper()
	root := t.TempDir()
	drv := &local.Driver{}
	require.NoError(t, drv.Init(context.Background(), map[string]any{"root": root}))
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "spool"), 0o755))
	reg := &Registry{
		opts: Options{
			Dir: dir, BasePath: "/filex",
			StorageResolver: func(int64) (storage.Driver, error) { return drv, nil },
		},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	app := &Installed{
		Row:      &model.AppPlugin{ID: 7, Name: "video"},
		Manifest: &Manifest{}, Grants: NewGrants([]Permission{PermFilesRead, PermMediaStream}),
		logs: &logRing{}, compiled: &Compiled{},
	}
	reg.byName = map[string]*Installed{"video": app}
	reg.byID = map[int64]*Installed{7: app}

	f := &mediaFix{reg: reg, drv: drv, root: root, app: app, user: &model.User{ID: 41, Email: "ada@test.local", Enabled: true}}
	f.film = make([]byte, 256<<10)
	for i := range f.film {
		f.film[i] = byte(i * 7)
	}
	f.write(t, mediaFilm, f.film)
	f.clock.Store(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC).UnixNano())
	f.m = reg.media()
	f.m.now = func() time.Time { return time.Unix(0, f.clock.Load()).UTC() }
	// The tests sweep themselves; the reaper's own tick never comes.
	f.m.reapEvery = time.Hour
	t.Cleanup(f.m.closeAll)
	return f
}

func (f *mediaFix) write(t *testing.T, rel string, b []byte) {
	t.Helper()
	full := filepath.Join(f.root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(t, os.WriteFile(full, b, 0o644))
}

func (f *mediaFix) advance(d time.Duration) { f.clock.Add(int64(d)) }

// scope is a screen call of the person in the app, with the film as in:0.
func (f *mediaFix) scope(mut func(*Scope)) *Scope {
	s := &Scope{
		plugin: f.app, reg: f.reg, storageID: 1, drv: f.drv, actor: f.user,
		files: map[string]*scopeFile{}, handles: map[uint64]*handle{},
	}
	s.AddInput(mediaFilm, int64(len(f.film)), "video/mp4")
	if mut != nil {
		mut(s)
	}
	return s
}

// openDirect opens a direct session on the film for a person in an app.
func (f *mediaFix) openDirect(t *testing.T, app string, pluginID, userID int64) *wire.MediaStream {
	t.Helper()
	out, err := f.m.open(mediaOpen{
		app: app, pluginID: pluginID, userID: userID,
		file: mediaFile{storageID: 1, rel: mediaFilm, size: int64(len(f.film))},
		mode: wire.MediaModeDirect, contentType: "video/mp4",
	})
	require.NoError(t, err)
	return out
}

// openTranscode opens a transcode session (the limits judged by open alone:
// no ffmpeg runs until the address is read).
func (f *mediaFix) openTranscode(app string, pluginID, userID int64, args ...string) (*wire.MediaStream, error) {
	return f.m.open(mediaOpen{
		app: app, pluginID: pluginID, userID: userID,
		file: mediaFile{storageID: 1, rel: mediaFilm, size: int64(len(f.film))},
		mode: wire.MediaModeTranscode, hwaccel: wire.MediaHWNone, args: args, contentType: "video/mp4",
	})
}

// call runs a JSON host function the way jsonFn does after its gates.
func callMedia(t *testing.T, h jsonHandler, s *Scope, req any) (any, error) {
	t.Helper()
	b, err := json.Marshal(req)
	require.NoError(t, err)
	// As the screen's door calls it: with what the person signed in with.
	return h(WithMediaGrant(context.Background(), MediaGrant{}), s, b)
}

// mediaWho is a person as a session's owner.
func mediaWho(userID int64) mediaOwner { return mediaOwner{userID: userID} }

// hostCode is a host error's code, "" for nil.
func hostCode(err error) string {
	if err == nil {
		return ""
	}
	if he, ok := err.(*hostError); ok {
		return he.Code
	}
	return "?"
}

// tokenOf is the browser token at the end of a stream address.
func tokenOf(url string) string {
	return url[strings.LastIndex(url, "/")+1:]
}
