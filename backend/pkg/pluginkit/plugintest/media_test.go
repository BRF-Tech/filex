package plugintest_test

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/pkg/pluginkit"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/plugintest"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

func mediaManifest(perms ...string) wire.Manifest {
	return wire.Manifest{
		ManifestVersion: wire.ProtocolVersion, Name: "player", Version: "1.0.0",
		Label: wire.Text{"en": "Player"}, Permissions: perms,
		UI: &wire.UISpec{MediaStream: true},
		Views: []wire.View{{ID: "player", Placement: "viewer", UI: "index.html", Label: wire.Text{"en": "Player"},
			Applies: wire.Applies{Kind: "file", Ext: []string{"mp4", "mkv"}, Mime: []string{"video/*"}}}},
	}
}

// A viewer is a placement the kit knows, held to the host's rules: an
// interface of the app's own that names the files it opens. A media player
// (0.63) is one; the kit refused it as an unknown placement before.
func TestInspectManifest_Viewer(t *testing.T) {
	const where = "manifest.views[0] (player)"
	viewerErrors := func(m wire.Manifest) []string {
		var out []string
		for _, f := range plugintest.InspectManifest(m).Errors() {
			if f.Where == where {
				out = append(out, f.Message)
			}
		}
		return out
	}
	if got := viewerErrors(mediaManifest("files:read", "media:stream")); len(got) != 0 {
		t.Fatalf("a viewer with an interface and its files is fine: %v", got)
	}
	for why, mut := range map[string]func(v *wire.View){
		"for the app's own interface": func(v *wire.View) { v.UI = "" },
		"give applies.ext or applies.mime": func(v *wire.View) {
			v.Applies.Ext, v.Applies.Mime = nil, nil
		},
		"applies.kind must be file": func(v *wire.View) { v.Applies.Kind = "dir" },
		"engine_ext is for actions": func(v *wire.View) {
			v.Applies.EngineExt = map[string][]string{"office": {"doc"}}
		},
		"modal|page|inspector|home|viewer|setup": func(v *wire.View) { v.Placement = "player" },
	} {
		m := mediaManifest("files:read", "media:stream")
		mut(&m.Views[0])
		got := strings.Join(viewerErrors(m), " | ")
		if !strings.Contains(got, why) {
			t.Errorf("%s: %q", why, got)
		}
	}
}

// The kit opens a session the way filex does: from a screen, on an input,
// with the host's own option rule, and answers an address under the app's
// stream path.
func TestMedia_TheKitOpensAStreamFromAScreen(t *testing.T) {
	h := plugintest.NewHost(mediaManifest("files:read", "media:stream"))
	ref := h.AddInput(plugintest.File{Name: "a.mov", Mime: "video/quicktime", Data: []byte("moov")}).Ref
	h.EnterScreen()

	st, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: ref, Mode: pluginkit.MediaModeTranscode,
		Args: []string{"-c:v", "libx264", "-preset", "veryfast", "-c:a", "aac"}})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if !strings.HasPrefix(st.URL, "/_appui/_media/player/") || st.ContentType != "video/mp4" || st.HWAccel != "none" || st.Session == "" {
		t.Fatalf("answer: %+v", st)
	}
	if len(h.Streams) != 1 || h.Streams[0].Request.Args[1] != "libx264" {
		t.Fatalf("recorded: %+v", h.Streams)
	}

	if _, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: ref, Mode: "transcode", Args: []string{"out.mkv"}}); plugintest.Code(err) != wire.ErrInvalid {
		t.Fatalf("a bare word is another output file: %v", err)
	}
	if _, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: ref, Mode: "transcode", Args: []string{"-vf", "zmq"}}); plugintest.Code(err) != wire.ErrInvalid {
		t.Fatalf("zmq opens a socket: %v", err)
	}
	if _, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: ref, Mode: "transcode", HWAccel: "/dev/dri/renderD128"}); plugintest.Code(err) != wire.ErrInvalid {
		t.Fatalf("a device path is filex's to write: %v", err)
	}
	if _, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: ref, Mode: "transcode", HWAccel: "vaapi"}); plugintest.Code(err) != wire.ErrUnavailable {
		t.Fatalf("hardware that does not work is unavailable, not a silent software run: %v", err)
	}
	if _, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: "in:9", Mode: "direct"}); plugintest.Code(err) != wire.ErrNotFound {
		t.Fatalf("a ref the call was not given: %v", err)
	}
	if _, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: ref, Mode: "hls"}); plugintest.Code(err) != wire.ErrInvalid {
		t.Fatalf("an unknown mode: %v", err)
	}

	h.EnterJob()
	if _, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: ref, Mode: "direct"}); plugintest.Code(err) != wire.ErrPermissionDenied {
		t.Fatalf("a job opens no stream: %v", err)
	}
	h.EnterShare("tok")
	if _, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: ref, Mode: "direct"}); plugintest.Code(err) != wire.ErrPermissionDenied {
		t.Fatalf("a public page opens no stream: %v", err)
	}
}

