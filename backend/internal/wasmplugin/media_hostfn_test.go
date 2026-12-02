package wasmplugin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/enginebin"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── The media host functions' gates (task #385) ────────────────────────

// noFFmpeg stands in for a server without ffmpeg (the slim image).
func noFFmpeg(t *testing.T) {
	t.Helper()
	t.Cleanup(enginebin.SetForTest(map[string]string{}))
}

// fakeEncoders puts an ffmpeg in place whose listings are canned and whose
// trials all fail: software only.
func fakeEncoders(t *testing.T, f *mediaFix) {
	t.Helper()
	t.Cleanup(enginebin.SetForTest(map[string]string{"ffmpeg": "/opt/ff/ffmpeg", "ffprobe": "/opt/ff/ffprobe"}))
	f.m.hw.devices = func() []string { return nil }
	f.m.hw.run = func(_ context.Context, _ string, args []string) (string, error) {
		switch args[len(args)-1] {
		case "-encoders":
			return " V....D libx264              libx264 H.264\n A....D aac                  AAC\n", nil
		case "-hwaccels":
			return "Hardware acceleration methods:\nvaapi\nqsv\n", nil
		}
		return "", assert.AnError
	}
}

// A stream is opened from a screen of a person: never a job, a public page,
// the wake-up or a call without a person; files:read is needed too.
func TestMediaStreamOpen_WhoMayOpen(t *testing.T) {
	f := newMediaFix(t)
	req := map[string]any{"ref": "in:0", "mode": "direct"}

	out, err := callMedia(t, hfMediaStreamOpen, f.scope(nil), req)
	require.NoError(t, err)
	ms := out.(*wire.MediaStream)
	assert.Equal(t, "video/mp4", ms.ContentType, "direct: the file's own type")
	assert.True(t, strings.HasPrefix(ms.URL, "/filex/_appui/_media/video/"))

	for why, mut := range map[string]func(*Scope){
		"a job":         func(s *Scope) { s.writable = true },
		"a public page": func(s *Scope) { s.page = &model.Share{} },
		"the wake-up":   func(s *Scope) { s.system = true; s.actor = nil },
		"no person":     func(s *Scope) { s.actor = nil },
		"no files:read": func(s *Scope) {
			s.plugin = &Installed{Row: f.app.Row, Grants: NewGrants([]Permission{PermMediaStream})}
		},
		"an unknown ref":        func(s *Scope) { delete(s.files, "in:0") },
		"an output":             func(s *Scope) { s.files["in:0"].Output = true },
		"an asset":              func(s *Scope) { s.files["in:0"].Asset = true },
		"a spool file":          func(s *Scope) { s.files["in:0"].Path = "/tmp/x"; s.files["in:0"].Rel = "" },
		"no storage for a call": func(s *Scope) { s.storageID = 0 },
	} {
		_, err := callMedia(t, hfMediaStreamOpen, f.scope(mut), req)
		assert.Error(t, err, why)
	}
	_, err = callMedia(t, hfMediaStreamOpen, f.scope(func(s *Scope) { s.writable = true }), req)
	assert.Equal(t, wire.ErrPermissionDenied, hostCode(err))
	_, err = callMedia(t, hfMediaStreamOpen, f.scope(func(s *Scope) { delete(s.files, "in:0") }), req)
	assert.Equal(t, wire.ErrNotFound, hostCode(err))
}

// direct: the file's type when it is audio or video, else the app names
// one; never a type that is neither.
func TestMediaStreamOpen_DirectTypes(t *testing.T) {
	f := newMediaFix(t)
	notMedia := func(s *Scope) { s.files["in:0"].Mime = "application/octet-stream" }
	_, err := callMedia(t, hfMediaStreamOpen, f.scope(notMedia), map[string]any{"ref": "in:0", "mode": "direct"})
	assert.Equal(t, wire.ErrInvalid, hostCode(err))
	out, err := callMedia(t, hfMediaStreamOpen, f.scope(notMedia), map[string]any{"ref": "in:0", "mode": "direct", "content_type": "video/x-matroska"})
	require.NoError(t, err)
	assert.Equal(t, "video/x-matroska", out.(*wire.MediaStream).ContentType)
	for _, ct := range []string{"text/html", "image/svg+xml", "application/javascript", "video/mp4; codecs=x", "VIDEO/MP4"} {
		_, err := callMedia(t, hfMediaStreamOpen, f.scope(nil), map[string]any{"ref": "in:0", "mode": "direct", "content_type": ct})
		assert.Equal(t, wire.ErrInvalid, hostCode(err), ct)
	}
	withParams := func(s *Scope) { s.files["in:0"].Mime = "Audio/MPEG; charset=binary" }
	out, err = callMedia(t, hfMediaStreamOpen, f.scope(withParams), map[string]any{"ref": "in:0", "mode": "direct"})
	require.NoError(t, err)
	assert.Equal(t, "audio/mpeg", out.(*wire.MediaStream).ContentType)
}

