package wire

import "time"

// ── Streaming media (permission `media:stream`, filex 0.63) ─────────────
//
// An app that plays video asks filex for a STREAM SESSION on one file it was
// handed (a ref, never a path). filex answers with an address the app's own
// interface puts in a <video> or <audio> element: either the file itself,
// served with byte ranges (MediaModeDirect), or a fragmented MP4 that filex's
// ffmpeg makes from it while the person watches (MediaModeTranscode). The
// session writes nothing anywhere; it ends when the app closes it, when
// nobody has read it for a while, when its life is over, or when the person
// loses access to the file.
//
// docs/APP-PLUGINS-API.md → "Streaming media (media:stream, 0.63)" is the
// contract; these are its JSON shapes.

// Stream modes (MediaStreamRequest.Mode).
const (
	// MediaModeDirect serves the file as it is, with byte ranges: for a
	// file the browser can already play.
	MediaModeDirect = "direct"
	// MediaModeTranscode serves a fragmented MP4 that ffmpeg makes from the
	// file while it is read.
	MediaModeTranscode = "transcode"
)

// Hardware a transcode asks for (MediaStreamRequest.HWAccel). The app names
// the kind; filex adds the device and the flags (it never takes a device
// path or a hardware flag from the app).
const (
	// MediaHWAuto is MediaCapabilities.Preferred: the first of vaapi, qsv,
	// nvenc that filex's own trial encode proved working, else none.
	MediaHWAuto = "auto"
	// MediaHWVAAPI is VA-API (Intel, AMD) on the server's render node.
	MediaHWVAAPI = "vaapi"
	// MediaHWQSV is Intel Quick Sync (oneVPL) on the server's render node.
	MediaHWQSV = "qsv"
	// MediaHWNVENC is NVIDIA's encoder (CUDA).
	MediaHWNVENC = "nvenc"
	// MediaHWNone is the processor alone (software decode and encode).
	MediaHWNone = "none"
)

// How a transcode was ended when it did not exit by itself and filex did
// not stop it (MediaStreamState.ExitReason, 0.63).
const (
	// MediaExitKilled: a signal filex did not send ended ffmpeg (LastExit
	// -1): the system's out-of-memory killer, an operator, a crash.
	MediaExitKilled = "killed"
	// MediaExitOutOfMemory: killed while the memory cgroup filex runs in
	// counted an out-of-memory kill (cgroup v2 memory.events oom_kill): the
	// container's memory limit is too low for this transcode.
	MediaExitOutOfMemory = "out_of_memory"
)

// MediaCapabilities is media_capabilities' answer: what this server can do
// for a stream, what the administrator allows, and how much of it is in use.
type MediaCapabilities struct {
	// Transcode is true when a transcode session may be opened at all:
	// ffmpeg is installed and the administrator allows at least one
	// transcode at a time.
	Transcode bool `json:"transcode"`
	// Probe is true when media_probe works (ffprobe was found beside ffmpeg
	// or on PATH).
	Probe bool `json:"probe"`
	// Reason says why Transcode is false, in English, for the app's log.
	Reason string `json:"reason,omitempty"`
	// HWAccel is filex's finding for each hardware kind (vaapi, qsv,
	// nvenc): whether a trial encode worked, and with which encoders.
	HWAccel map[string]MediaHWInfo `json:"hwaccel"`
	// Preferred is what "auto" means on this server: vaapi, qsv, nvenc or
	// none.
	Preferred string `json:"preferred"`
	// Encoders are the video and audio encoders this server's ffmpeg was
	// built with, among the ones a stream is likely to name (libx264,
	// h264_vaapi, aac, libopus, ...). Hardware encoders are listed here
	// even when the hardware is missing; MediaHWInfo says whether it works.
	Encoders []string `json:"encoders"`
	// Limits are the administrator's limits (Admin → Settings → Plugins).
	Limits MediaLimits `json:"limits"`
	// Active counts the transcode sessions open now.
	Active MediaActive `json:"active"`
}

// MediaHWInfo is filex's finding for one hardware kind.
type MediaHWInfo struct {
	// Available: filex's trial encode with this hardware worked.
	Available bool `json:"available"`
	// Encoders are this kind's encoders the server's ffmpeg was built with
	// (h264_vaapi, hevc_vaapi, ...), whether or not the hardware works.
	Encoders []string `json:"encoders,omitempty"`
	// Reason says why Available is false ("no render node in this
	// container", "the trial encode failed: ..."), in English.
	Reason string `json:"reason,omitempty"`
}

