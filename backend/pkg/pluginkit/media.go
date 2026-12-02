package pluginkit

import (
	"encoding/json"
	"errors"
	"io"

	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── Streaming media (permission `media:stream`, filex 0.63) ─────────────
//
// A video app asks filex for a stream session on a file it was opened on and
// puts the address it gets in its interface's <video> (the interface needs
// `ui.media_stream`, which lets that address into its media-src). filex
// either serves the file as it is, with byte ranges, or runs ffmpeg on it
// and serves a fragmented MP4 while the person watches; the app writes the
// ffmpeg OUTPUT options (codecs, filters, rates), filex writes everything
// else. docs/APP-PLUGINS-API.md → "Streaming media (media:stream, 0.63)".
//
// The types are the wire's, re-exported so an app imports one package.

type (
	// MediaCapabilities is what this server can do for a stream.
	MediaCapabilities = wire.MediaCapabilities
	// MediaHWInfo is filex's finding for one hardware kind.
	MediaHWInfo = wire.MediaHWInfo
	// MediaLimits are the administrator's limits on stream sessions.
	MediaLimits = wire.MediaLimits
	// MediaActive counts the transcode sessions open now.
	MediaActive = wire.MediaActive
	// MediaProbe is what ffprobe found in a file.
	MediaProbe = wire.MediaProbe
	// MediaVideoStream is one video stream of a probed file.
	MediaVideoStream = wire.MediaVideoStream
	// MediaAudioStream is one audio stream of a probed file.
	MediaAudioStream = wire.MediaAudioStream
	// MediaSubtitleInfo is one subtitle stream of a probed file.
	MediaSubtitleInfo = wire.MediaSubtitleInfo
	// MediaStreamRequest asks for a stream session.
	MediaStreamRequest = wire.MediaStreamRequest
	// MediaStream is an open session.
	MediaStream = wire.MediaStream
	// MediaStreamState is a session's state.
	MediaStreamState = wire.MediaStreamState
)

// The modes and hardware kinds, re-exported.
const (
	MediaModeDirect    = wire.MediaModeDirect
	MediaModeTranscode = wire.MediaModeTranscode
	MediaHWAuto        = wire.MediaHWAuto
	MediaHWVAAPI       = wire.MediaHWVAAPI
	MediaHWQSV         = wire.MediaHWQSV
	MediaHWNVENC       = wire.MediaHWNVENC
	MediaHWNone        = wire.MediaHWNone
)

// MediaCapabilitiesGet answers what this server can do for a stream: whether
// ffmpeg and ffprobe are installed, which hardware works, which encoders the
// ffmpeg has, the administrator's limits and how many transcodes run now.
// Any call may ask (not a thumbnail or a route visit).
func MediaCapabilitiesGet() (*MediaCapabilities, error) {
	var out MediaCapabilities
	if err := callJSON(hostMediaCapabilities, struct{}{}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// MediaProbeFile asks ffprobe about one of the call's inputs: its length,
// container, and every video, audio and subtitle stream. timeoutS 0 is 15
// seconds (at most 60). Needs `files:read` too; a screen or a job of a
// person may ask.
func MediaProbeFile(ref string, timeoutS int) (*MediaProbe, error) {
	var out MediaProbe
	if err := callJSON(hostMediaProbe, wire.MediaProbeRequest{Ref: ref, TimeoutS: timeoutS}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// MediaStreamOpen opens a stream session on one of the call's inputs and
// answers the address the interface plays. Only a screen opens one (a
// view_event or an interface's `call`); needs `files:read` too. busy: the
// administrator's limit is reached; unavailable: no ffmpeg, transcoding
// switched off, or the hardware asked for does not work here.
func MediaStreamOpen(req MediaStreamRequest) (*MediaStream, error) {
	var out MediaStream
	if err := callJSON(hostMediaStreamOpen, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// MediaStreamStateGet answers a session's state: open or why it ended, the
// transcodes it ran, the bytes it sent and the last ffmpeg error output.
func MediaStreamStateGet(session string) (*MediaStreamState, error) {
	var out MediaStreamState
	if err := callJSON(hostMediaStreamState, wire.MediaSessionRef{Session: session}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// MediaStreamClose ends a session: its address stops answering and its
// ffmpeg is stopped. Closing a session that already ended is not an error.
func MediaStreamClose(session string) error {
	return callJSON(hostMediaStreamClose, wire.MediaSessionRef{Session: session}, nil)
}

// ReadInputAt reads up to n bytes (at most ChunkSize) of one of the call's
// inputs from byte offset (permission `files:read`, filex 0.63): what a
// container parser needs to read an index at the end of a file without
// reading everything before it. io.EOF when offset is at or past the end;
// a short read is not an error.
func ReadInputAt(ref string, offset int64, n int) ([]byte, error) {
	if n <= 0 || n > ChunkSize {
		n = ChunkSize
	}
	b, err := json.Marshal(wire.FileReadAtRequest{Ref: ref, Offset: offset, Max: n})
	if err != nil {
		return nil, err
	}
	raw := hostFileReadAt(b)
	if raw == nil {
		return nil, ErrNotWasm
	}
	if len(raw) == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	switch raw[0] {
	case 0:
		return raw[1:], nil
	case 1:
		return nil, io.EOF
	}
	var env envelope
	if json.Unmarshal(raw[1:], &env) == nil && env.Error != nil {
		return nil, &HostError{Code: env.Error.Code, Message: env.Error.Message}
	}
	return nil, errors.New("pluginkit: file_read_at failed")
}