// transcode: the argument rule, the hardware kinds this server has, and no
// ffmpeg at all.
func TestMediaStreamOpen_Transcode(t *testing.T) {
	f := newMediaFix(t)
	fakeEncoders(t, f)
	ok := map[string]any{"ref": "in:0", "mode": "transcode", "hwaccel": "auto",
		"args": []string{"-map", "0:v:0", "-c:v", "libx264", "-preset", "veryfast", "-c:a", "aac"}}
	out, err := callMedia(t, hfMediaStreamOpen, f.scope(nil), ok)
	require.NoError(t, err)
	ms := out.(*wire.MediaStream)
	assert.Equal(t, wire.MediaHWNone, ms.HWAccel, "auto on a server whose trials failed is software")
	assert.Equal(t, "video/mp4", ms.ContentType)

	for why, req := range map[string]map[string]any{
		"an input of its own":  {"ref": "in:0", "mode": "transcode", "args": []string{"-i", "http://example.com/x"}},
		"an output of its own": {"ref": "in:0", "mode": "transcode", "args": []string{"-c:v", "libx264", "/tmp/out.mp4"}},
		"a path in a value":    {"ref": "in:0", "mode": "transcode", "args": []string{"-vf", "subtitles=/etc/passwd"}},
		"a listening filter":   {"ref": "in:0", "mode": "transcode", "args": []string{"-vf", "zmq,scale=640:-2"}},
		"a hardware kind":      {"ref": "in:0", "mode": "transcode", "hwaccel": "cuda"},
		"a mode":               {"ref": "in:0", "mode": "hls"},
	} {
		_, err := callMedia(t, hfMediaStreamOpen, f.scope(nil), req)
		assert.Equal(t, wire.ErrInvalid, hostCode(err), why)
	}
	_, err = callMedia(t, hfMediaStreamOpen, f.scope(nil), map[string]any{"ref": "in:0", "mode": "transcode", "hwaccel": "vaapi"})
	assert.Equal(t, wire.ErrUnavailable, hostCode(err), "vaapi named, not available here")
	assert.Contains(t, err.Error(), "vaapi is not available")
}

func TestMediaStreamOpen_NoFFmpeg(t *testing.T) {
	f := newMediaFix(t)
	noFFmpeg(t)
	_, err := callMedia(t, hfMediaStreamOpen, f.scope(nil), map[string]any{"ref": "in:0", "mode": "transcode"})
	assert.Equal(t, wire.ErrUnavailable, hostCode(err))
	assert.Contains(t, err.Error(), "ffmpeg is not installed")
	_, err = callMedia(t, hfMediaStreamOpen, f.scope(nil), map[string]any{"ref": "in:0", "mode": "direct"})
	assert.NoError(t, err, "the file as it is needs no ffmpeg")
}

// media_capabilities answers the limits in force and the person's count.
func TestMediaCapabilities_AnswersLimitsAndCounts(t *testing.T) {
	f := newMediaFix(t)
	fakeEncoders(t, f)
	_, err := f.openTranscode("video", 7, 41)
	require.NoError(t, err)
	_, err = f.openTranscode("video", 7, 42)
	require.NoError(t, err)
	out, err := callMedia(t, hfMediaCapabilities, f.scope(nil), map[string]any{})
	require.NoError(t, err)
	caps := out.(wire.MediaCapabilities)
	assert.True(t, caps.Transcode)
	assert.True(t, caps.Probe)
	assert.Equal(t, []string{"aac", "libx264"}, caps.Encoders)
	assert.Equal(t, wire.MediaActive{Transcodes: 2, Mine: 1}, caps.Active)
	assert.Equal(t, 2, caps.Limits.MaxTranscodes)
}

// media_probe: a person's screen or job, never a public page; the clock is
// at most 60 seconds.
func TestMediaProbe_WhoMayProbe(t *testing.T) {
	f := newMediaFix(t)
	noFFmpeg(t)
	_, err := callMedia(t, hfMediaProbe, f.scope(func(s *Scope) { s.page = &model.Share{} }), map[string]any{"ref": "in:0"})
	assert.Equal(t, wire.ErrPermissionDenied, hostCode(err))
	_, err = callMedia(t, hfMediaProbe, f.scope(nil), map[string]any{"ref": "in:0", "timeout_s": 61})
	assert.Equal(t, wire.ErrInvalid, hostCode(err))
	_, err = callMedia(t, hfMediaProbe, f.scope(func(s *Scope) { s.writable = true }), map[string]any{"ref": "in:0"})
	assert.Equal(t, wire.ErrUnavailable, hostCode(err), "a job may probe; this server has no ffprobe")
	assert.Contains(t, err.Error(), "ffprobe is not installed")
}