// MediaLimits are the administrator's limits on stream sessions.
type MediaLimits struct {
	// MaxTranscodes is how many transcode sessions the server runs at once
	// (0: transcoding is switched off).
	MaxTranscodes int `json:"max_transcodes"`
	// MaxTranscodesPerUser is how many of those one person may hold.
	MaxTranscodesPerUser int `json:"max_transcodes_per_user"`
	// MaxSessionsPerUser is how many sessions of either mode one person may
	// hold open.
	MaxSessionsPerUser int `json:"max_sessions_per_user"`
	// IdleTimeoutS: a session that delivered nothing for this long (no
	// request open, or the browser stopped reading) ends and its ffmpeg is
	// stopped.
	IdleTimeoutS int `json:"idle_timeout_s"`
	// SessionTTLS is the longest a session and its address live.
	SessionTTLS int `json:"session_ttl_s"`
}

// MediaActive counts the transcode sessions open now.
type MediaActive struct {
	// Transcodes on the whole server.
	Transcodes int `json:"transcodes"`
	// Mine: the asking person's.
	Mine int `json:"mine"`
}

// MediaProbeRequest is media_probe's question.
type MediaProbeRequest struct {
	// Ref is one of the call's inputs (`in:N`), a file of a storage.
	Ref string `json:"ref"`
	// TimeoutS bounds the probe (default 15, at most 60).
	TimeoutS int `json:"timeout_s,omitempty"`
}

// MediaProbe is what ffprobe found in a file.
type MediaProbe struct {
	// DurationS is the length in seconds (0 when the container does not
	// say).
	DurationS float64 `json:"duration_s"`
	// Container is ffprobe's format name ("mov,mp4,m4a,3gp,3g2,mj2",
	// "matroska,webm").
	Container string `json:"container"`
	// BitRate is the overall bit rate in bits per second, when known.
	BitRate int64 `json:"bit_rate,omitempty"`
	// Size is the file's size in bytes.
	Size      int64               `json:"size,omitempty"`
	Video     []MediaVideoStream  `json:"video"`
	Audio     []MediaAudioStream  `json:"audio"`
	Subtitles []MediaSubtitleInfo `json:"subtitles"`
}

// MediaVideoStream is one video stream of a probed file.
type MediaVideoStream struct {
	// Index is the stream's index in the file (what `-map 0:<index>` names).
	Index int `json:"index"`
	// Codec is ffprobe's codec name (h264, hevc, prores, av1, vp9, ...).
	Codec string `json:"codec"`
	// Profile is the codec profile ("High", "Main 10", "Rext").
	Profile string `json:"profile,omitempty"`
	// PixFmt is the pixel format (yuv420p, yuv422p10le, ...).
	PixFmt string `json:"pix_fmt,omitempty"`
	// Chroma is the subsampling read from PixFmt: "4:2:0", "4:2:2",
	// "4:4:4", "4:0:0" (grey), the rare "4:1:1", "4:4:0", "4:1:0", or ""
	// when the format says none (RGB).
	Chroma string `json:"chroma,omitempty"`
	// BitDepth is the bits per component (8, 10, 12), 0 when unknown.
	BitDepth int     `json:"bit_depth,omitempty"`
	Width    int     `json:"width"`
	Height   int     `json:"height"`
	FPS      float64 `json:"fps,omitempty"`
	// Rotation is the display rotation in degrees (0, 90, 180, 270).
	Rotation int `json:"rotation,omitempty"`
	// FieldOrder is ffprobe's field order: "progressive", or "tt", "bb",
	// "tb", "bt" for interlaced pictures (a deinterlace filter is then
	// wanted); "" when ffprobe does not say.
	FieldOrder string `json:"field_order,omitempty"`
	// ColorTransfer is "smpte2084" for HDR10/PQ, "arib-std-b67" for HLG.
	ColorTransfer  string `json:"color_transfer,omitempty"`
	ColorPrimaries string `json:"color_primaries,omitempty"`
	BitRate        int64  `json:"bit_rate,omitempty"`
	Default        bool   `json:"default,omitempty"`
}

// MediaAudioStream is one audio stream of a probed file.
type MediaAudioStream struct {
	Index      int    `json:"index"`
	Codec      string `json:"codec"`
	Profile    string `json:"profile,omitempty"`
	Channels   int    `json:"channels,omitempty"`
	Layout     string `json:"layout,omitempty"`
	SampleRate int    `json:"sample_rate,omitempty"`
	BitRate    int64  `json:"bit_rate,omitempty"`
	Language   string `json:"language,omitempty"`
	Default    bool   `json:"default,omitempty"`
}

// MediaSubtitleInfo is one subtitle stream of a probed file. A stream session
// does not carry subtitles; this says they are there.
type MediaSubtitleInfo struct {
	Index    int    `json:"index"`
	Codec    string `json:"codec"`
	Language string `json:"language,omitempty"`
	Default  bool   `json:"default,omitempty"`
}