// Without the permission every media call is refused, and the manifest check
// says the interface flag needs it.
func TestMedia_WithoutThePermissionNothingOpens(t *testing.T) {
	h := plugintest.NewHost(mediaManifest("files:read"))
	ref := h.AddInput(plugintest.File{Name: "a.mp4", Mime: "video/mp4", Data: []byte("x")}).Ref
	h.EnterScreen()
	if _, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: ref, Mode: "direct"}); plugintest.Code(err) != wire.ErrPermissionDenied {
		t.Fatalf("open: %v", err)
	}
	if _, err := h.MediaCapabilitiesGet(); plugintest.Code(err) != wire.ErrPermissionDenied {
		t.Fatalf("capabilities: %v", err)
	}
	if !reportNames(plugintest.InspectManifest(mediaManifest("files:read")), "manifest.ui.media_stream") {
		t.Fatal("ui.media_stream without media:stream must be refused")
	}
	if reportNames(plugintest.InspectManifest(mediaManifest("files:read", "media:stream")), "manifest.ui.media_stream") {
		t.Fatal("with the permission it is not")
	}
}

func reportNames(r plugintest.Report, where string) bool {
	for _, f := range r.Errors() {
		if f.Where == where {
			return true
		}
	}
	return false
}

// A direct session serves the file's own type, which must be audio or
// video; content_type names it otherwise.
func TestMedia_DirectSessionsAreAudioOrVideo(t *testing.T) {
	h := plugintest.NewHost(mediaManifest("files:read", "media:stream"))
	mp4 := h.AddInput(plugintest.File{Name: "a.mp4", Mime: "video/mp4", Data: []byte("x")}).Ref
	bin := h.AddInput(plugintest.File{Name: "a.bin", Mime: "application/octet-stream", Data: []byte("x")}).Ref
	h.EnterScreen()
	st, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: mp4, Mode: "direct"})
	if err != nil || st.ContentType != "video/mp4" || st.HWAccel != "" {
		t.Fatalf("direct: %+v %v", st, err)
	}
	if _, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: bin, Mode: "direct"}); plugintest.Code(err) != wire.ErrInvalid {
		t.Fatalf("a file that is not media: %v", err)
	}
	if st, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: bin, Mode: "direct", ContentType: "video/x-matroska"}); err != nil || st.ContentType != "video/x-matroska" {
		t.Fatalf("named: %+v %v", st, err)
	}
	if _, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: mp4, Mode: "direct", ContentType: "text/html"}); plugintest.Code(err) != wire.ErrInvalid {
		t.Fatalf("text/html is not a stream: %v", err)
	}
}

