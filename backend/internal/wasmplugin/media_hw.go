package wasmplugin

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/enginebin"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── What this server can do for a stream ────────────────────────────────
//
// Found once per process, the first time anything asks (WarmMedia asks at
// start): ffmpeg's encoders and hardware methods, then for each hardware
// kind a half-second trial encode of a test picture on the render node. A
// kind is "available" only when its trial worked - an encoder compiled in
// says nothing about a driver, a device mapped into the container or the
// group allowed to open it, and the official image has the encoders and no
// driver (measured on 0.62.1: FFmpeg 8.1.3 with VA-API and QSV, no
// /usr/lib/dri, no NVENC).

// mediaTrialTimeout bounds each trial; mediaListTimeout ffmpeg's listings.
const (
	mediaTrialTimeout = 15 * time.Second
	mediaListTimeout  = 10 * time.Second
)

// mediaEncodersShown are the encoders media_capabilities lists, when this
// ffmpeg has them: the ones a stream is likely to name.
var mediaEncodersShown = map[string]bool{
	"libx264": true, "libx265": true, "libsvtav1": true, "libaom-av1": true, "libvpx-vp9": true, "libvpx": true,
	"h264_vaapi": true, "hevc_vaapi": true, "av1_vaapi": true, "vp9_vaapi": true,
	"h264_qsv": true, "hevc_qsv": true, "av1_qsv": true, "vp9_qsv": true,
	"h264_nvenc": true, "hevc_nvenc": true, "av1_nvenc": true,
	"aac": true, "libopus": true, "opus": true, "libmp3lame": true, "flac": true, "ac3": true,
}

// mediaHWKinds in the order "auto" tries them.
var mediaHWKinds = []string{wire.MediaHWVAAPI, wire.MediaHWQSV, wire.MediaHWNVENC}

type mediaHWState struct {
	mu   sync.Mutex
	done chan struct{}
	caps wire.MediaCapabilities
	// device is the render node the trials used (and transcodes use).
	device string

	// run and devices stand in for ffmpeg and /dev/dri in tests.
	run     func(ctx context.Context, bin string, args []string) (string, error)
	devices func() []string
}

// capabilities is media_capabilities' answer, the limits in force filled in;
// the first call finds the rest (and every call meanwhile waits for it, or
// for ctx).
func (m *mediaManager) capabilities(ctx context.Context) wire.MediaCapabilities {
	st := &m.hw
	st.mu.Lock()
	if st.done == nil {
		st.done = make(chan struct{})
		go func() {
			caps, device := m.findCapabilities()
			m.logCapabilities(caps, device)
			st.mu.Lock()
			st.caps, st.device = caps, device
			st.mu.Unlock()
			close(st.done)
		}()
	}
	done := st.done
	st.mu.Unlock()

	var caps wire.MediaCapabilities
	select {
	case <-done:
		st.mu.Lock()
		caps = st.caps
		st.mu.Unlock()
	case <-ctx.Done():
		caps = wire.MediaCapabilities{Reason: "filex is still finding what this server can do; ask again in a moment"}
	}
	caps.HWAccel = cloneHW(caps.HWAccel)
	caps.Encoders = append([]string{}, caps.Encoders...)
	lim := m.currentLimits()
	caps.Limits = lim.wire()
	if caps.Transcode && lim.MaxTranscodes <= 0 {
		caps.Transcode, caps.Reason = false, "transcoding is switched off on this server (Admin → Settings → Plugins)"
	}
	if caps.Preferred == "" {
		caps.Preferred = wire.MediaHWNone
	}
	return caps
}

// mediaLogMsg is the line logCapabilities writes; docs/INSTALLATION.md →
// "GPU installation (for videos)" quotes it as the operator's check.
const mediaLogMsg = "app-plugins: media: hardware for streams"