// MediaStreamRequest is media_stream_open's question.
type MediaStreamRequest struct {
	// Ref is one of the call's inputs (`in:N`), a file of a storage.
	Ref string `json:"ref"`
	// Mode is MediaModeDirect or MediaModeTranscode.
	Mode string `json:"mode"`
	// HWAccel is the hardware a transcode uses (MediaHW*; default none).
	// Ignored in direct mode.
	HWAccel string `json:"hwaccel,omitempty"`
	// Args are ffmpeg OUTPUT options for a transcode: codecs, filters,
	// rates, mapping. filex writes everything around them - the hardware
	// flags, the start time, the input, the container and where it goes -
	// and refuses an option that is not on its list (docs: "What a
	// transcode may say"). Ignored in direct mode.
	Args []string `json:"args,omitempty"`
	// ContentType is what a direct stream is served as (`video/*` or
	// `audio/*`); default the file's own type. Ignored for a transcode,
	// which is always video/mp4.
	ContentType string `json:"content_type,omitempty"`
}

// MediaStream is an open session.
type MediaStream struct {
	// Session names it to media_stream_state and media_stream_close.
	Session string `json:"session"`
	// URL is the address the app's interface puts in <video src>. It is the
	// credential: whoever holds it can read the stream until the session
	// ends. A transcode is started at a time by adding `?start=<seconds>`.
	URL string `json:"url"`
	// Mode is the session's mode.
	Mode string `json:"mode"`
	// HWAccel is the hardware the transcode uses ("auto" answered with what
	// it meant); empty in direct mode.
	HWAccel string `json:"hwaccel,omitempty"`
	// ContentType is what the address answers with.
	ContentType string `json:"content_type"`
	// ExpiresAt is when the session ends whatever happens.
	ExpiresAt time.Time `json:"expires_at"`
	// IdleTimeoutS: having delivered nothing this long, the session ends.
	IdleTimeoutS int `json:"idle_timeout_s"`
}

// Why a session ended (MediaStreamState.Ended).
const (
	MediaEndedClosed   = "closed"
	MediaEndedReplaced = "replaced"
	MediaEndedIdle     = "idle"
	MediaEndedExpired  = "expired"
	MediaEndedAccess   = "access"
	MediaEndedStopped  = "stopped"
	// MediaEndedChanged: the file is no longer the one the session was
	// opened on (written over, replaced, moved or deleted).
	MediaEndedChanged = "changed"
)

// MediaStreamState is media_stream_state's answer.
type MediaStreamState struct {
	Session string `json:"session"`
	Mode    string `json:"mode"`
	// Open is false once the session ended (and stays answerable for a
	// minute, so an app can read why).
	Open bool `json:"open"`
	// Ended says why a closed session ended: "closed" (the app),
	// "replaced" (the same person opened another in this app over the
	// per-person limit), "idle", "expired", "access" (the person may no
	// longer read the file, their account is off, or the app lost its grant
	// or was stopped), "stopped" (filex shut down).
	Ended string `json:"ended,omitempty"`
	// Running is true while an ffmpeg of this session is writing.
	Running bool `json:"running"`
	// Runs counts the transcodes started (one per request; a seek is one).
	Runs int `json:"runs"`
	// BytesSent counts what reached the browser.
	BytesSent int64 `json:"bytes_sent"`
	// LastExit is the exit code of the last transcode that ended (-1 when
	// filex stopped it: the browser left or a newer request replaced it).
	LastExit *int `json:"last_exit,omitempty"`
	// ExitReason says how the last transcode that ended was ended when it
	// did not exit by itself and filex did not stop it (0.63):
	// MediaExitKilled or MediaExitOutOfMemory, with LastExit -1. Empty for
	// an exit of ffmpeg's own (LastExit its code) and for a run filex
	// stopped (LastExit -1: the browser left, a newer request replaced it,
	// the session ended), which a player may simply open again.
	ExitReason string `json:"exit_reason,omitempty"`
	// StderrTail is the end of the last transcode's ffmpeg error output.
	StderrTail   string    `json:"stderr_tail,omitempty"`
	LastActivity time.Time `json:"last_activity"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// MediaSessionRef names a session (media_stream_state, media_stream_close).
type MediaSessionRef struct {
	Session string `json:"session"`
}

// FileReadAtRequest is file_read_at's question: up to Max bytes of Ref from
// byte Offset (Max at most 1 MiB, like file_read).
type FileReadAtRequest struct {
	Ref    string `json:"ref"`
	Offset int64  `json:"offset"`
	Max    int    `json:"max"`
}