// Over the person's limit the oldest session makes way; over the server's,
// the answer is busy. Close and EndStream end a session the way filex does.
func TestMedia_LimitsReplaceTheOldestOrAnswerBusy(t *testing.T) {
	h := plugintest.NewHost(mediaManifest("files:read", "media:stream"))
	ref := h.AddInput(plugintest.File{Name: "a.mkv", Mime: "video/x-matroska", Data: []byte("x")}).Ref
	h.EnterScreen()
	first, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: ref, Mode: "transcode"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: ref, Mode: "transcode"})
	if err != nil {
		t.Fatalf("over the person's own limit the oldest makes way: %v", err)
	}
	if s, _ := h.MediaStreamStateGet(first.Session); s.Open || s.Ended != wire.MediaEndedReplaced {
		t.Fatalf("first: %+v", s)
	}

	caps, _ := h.MediaCapabilitiesGet()
	if caps.Active.Transcodes != 1 || caps.Active.Mine != 1 {
		t.Fatalf("active: %+v", caps.Active)
	}
	busy := *caps
	busy.Active = pluginkit.MediaActive{Transcodes: 2}
	h.MediaCaps = &busy
	if _, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: ref, Mode: "transcode"}); plugintest.Code(err) != wire.ErrBusy {
		t.Fatalf("other people hold both of the server's places: %v", err)
	}
	if s, _ := h.MediaStreamStateGet(second.Session); !s.Open {
		t.Fatalf("a refused open ends nothing: %+v", s)
	}

	off := busy
	off.Transcode, off.Reason = false, "ffmpeg is not installed on this host"
	h.MediaCaps = &off
	if _, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: ref, Mode: "transcode"}); plugintest.Code(err) != wire.ErrUnavailable || !strings.Contains(err.Error(), "ffmpeg") {
		t.Fatalf("no ffmpeg: %v", err)
	}
	if _, err := h.MediaStreamOpen(pluginkit.MediaStreamRequest{Ref: ref, Mode: "direct"}); err != nil {
		t.Fatalf("a direct session needs no ffmpeg: %v", err)
	}

	h.EndStream(second.Session, wire.MediaEndedIdle)
	if s, _ := h.MediaStreamStateGet(second.Session); s.Open || s.Ended != wire.MediaEndedIdle {
		t.Fatalf("second: %+v", s)
	}
	if err := h.MediaStreamClose(second.Session); err != nil {
		t.Fatalf("closing an ended session is not an error: %v", err)
	}
	if err := h.MediaStreamClose("ms_nope"); plugintest.Code(err) != wire.ErrNotFound {
		t.Fatalf("unknown session: %v", err)
	}
}

func TestMedia_ProbeAnswersTheScriptedFile(t *testing.T) {
	h := plugintest.NewHost(mediaManifest("files:read", "media:stream"))
	ref := h.AddInput(plugintest.File{Name: "a.mov", Mime: "video/quicktime", Data: []byte("x")}).Ref
	h.MediaProbeFn = func(r string) (*pluginkit.MediaProbe, error) {
		return &pluginkit.MediaProbe{DurationS: 10, Video: []pluginkit.MediaVideoStream{{Codec: "prores", Chroma: "4:2:2", BitDepth: 10}}}, nil
	}
	h.EnterJob()
	p, err := h.MediaProbeFile(ref, 0)
	if err != nil || p.Video[0].Codec != "prores" {
		t.Fatalf("probe: %+v %v", p, err)
	}
	if _, err := h.MediaProbeFile(ref, 61); plugintest.Code(err) != wire.ErrInvalid {
		t.Fatalf("timeout over 60: %v", err)
	}
	h.EnterShare("tok")
	if _, err := h.MediaProbeFile(ref, 0); plugintest.Code(err) != wire.ErrPermissionDenied {
		t.Fatalf("a public page: %v", err)
	}
}

func TestReadInputAt_ReadsOneRange(t *testing.T) {
	h := plugintest.NewHost(mediaManifest("files:read"))
	ref := h.AddInput(plugintest.File{Name: "a.mp4", Data: []byte("0123456789")}).Ref
	got, err := h.ReadInputAt(ref, 6, 100)
	if err != nil || string(got) != "6789" {
		t.Fatalf("tail: %q %v", got, err)
	}
	if got, err := h.ReadInputAt(ref, 2, 3); err != nil || string(got) != "234" {
		t.Fatalf("middle: %q %v", got, err)
	}
	if _, err := h.ReadInputAt(ref, 10, 1); !errors.Is(err, io.EOF) {
		t.Fatalf("past the end: %v", err)
	}
	if _, err := h.ReadInputAt(ref, -1, 1); plugintest.Code(err) != wire.ErrInvalid {
		t.Fatalf("negative: %v", err)
	}
	no := plugintest.NewHost(mediaManifest())
	nref := no.AddInput(plugintest.File{Name: "a", Data: []byte("x")}).Ref
	if _, err := no.ReadInputAt(nref, 0, 1); plugintest.Code(err) != wire.ErrPermissionDenied {
		t.Fatalf("without files:read: %v", err)
	}
}