// logCapabilities says the finding once, at INFO: whether each hardware kind
// passed its trial and, when not, why. It is the one place an operator who
// mapped a GPU into the container sees whether it works, without an app
// that shows media_capabilities.
func (m *mediaManager) logCapabilities(caps wire.MediaCapabilities, device string) {
	lg := m.reg.log
	if lg == nil {
		lg = slog.Default()
	}
	attrs := []any{slog.String("preferred", caps.Preferred)}
	if caps.Reason != "" {
		attrs = append(attrs, slog.String("transcode", caps.Reason))
	}
	if device != "" {
		attrs = append(attrs, slog.String("device", device))
	}
	for _, k := range mediaHWKinds {
		info := caps.HWAccel[k]
		v := "available"
		if !info.Available {
			v = info.Reason
		}
		attrs = append(attrs, slog.String(k, v))
	}
	lg.Info(mediaLogMsg, attrs...)
}

func cloneHW(in map[string]wire.MediaHWInfo) map[string]wire.MediaHWInfo {
	out := make(map[string]wire.MediaHWInfo, len(in))
	for k, v := range in {
		v.Encoders = append([]string(nil), v.Encoders...)
		out[k] = v
	}
	return out
}

// renderDevice is the render node a hardware transcode uses ("" before the
// capabilities are known, or with none).
func (m *mediaManager) renderDevice() string {
	m.hw.mu.Lock()
	defer m.hw.mu.Unlock()
	return m.hw.device
}

// findCapabilities runs the listings and the trials.
func (m *mediaManager) findCapabilities() (wire.MediaCapabilities, string) {
	caps := wire.MediaCapabilities{HWAccel: map[string]wire.MediaHWInfo{}, Preferred: wire.MediaHWNone, Encoders: []string{}}
	set := enginebin.Probe()
	bin := set.Path(enginebin.FFmpeg)
	caps.Probe = set.Path(enginebin.FFprobe) != ""
	if bin == "" {
		caps.Reason = "ffmpeg is not installed on this server (the slim image has none)"
		for _, k := range mediaHWKinds {
			caps.HWAccel[k] = wire.MediaHWInfo{Reason: "ffmpeg is not installed on this server"}
		}
		return caps, ""
	}
	caps.Transcode = true
	run := m.hw.run
	if run == nil {
		run = runMediaTool
	}
	ctx := context.Background()

	encOut, _ := withTimeout(ctx, mediaListTimeout, func(c context.Context) (string, error) {
		return run(c, bin, []string{"-hide_banner", "-encoders"})
	})
	encoders := parseEncoders(encOut)
	for e := range encoders {
		if mediaEncodersShown[e] {
			caps.Encoders = append(caps.Encoders, e)
		}
	}
	sort.Strings(caps.Encoders)
	accOut, _ := withTimeout(ctx, mediaListTimeout, func(c context.Context) (string, error) {
		return run(c, bin, []string{"-hide_banner", "-hwaccels"})
	})
	hwaccels := parseHWAccels(accOut)

	device, why := m.findDevice()
	for _, kind := range mediaHWKinds {
		info := wire.MediaHWInfo{Encoders: kindEncoders(encoders, kind)}
		method := kind
		if kind == wire.MediaHWNVENC {
			method = "cuda"
		}
		switch {
		case len(info.Encoders) == 0:
			info.Reason = "this ffmpeg was built without " + strings.ToUpper(kind)
		case !hwaccels[method]:
			info.Reason = "this ffmpeg was built without the " + method + " hardware method"
		case kind != wire.MediaHWNVENC && device == "":
			info.Reason = why
		default:
			out, err := withTimeout(ctx, mediaTrialTimeout, func(c context.Context) (string, error) {
				return run(c, bin, trialArgs(kind, device))
			})
			if err != nil {
				info.Reason = "the trial encode failed: " + firstLine(out, err)
			} else {
				info.Available = true
			}
		}
		caps.HWAccel[kind] = info
		if info.Available && caps.Preferred == wire.MediaHWNone {
			caps.Preferred = kind
		}
	}
	return caps, device
}

// mediaHostOS is runtime.GOOS; a test sets another.
var mediaHostOS = runtime.GOOS

