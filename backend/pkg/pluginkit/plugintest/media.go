package plugintest

import (
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/pkg/pluginkit"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/mediacmd"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── Streaming media (permission `media:stream`, filex 0.63) ─────────────
//
// The fake keeps stream sessions in memory and judges every request the way
// the host does - the permission, the call it comes from, the mode, the
// hardware, the ffmpeg options (mediacmd, the host's own rule), the limits -
// but runs no ffmpeg and serves nothing: a test reads Streams to see what the
// app asked for, and EndStream to play a session the host closed.

// Stream is one session the app opened (media_stream_open), as the fake
// keeps it.
type Stream struct {
	Request pluginkit.MediaStreamRequest
	Answer  pluginkit.MediaStream
	// Open is false once the app closed it or EndStream ended it.
	Open bool
	// Ended says why (wire.MediaEnded*: "closed", "replaced", "idle",
	// "expired", "access", "stopped").
	Ended string
}

// defaultMediaCapabilities is a server with ffmpeg and ffprobe and no working
// hardware, at the host's default limits.
func defaultMediaCapabilities() pluginkit.MediaCapabilities {
	return pluginkit.MediaCapabilities{
		Transcode: true,
		Probe:     true,
		HWAccel: map[string]pluginkit.MediaHWInfo{
			wire.MediaHWVAAPI: {Encoders: []string{"h264_vaapi", "hevc_vaapi"}, Reason: "no render node in this container"},
			wire.MediaHWQSV:   {Encoders: []string{"h264_qsv", "hevc_qsv"}, Reason: "no render node in this container"},
			wire.MediaHWNVENC: {Reason: "this ffmpeg was built without NVENC"},
		},
		Preferred: wire.MediaHWNone,
		Encoders:  []string{"aac", "h264_qsv", "h264_vaapi", "hevc_qsv", "hevc_vaapi", "libopus", "libx264", "libx265"},
		Limits: pluginkit.MediaLimits{
			MaxTranscodes: 2, MaxTranscodesPerUser: 1, MaxSessionsPerUser: 8,
			IdleTimeoutS: 120, SessionTTLS: 4 * 3600,
		},
	}
}

// mediaCapsLocked is MediaCaps, or the default.
func (h *Host) mediaCapsLocked() pluginkit.MediaCapabilities {
	if h.MediaCaps != nil {
		return *h.MediaCaps
	}
	return defaultMediaCapabilities()
}

// needMediaCall is the host's rule on which calls may use media:stream: not
// a thumbnail (the fake has none), not a route visit.
func (h *Host) needMediaCall() error {
	if err := h.need("media:stream"); err != nil {
		return err
	}
	if h.route {
		return hostErr(wire.ErrPermissionDenied, "a route visit cannot use media:stream")
	}
	return nil
}

// MediaCapabilitiesGet answers MediaCaps (default: ffmpeg and ffprobe, no
// working hardware), with the open transcodes counted: MediaCaps.Active.
// Transcodes are other people's, the app's own are added.
func (h *Host) MediaCapabilitiesGet() (*pluginkit.MediaCapabilities, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.needMediaCall(); err != nil {
		return nil, err
	}
	c := h.mediaCapsLocked()
	n := h.openTranscodesLocked()
	c.Active = pluginkit.MediaActive{Transcodes: c.Active.Transcodes + n, Mine: n}
	return &c, nil
}

// MediaProbeFile answers MediaProbeFn, or a probe that found no streams.
func (h *Host) MediaProbeFile(ref string, timeoutS int) (*pluginkit.MediaProbe, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.needMediaCall(); err != nil {
		return nil, err
	}
	if err := h.need("files:read"); err != nil {
		return nil, err
	}
	if h.share != "" {
		return nil, hostErr(wire.ErrPermissionDenied, "a public page cannot probe media")
	}
	if timeoutS < 0 || timeoutS > 60 {
		return nil, hostErr(wire.ErrInvalid, "timeout_s: at most 60")
	}
	f, ok := h.files[ref]
	if !ok || f.output || f.asset {
		return nil, hostErr(wire.ErrNotFound, "no such input ref")
	}
	if !h.mediaCapsLocked().Probe {
		return nil, hostErr(wire.ErrUnavailable, "ffprobe is not installed on this host")
	}
	if h.MediaProbeFn != nil {
		return h.MediaProbeFn(ref)
	}
	return &pluginkit.MediaProbe{Size: f.size, Video: []pluginkit.MediaVideoStream{}, Audio: []pluginkit.MediaAudioStream{}, Subtitles: []pluginkit.MediaSubtitleInfo{}}, nil
}

// MediaStreamOpen opens a session the way the host judges one, and records
// it in Streams.
func (h *Host) MediaStreamOpen(req pluginkit.MediaStreamRequest) (*pluginkit.MediaStream, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.needMediaCall(); err != nil {
		return nil, err
	}
	if err := h.need("files:read"); err != nil {
		return nil, err
	}
	if h.writable || h.share != "" {
		return nil, hostErr(wire.ErrPermissionDenied, "a stream is opened from a screen (view_event or an interface's call)")
	}
	f, ok := h.files[req.Ref]
	if !ok || f.output || f.asset {
		return nil, hostErr(wire.ErrNotFound, "no such input ref")
	}
	caps := h.mediaCapsLocked()
	ans := pluginkit.MediaStream{Mode: req.Mode, IdleTimeoutS: caps.Limits.IdleTimeoutS}
	switch req.Mode {
	case wire.MediaModeDirect:
		ct := req.ContentType
		if ct == "" {
			ct = f.mime
		}
		if req.ContentType != "" {
			if err := mediacmd.CheckContentType(ct); err != nil {
				return nil, hostErr(wire.ErrInvalid, err.Error())
			}
		} else if !mediacmd.IsMediaType(ct) {
			return nil, hostErr(wire.ErrInvalid, "the file is not audio or video ("+ct+"): name content_type")
		}
		ans.ContentType = ct
	case wire.MediaModeTranscode:
		if !mediacmd.HWAccelKnown(req.HWAccel) {
			return nil, hostErr(wire.ErrInvalid, "hwaccel "+req.HWAccel+": auto, vaapi, qsv, nvenc or none")
		}
		if err := mediacmd.CheckArgs(req.Args); err != nil {
			return nil, hostErr(wire.ErrInvalid, err.Error())
		}
		if !caps.Transcode {
			msg := caps.Reason
			if msg == "" {
				msg = "transcoding is not available on this host"
			}
			return nil, hostErr(wire.ErrUnavailable, msg)
		}
		hw := req.HWAccel
		switch hw {
		case "", wire.MediaHWNone:
			hw = wire.MediaHWNone
		case wire.MediaHWAuto:
			hw = caps.Preferred
		default:
			if !caps.HWAccel[hw].Available {
				return nil, hostErr(wire.ErrUnavailable, hw+" is not available on this host: "+caps.HWAccel[hw].Reason)
			}
		}
		// Over the person's own limit, their oldest transcodes in this app
		// make way (every session of the fake is this app's and this
		// person's) - but only once the server's limit, which counts
		// MediaCaps.Active.Transcodes as other people's, is known to let the
		// new one in: a refused open ends nothing.
		mine, free := h.openTranscodesLocked(), 0
		if lim := caps.Limits.MaxTranscodesPerUser; lim > 0 && mine >= lim {
			free = mine - lim + 1
		}
		if lim := caps.Limits.MaxTranscodes; lim > 0 && caps.Active.Transcodes+mine-free >= lim {
			return nil, hostErr(wire.ErrBusy, "the server runs "+strconv.Itoa(lim)+" transcodes at a time")
		}
		for ; free > 0; free-- {
			h.replaceOldestLocked(wire.MediaModeTranscode)
		}
		ans.HWAccel = hw
		ans.ContentType = "video/mp4"
	default:
		return nil, hostErr(wire.ErrInvalid, "mode "+req.Mode+": direct or transcode")
	}
	if lim := caps.Limits.MaxSessionsPerUser; lim > 0 {
		for h.openStreamsLocked() >= lim {
			h.replaceOldestLocked("")
		}
	}
	h.tokenSeq++
	ans.Session = "ms" + strconv.Itoa(h.tokenSeq)
	ans.URL = "/_appui/_media/" + h.manifest.Name + "/tok" + strconv.Itoa(h.tokenSeq)
	ans.ExpiresAt = time.Now().Add(time.Duration(caps.Limits.SessionTTLS) * time.Second).UTC()
	s := &Stream{Request: req, Answer: ans, Open: true}
	s.Request.Args = append([]string(nil), req.Args...)
	h.Streams = append(h.Streams, s)
	out := ans
	return &out, nil
}

// MediaStreamStateGet answers a session of this app's.
func (h *Host) MediaStreamStateGet(session string) (*pluginkit.MediaStreamState, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.needMediaCall(); err != nil {
		return nil, err
	}
	s := h.streamLocked(session)
	if s == nil {
		return nil, hostErr(wire.ErrNotFound, "no such stream session")
	}
	return &pluginkit.MediaStreamState{
		Session: session, Mode: s.Answer.Mode, Open: s.Open, Ended: s.Ended,
		LastActivity: time.Now().UTC(), ExpiresAt: s.Answer.ExpiresAt,
	}, nil
}

// MediaStreamClose ends a session; an ended one is not an error.
func (h *Host) MediaStreamClose(session string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.needMediaCall(); err != nil {
		return err
	}
	s := h.streamLocked(session)
	if s == nil {
		return hostErr(wire.ErrNotFound, "no such stream session")
	}
	if s.Open {
		s.Open, s.Ended = false, wire.MediaEndedClosed
	}
	return nil
}

// EndStream ends a session as the host would on its own: "idle",
// "expired", "access" or "stopped".
func (h *Host) EndStream(session, reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.streamLocked(session); s != nil && s.Open {
		s.Open, s.Ended = false, reason
	}
}

// ReadInputAt reads up to n bytes of an input from offset (files:read).
func (h *Host) ReadInputAt(ref string, offset int64, n int) ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f, ok := h.files[ref]
	if !ok || !f.asset {
		if err := h.need("files:read"); err != nil {
			return nil, err
		}
	}
	if !ok {
		return nil, hostErr(wire.ErrNotFound, "no such file ref")
	}
	if offset < 0 {
		return nil, hostErr(wire.ErrInvalid, "offset may not be negative")
	}
	if n <= 0 || n > pluginkit.ChunkSize {
		n = pluginkit.ChunkSize
	}
	if offset >= int64(len(f.data)) {
		return nil, io.EOF
	}
	end := offset + int64(n)
	if end > int64(len(f.data)) {
		end = int64(len(f.data))
	}
	return append([]byte(nil), f.data[offset:end]...), nil
}

// replaceOldestLocked ends the oldest open session (of mode, "" for any)
// as "replaced".
func (h *Host) replaceOldestLocked(mode string) {
	for _, s := range h.Streams {
		if s.Open && (mode == "" || s.Answer.Mode == mode) {
			s.Open, s.Ended = false, wire.MediaEndedReplaced
			return
		}
	}
}

func (h *Host) streamLocked(session string) *Stream {
	for _, s := range h.Streams {
		if s.Answer.Session == session && strings.TrimSpace(session) != "" {
			return s
		}
	}
	return nil
}

func (h *Host) openStreamsLocked() int {
	n := 0
	for _, s := range h.Streams {
		if s.Open {
			n++
		}
	}
	return n
}

func (h *Host) openTranscodesLocked() int {
	n := 0
	for _, s := range h.Streams {
		if s.Open && s.Answer.Mode == wire.MediaModeTranscode {
			n++
		}
	}
	return n
}