// state and close: the person's own session in the app.
func TestMediaStreamStateAndClose_ThroughTheHostFunctions(t *testing.T) {
	f := newMediaFix(t)
	out, err := callMedia(t, hfMediaStreamOpen, f.scope(nil), map[string]any{"ref": "in:0", "mode": "direct"})
	require.NoError(t, err)
	id := out.(*wire.MediaStream).Session

	st, err := callMedia(t, hfMediaStreamState, f.scope(nil), map[string]any{"session": id})
	require.NoError(t, err)
	assert.True(t, st.(*wire.MediaStreamState).Open)
	other := func(s *Scope) { s.actor = &model.User{ID: 99, Enabled: true} }
	_, err = callMedia(t, hfMediaStreamState, f.scope(other), map[string]any{"session": id})
	assert.Equal(t, wire.ErrNotFound, hostCode(err))
	_, err = callMedia(t, hfMediaStreamClose, f.scope(other), map[string]any{"session": id})
	assert.Equal(t, wire.ErrNotFound, hostCode(err))
	res, err := callMedia(t, hfMediaStreamClose, f.scope(nil), map[string]any{"session": id})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"closed": true}, res)
}

// The host table registers the six functions, media:* behind the
// permission, file_read_at checking files:read itself; a thumbnail may use
// file_read_at and nothing else of them, a route none.
func TestMedia_HostTable(t *testing.T) {
	names := map[string]bool{}
	for _, fn := range hostFunctions() {
		names[fn.Name] = true
	}
	for _, n := range []string{"media_capabilities", "media_probe", "media_stream_open", "media_stream_state", "media_stream_close", "file_read_at"} {
		assert.True(t, names[n], n)
		assert.False(t, routeHostFns[n], "%s: a route reads its data and nothing else", n)
	}
	assert.True(t, thumbHostFns["file_read_at"])
	for _, n := range []string{"media_capabilities", "media_probe", "media_stream_open"} {
		assert.False(t, thumbHostFns[n], n)
	}
}

// ── file_read_at ───────────────────────────────────────────────────────

func readAt(t *testing.T, s *Scope, req map[string]any) ([]byte, error) {
	t.Helper()
	b, err := json.Marshal(req)
	require.NoError(t, err)
	return hfFileReadAt(context.Background(), s, b)
}

// A range of an input without a handle: the driver's ranged read, 1 MiB at
// most, 0x01 at or past the end.
func TestFileReadAt_ReadsARange(t *testing.T) {
	f := newMediaFix(t)
	out, err := readAt(t, f.scope(nil), map[string]any{"ref": "in:0", "offset": 1000, "max": 16})
	require.NoError(t, err)
	require.Equal(t, byte(0), out[0])
	assert.Equal(t, f.film[1000:1016], out[1:])

	n := len(f.film)
	out, err = readAt(t, f.scope(nil), map[string]any{"ref": "in:0", "offset": n - 4, "max": 16})
	require.NoError(t, err)
	assert.Equal(t, f.film[n-4:], out[1:], "the last bytes, short")
	out, err = readAt(t, f.scope(nil), map[string]any{"ref": "in:0", "offset": n})
	require.NoError(t, err)
	assert.Equal(t, []byte{1}, out, "at the end")
	out, err = readAt(t, f.scope(nil), map[string]any{"ref": "in:0", "offset": n + 50})
	require.NoError(t, err)
	assert.Equal(t, []byte{1}, out, "past the end")

	big := make([]byte, maxChunk+100)
	f.write(t, "films/big.bin", big)
	s := f.scope(nil)
	ref := s.AddInput("films/big.bin", int64(len(big)), "application/octet-stream").Ref
	out, err = readAt(t, s, map[string]any{"ref": ref, "offset": 0, "max": maxChunk * 4})
	require.NoError(t, err)
	assert.Len(t, out, 1+maxChunk, "1 MiB at most")

	_, err = readAt(t, f.scope(nil), map[string]any{"ref": "in:0", "offset": -1})
	assert.Equal(t, wire.ErrInvalid, hostCode(err))
	_, err = readAt(t, f.scope(nil), map[string]any{"ref": "in:9"})
	assert.Equal(t, wire.ErrNotFound, hostCode(err))
}

// files:read is needed, except for a thumbnail's own input and an asset -
// file_read's rule.
func TestFileReadAt_ReadPermission(t *testing.T) {
	f := newMediaFix(t)
	bare := func(s *Scope) { s.plugin = &Installed{Row: f.app.Row, Grants: NewGrants(nil)} }
	_, err := readAt(t, f.scope(bare), map[string]any{"ref": "in:0"})
	assert.Equal(t, wire.ErrPermissionDenied, hostCode(err))
	out, err := readAt(t, f.scope(func(s *Scope) { bare(s); s.thumb = true }), map[string]any{"ref": "in:0", "max": 4})
	require.NoError(t, err)
	assert.Equal(t, f.film[:4], out[1:])

	p := filepath.Join(t.TempDir(), "asset.bin")
	require.NoError(t, os.WriteFile(p, []byte("0123456789"), 0o644))
	asset := func(s *Scope) {
		bare(s)
		s.files["as:0"] = &scopeFile{Ref: "as:0", Name: "asset.bin", Size: 10, Path: p, Asset: true}
	}
	out, err = readAt(t, f.scope(asset), map[string]any{"ref": "as:0", "offset": 3, "max": 4})
	require.NoError(t, err)
	assert.Equal(t, []byte("3456"), out[1:], "a spool file by seeking")
}