// findDevice is the render node: the operator's, "off" for none, else the
// first /dev/dri/renderD* there is (Linux only: filex opens VA-API and QSV
// through a render node, never through Windows' D3D or macOS' VideoToolbox).
// The reason says why there is none.
func (m *mediaManager) findDevice() (string, string) {
	want := strings.TrimSpace(m.reg.opts.Media.RenderDevice)
	if strings.EqualFold(want, "off") {
		return "", "hardware is switched off on this server (FILEX_MEDIA_RENDER_DEVICE=off)"
	}
	if want != "" {
		if _, err := os.Stat(want); err != nil {
			return "", "the render node " + want + " (FILEX_MEDIA_RENDER_DEVICE) cannot be opened: " + err.Error()
		}
		return want, ""
	}
	list := m.hw.devices
	if list == nil {
		if mediaHostOS != "linux" {
			return "", "VA-API and Quick Sync work on Linux only (they need its /dev/dri render node)"
		}
		list = func() []string {
			found, _ := filepath.Glob("/dev/dri/renderD*")
			sort.Strings(found)
			return found
		}
	}
	if found := list(); len(found) > 0 {
		return found[0], ""
	}
	return "", "no render node in this container (map /dev/dri; docs: Installation, GPU installation (for videos))"
}

// trialArgs encode half a second of a test picture with one hardware kind,
// to nothing.
func trialArgs(kind, device string) []string {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error"}
	switch kind {
	case wire.MediaHWVAAPI:
		args = append(args, "-init_hw_device", "vaapi=va:"+device, "-filter_hw_device", "va",
			"-f", "lavfi", "-i", "testsrc2=size=256x144:rate=10", "-t", "0.5",
			"-vf", "format=nv12,hwupload", "-c:v", "h264_vaapi")
	case wire.MediaHWQSV:
		args = append(args, "-init_hw_device", "vaapi=va:"+device, "-init_hw_device", "qsv=qs@va", "-filter_hw_device", "qs",
			"-f", "lavfi", "-i", "testsrc2=size=256x144:rate=10", "-t", "0.5",
			"-vf", "format=nv12,hwupload=extra_hw_frames=16", "-c:v", "h264_qsv")
	case wire.MediaHWNVENC:
		args = append(args, "-f", "lavfi", "-i", "testsrc2=size=256x144:rate=10", "-t", "0.5", "-c:v", "h264_nvenc")
	}
	return append(args, "-f", "null", "-")
}

// parseEncoders reads `ffmpeg -encoders`: " V....D libx264  libx264 H.264 …".
func parseEncoders(out string) map[string]bool {
	found := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || len(f[0]) != 6 || !strings.ContainsAny(f[0][:1], "VAS") || f[1] == "=" {
			continue
		}
		found[f[1]] = true
	}
	return found
}

// parseHWAccels reads `ffmpeg -hwaccels`: a heading, then one method a line.
func parseHWAccels(out string) map[string]bool {
	found := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		w := strings.TrimSpace(line)
		if w == "" || strings.Contains(w, " ") || strings.HasSuffix(w, ":") {
			continue
		}
		found[w] = true
	}
	return found
}

// kindEncoders are a hardware kind's video encoders among encoders, sorted.
func kindEncoders(encoders map[string]bool, kind string) []string {
	var out []string
	for e := range encoders {
		if strings.HasSuffix(e, "_"+kind) {
			out = append(out, e)
		}
	}
	sort.Strings(out)
	return out
}

func firstLine(out string, err error) string {
	out = strings.TrimSpace(out)
	if i := strings.IndexByte(out, '\n'); i >= 0 {
		out = out[:i]
	}
	if out == "" && err != nil {
		out = err.Error()
	}
	if len(out) > 300 {
		out = out[:300]
	}
	return out
}

func withTimeout(ctx context.Context, d time.Duration, f func(context.Context) (string, error)) (string, error) {
	c, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	return f(c)
}

// runMediaTool runs ffmpeg (a listing or a trial) the way a stream runs it:
// its own process group, a throwaway directory, the media environment. It
// answers its output, standard and error together.
func runMediaTool(ctx context.Context, bin string, args []string) (string, error) {
	dir, err := os.MkdirTemp("", "filex-media-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = mediaEnv(dir)
	setProcAttr(cmd)
	cmd.Cancel = func() error { return killTree(cmd) }
	cmd.WaitDelay = 2 * time.Second
	out := &tailBuffer{max: 256 << 10}
	cmd.Stdout = out
	cmd.Stderr = out
	err = cmd.Run()
	if ctx.Err() != nil {
		return out.String(), errors.New("it did not finish in time")
	}
	return out.String(), err
}
