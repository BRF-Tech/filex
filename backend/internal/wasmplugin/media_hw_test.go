package wasmplugin

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/enginebin"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/mediacmd"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── What this server can do for a stream (task #385) ───────────────────

// The official image's ffmpeg, measured on 0.62.1 (FFmpeg 8.1.3, Alpine):
// VA-API and QSV encoders and methods, no NVENC, no CUDA.
const alpineEncoders = `Encoders:
 V..... = Video
 A..... = Audio
 ------
 V....D libx264              libx264 H.264 / AVC / MPEG-4 AVC / MPEG-4 part 10 (codec h264)
 V....D libx265              libx265 H.265 / HEVC (codec hevc)
 V....D libsvtav1            SVT-AV1(Scalable Video Technology for AV1) encoder (codec av1)
 V....D h264_qsv             H.264 / AVC / MPEG-4 AVC / MPEG-4 part 10 (Intel Quick Sync Video acceleration) (codec h264)
 V....D hevc_qsv             HEVC (Intel Quick Sync Video acceleration) (codec hevc)
 V....D h264_vaapi           H.264/AVC (VAAPI) (codec h264)
 V....D hevc_vaapi           H.265/HEVC (VAAPI) (codec hevc)
 V....D av1_vaapi            AV1 (VAAPI) (codec av1)
 A....D aac                  AAC (Advanced Audio Coding)
 A....D libopus              libopus Opus (codec opus)
 S..... mov_text             3GPP Timed Text subtitle
`

const alpineHWAccels = `Hardware acceleration methods:
vdpau
vaapi
qsv
drm
vulkan
`

func TestParseEncodersAndHWAccels(t *testing.T) {
	enc := parseEncoders(alpineEncoders)
	for _, e := range []string{"libx264", "libx265", "h264_qsv", "h264_vaapi", "av1_vaapi", "aac", "libopus", "mov_text"} {
		assert.True(t, enc[e], e)
	}
	assert.False(t, enc["="], "the legend is not an encoder")
	assert.False(t, enc["Video"])
	assert.Equal(t, []string{"av1_vaapi", "h264_vaapi", "hevc_vaapi"}, kindEncoders(enc, "vaapi"))
	assert.Empty(t, kindEncoders(enc, "nvenc"))

	acc := parseHWAccels(alpineHWAccels)
	assert.True(t, acc["vaapi"])
	assert.True(t, acc["qsv"])
	assert.False(t, acc["cuda"])
	assert.False(t, acc["Hardware"], "the heading is not a method")
}

// hwStub is an ffmpeg whose listings are the official image's and whose
// trials answer what the test says, recording what it was run with.
type hwStub struct {
	mu    sync.Mutex
	works map[string]bool
	ran   [][]string
}

func (h *hwStub) run(_ context.Context, _ string, args []string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ran = append(h.ran, append([]string(nil), args...))
	switch args[len(args)-1] {
	case "-encoders":
		return alpineEncoders, nil
	case "-hwaccels":
		return alpineHWAccels, nil
	}
	for _, a := range args {
		for kind, ok := range h.works {
			if a == "h264_"+kind {
				if ok {
					return "", nil
				}
				return "[AVHWDeviceContext @ 0x1] Failed to initialise VAAPI connection: -1 (unknown libva error).\nmore", errors.New("exit status 1")
			}
		}
	}
	return "", errors.New("no such trial")
}

func hwFix(t *testing.T, works map[string]bool, devices []string) (*mediaFix, *hwStub) {
	t.Helper()
	f := newMediaFix(t)
	t.Cleanup(enginebin.SetForTest(map[string]string{"ffmpeg": "/usr/bin/ffmpeg", "ffprobe": "/usr/bin/ffprobe"}))
	stub := &hwStub{works: works}
	f.m.hw.run = stub.run
	f.m.hw.devices = func() []string { return devices }
	return f, stub
}

// A kind is available only when its trial worked; auto prefers VA-API, then
// QSV; NVENC is reported as missing from this ffmpeg.
func TestMediaCapabilities_TrialsDecide(t *testing.T) {
	f, stub := hwFix(t, map[string]bool{"vaapi": false, "qsv": true}, []string{"/dev/dri/renderD128", "/dev/dri/renderD129"})
	caps := f.m.capabilities(context.Background())
	assert.True(t, caps.Transcode)
	assert.True(t, caps.Probe)
	assert.False(t, caps.HWAccel["vaapi"].Available)
	assert.Contains(t, caps.HWAccel["vaapi"].Reason, "Failed to initialise VAAPI connection")
	assert.NotContains(t, caps.HWAccel["vaapi"].Reason, "more", "the first line only")
	assert.True(t, caps.HWAccel["qsv"].Available)
	assert.Equal(t, []string{"h264_qsv", "hevc_qsv"}, caps.HWAccel["qsv"].Encoders)
	assert.False(t, caps.HWAccel["nvenc"].Available)
	assert.Contains(t, caps.HWAccel["nvenc"].Reason, "built without NVENC")
	assert.Equal(t, wire.MediaHWQSV, caps.Preferred)
	assert.Contains(t, caps.Encoders, "libx264")
	assert.Contains(t, caps.Encoders, "h264_vaapi")
	assert.NotContains(t, caps.Encoders, "mov_text", "only the encoders a stream names")
	assert.Equal(t, "/dev/dri/renderD128", f.m.renderDevice(), "the first render node")

	var trial []string
	for _, a := range stub.ran {
		if strings.Contains(strings.Join(a, " "), "h264_qsv") {
			trial = a
		}
	}
	require.NotNil(t, trial)
	assert.Contains(t, strings.Join(trial, " "), "-init_hw_device vaapi=va:/dev/dri/renderD128 -init_hw_device qsv=qs@va")
	assert.Equal(t, []string{"-f", "null", "-"}, trial[len(trial)-3:], "a trial writes nothing")

	n := len(stub.ran)
	f.m.capabilities(context.Background())
	assert.Equal(t, n, len(stub.ran), "found once, then remembered")
}

// The finding is said once in the log: the line an operator reads to see
// whether a GPU mapped into the container works (docs/INSTALLATION.md →
// GPU installation (for videos) quotes it).
func TestMediaCapabilities_SaidOnceInTheLog(t *testing.T) {
	f, _ := hwFix(t, map[string]bool{"vaapi": true, "qsv": false}, []string{"/dev/dri/renderD128"})
	var buf bytes.Buffer
	f.reg.log = slog.New(slog.NewTextHandler(&buf, nil))
	f.m.capabilities(context.Background())
	f.m.capabilities(context.Background())
	out := buf.String()
	assert.Equal(t, 1, strings.Count(out, `msg="app-plugins: media: hardware for streams"`), out)
	assert.Contains(t, out, "level=INFO")
	assert.Contains(t, out, "preferred=vaapi device=/dev/dri/renderD128 vaapi=available")
	assert.Contains(t, out, `qsv="the trial encode failed: `)
	assert.Contains(t, out, `nvenc="this ffmpeg was built without NVENC"`)
}

// No render node: the kinds say why; software stays.
func TestMediaCapabilities_NoRenderNode(t *testing.T) {
	f, stub := hwFix(t, map[string]bool{"vaapi": true, "qsv": true}, nil)
	caps := f.m.capabilities(context.Background())
	assert.True(t, caps.Transcode)
	assert.False(t, caps.HWAccel["vaapi"].Available)
	assert.Contains(t, caps.HWAccel["vaapi"].Reason, "no render node")
	assert.Equal(t, wire.MediaHWNone, caps.Preferred)
	for _, a := range stub.ran {
		assert.NotContains(t, a, "h264_vaapi", "no trial without a device")
	}
}

// FILEX_MEDIA_RENDER_DEVICE: off uses no hardware; a path is the one used,
// and one that is not there says so.
func TestMediaCapabilities_TheOperatorsRenderDevice(t *testing.T) {
	f, _ := hwFix(t, map[string]bool{"vaapi": true}, []string{"/dev/dri/renderD128"})
	f.reg.opts.Media.RenderDevice = "off"
	caps := f.m.capabilities(context.Background())
	assert.False(t, caps.HWAccel["vaapi"].Available)
	assert.Contains(t, caps.HWAccel["vaapi"].Reason, "switched off")

	g, stub := hwFix(t, map[string]bool{"vaapi": true}, nil)
	dev := filepath.Join(t.TempDir(), "renderD200")
	require.NoError(t, os.WriteFile(dev, nil, 0o600))
	g.reg.opts.Media.RenderDevice = dev
	caps = g.m.capabilities(context.Background())
	assert.True(t, caps.HWAccel["vaapi"].Available)
	assert.Equal(t, dev, g.m.renderDevice())
	found := false
	for _, a := range stub.ran {
		found = found || strings.Contains(strings.Join(a, " "), "vaapi=va:"+dev)
	}
	assert.True(t, found)

	h, _ := hwFix(t, map[string]bool{"vaapi": true}, nil)
	h.reg.opts.Media.RenderDevice = filepath.Join(t.TempDir(), "nope")
	caps = h.m.capabilities(context.Background())
	assert.False(t, caps.HWAccel["vaapi"].Available)
	assert.Contains(t, caps.HWAccel["vaapi"].Reason, "cannot be opened")
}

// No ffmpeg (the slim image): no engine, and the reason says it.
func TestMediaCapabilities_NoFFmpeg(t *testing.T) {
	f := newMediaFix(t)
	t.Cleanup(enginebin.SetForTest(map[string]string{}))
	caps := f.m.capabilities(context.Background())
	assert.False(t, caps.Transcode)
	assert.False(t, caps.Probe)
	assert.Contains(t, caps.Reason, "ffmpeg is not installed")
	assert.Equal(t, wire.MediaHWNone, caps.Preferred)
	for _, k := range []string{"vaapi", "qsv", "nvenc"} {
		assert.False(t, caps.HWAccel[k].Available, k)
	}
	assert.NotNil(t, caps.Encoders)
}

// Transcoding switched off by the administrator says so, the hardware found
// or not; a caller that cannot wait is told to ask again.
func TestMediaCapabilities_OffAndNotYet(t *testing.T) {
	f, _ := hwFix(t, map[string]bool{"vaapi": true}, []string{"/dev/dri/renderD128"})
	f.m.setLimits(MediaLimits{MaxTranscodes: 0, MaxTranscodesPerUser: 1, MaxSessionsPerUser: 8, IdleTimeout: time.Minute, SessionTTL: time.Hour})
	caps := f.m.capabilities(context.Background())
	assert.False(t, caps.Transcode)
	assert.Contains(t, caps.Reason, "switched off")
	assert.Equal(t, 0, caps.Limits.MaxTranscodes)

	g := newMediaFix(t)
	t.Cleanup(enginebin.SetForTest(map[string]string{"ffmpeg": "/usr/bin/ffmpeg"}))
	release := make(chan struct{})
	g.m.hw.devices = func() []string { return nil }
	g.m.hw.run = func(context.Context, string, []string) (string, error) { <-release; return "", nil }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	caps = g.m.capabilities(ctx)
	assert.False(t, caps.Transcode)
	assert.Contains(t, caps.Reason, "ask again")
	close(release)
}

// The flags a hardware kind is run with are the documented ones.
func TestHWFlags(t *testing.T) {
	assert.Equal(t, "-init_hw_device vaapi=va:/dev/dri/renderD128 -filter_hw_device va -hwaccel vaapi -hwaccel_device va -hwaccel_output_format vaapi",
		strings.Join(hwFlags(wire.MediaHWVAAPI, "/dev/dri/renderD128"), " "))
	assert.Equal(t, "-init_hw_device vaapi=va:/dev/dri/renderD128 -init_hw_device qsv=qs@va -filter_hw_device qs -hwaccel qsv -hwaccel_device qs -hwaccel_output_format qsv",
		strings.Join(hwFlags(wire.MediaHWQSV, "/dev/dri/renderD128"), " "))
	assert.Equal(t, "-init_hw_device cuda=cu:0 -filter_hw_device cu -hwaccel cuda -hwaccel_device cu -hwaccel_output_format cuda",
		strings.Join(hwFlags(wire.MediaHWNVENC, ""), " "))
	assert.Empty(t, hwFlags(wire.MediaHWNone, "/dev/dri/renderD128"))
}

// ⚠ Task #385: a stream decoded on the graphics card had a frame thread per
// allowed processor, each a surface in the card's pool (4K 4:2:2 HLG on
// VA-API: 1166 MB with 16, 535 MB with 4, 448 MB with 1, the same speed). Its
// input gets at most mediacmd.HWAccelThreads; the filter graphs and a stream
// on the processor keep ffmpegThreads().
func TestTranscodeArgs_TheCardsInputHasFewerThreads(t *testing.T) {
	old := ffmpegThreads
	defer func() { ffmpegThreads = old }()
	ffmpegThreads = func() int { return 12 }
	m := &mediaManager{}
	m.hw.device = "/dev/dri/renderD128"
	for kind, want := range map[string]string{
		wire.MediaHWVAAPI: strconv.Itoa(mediacmd.HWAccelThreads),
		wire.MediaHWQSV:   strconv.Itoa(mediacmd.HWAccelThreads),
		wire.MediaHWNVENC: strconv.Itoa(mediacmd.HWAccelThreads),
		wire.MediaHWNone:  "12",
	} {
		s := &mediaSession{mediaOpen: mediaOpen{hwaccel: kind, args: []string{"-c:v", "libx264", "-threads", "3"}}}
		args := m.transcodeArgs(s, "http://127.0.0.1:1/x", 0)
		assert.Equal(t, []string{"-filter_threads", "12", "-filter_complex_threads", "12"}, args[:4], kind)
		i := slices.Index(args, "-i")
		require.Positive(t, i, kind)
		assert.Equal(t, []string{"-threads", want}, args[i-2:i], kind)
		assert.Equal(t, []string{"-c:v", "libx264", "-threads", "3"}, args[i+2:i+6], kind+": the encoder's own")
	}
}

// A media process sees PATH, its own throwaway home and the drivers'
// variables, nothing else of filex's environment.
func TestMediaEnv_TheDriversVariablesOnly(t *testing.T) {
	t.Setenv("LIBVA_DRIVER_NAME", "iHD")
	t.Setenv("FILEX_SECRET_KEY", "must-not-leak")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "must-not-leak")
	env := mediaEnv("/run/x")
	assert.Contains(t, env, "LIBVA_DRIVER_NAME=iHD")
	assert.Contains(t, env, "HOME=/run/x")
	for _, kv := range env {
		assert.NotContains(t, kv, "must-not-leak", kv)
	}
}

// On Windows and macOS there is no render node to look for: VA-API and QSV
// say they need Linux (not "map /dev/dri", which reads as a Docker step),
// and NVENC, which needs none, is still tried.
func TestMediaCapabilities_NotLinux(t *testing.T) {
	f, _ := hwFix(t, map[string]bool{"vaapi": true, "qsv": true}, nil)
	f.m.hw.devices = nil
	old := mediaHostOS
	mediaHostOS = "windows"
	t.Cleanup(func() { mediaHostOS = old })
	caps := f.m.capabilities(context.Background())
	for _, k := range []string{"vaapi", "qsv"} {
		assert.False(t, caps.HWAccel[k].Available, k)
		assert.Equal(t, "VA-API and Quick Sync work on Linux only (they need its /dev/dri render node)", caps.HWAccel[k].Reason, k)
	}
	assert.Equal(t, wire.MediaHWNone, caps.Preferred)
}
