package wasmplugin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/mediacmd"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── Streaming media (permission `media:stream`, filex 0.63) ─────────────
//
// An app that plays video asks for a stream session on a file it was opened
// on (media_stream_open) and its interface plays the address it gets: the
// file as it is, with byte ranges, or a fragmented MP4 filex's ffmpeg makes
// from it while the person watches. filex decides nothing about formats -
// the app does, from media_probe - and writes nothing anywhere.
//
// The pieces:
//
//   - media.go: the host functions, the limits, the registry's switches.
//   - media_session.go: the sessions - limits, tokens, idle and life,
//     the access asked again while a session is read.
//   - media_source.go: the loopback address ffmpeg and ffprobe read the file
//     from (127.0.0.1, a port of its own, a token per session, ranges from
//     the storage itself - no copy, no size ceiling).
//   - media_serve.go: the browser's address, <base>/_appui/_media/<app>/
//     <token>, and the ffmpeg each of its requests runs.
//   - media_hw.go: what this server's ffmpeg and hardware can do, found
//     once with short trial encodes.
//   - media_probe.go: ffprobe, read into wire.MediaProbe.
//
// docs/APP-PLUGINS-API.md → "Streaming media (media:stream, 0.63)" is the
// contract.

// MediaLimits are the administrator's limits on stream sessions
// (Admin → Settings → Plugins; FILEX_MEDIA_*).
type MediaLimits struct {
	// MaxTranscodes is how many transcode sessions are open at once on the
	// server; 0 switches transcoding off.
	MaxTranscodes int
	// MaxTranscodesPerUser is how many of those one person holds.
	MaxTranscodesPerUser int
	// MaxSessionsPerUser is how many sessions of either mode one person
	// holds.
	MaxSessionsPerUser int
	// IdleTimeout ends a session that delivered nothing this long.
	IdleTimeout time.Duration
	// SessionTTL is the longest a session lives.
	SessionTTL time.Duration
}

// DefaultMediaLimits are the limits of a server nobody configured: what a
// small machine (four Celeron cores, 8 GB) keeps up with.
func DefaultMediaLimits() MediaLimits {
	return MediaLimits{
		MaxTranscodes:        2,
		MaxTranscodesPerUser: 1,
		MaxSessionsPerUser:   8,
		IdleTimeout:          300 * time.Second,
		SessionTTL:           240 * time.Minute,
	}
}

// normal holds every limit to its floor: a transcode limit of 0 is "off",
// everything else at least one, the clocks at least 15 seconds and a minute.
func (l MediaLimits) normal() MediaLimits {
	if l.MaxTranscodes < 0 {
		l.MaxTranscodes = 0
	}
	if l.MaxTranscodesPerUser < 1 {
		l.MaxTranscodesPerUser = 1
	}
	if l.MaxSessionsPerUser < 1 {
		l.MaxSessionsPerUser = 1
	}
	if l.IdleTimeout < 15*time.Second {
		l.IdleTimeout = 15 * time.Second
	}
	if l.SessionTTL < time.Minute {
		l.SessionTTL = time.Minute
	}
	return l
}

func (l MediaLimits) wire() wire.MediaLimits {
	return wire.MediaLimits{
		MaxTranscodes:        l.MaxTranscodes,
		MaxTranscodesPerUser: l.MaxTranscodesPerUser,
		MaxSessionsPerUser:   l.MaxSessionsPerUser,
		IdleTimeoutS:         int(l.IdleTimeout / time.Second),
		SessionTTLS:          int(l.SessionTTL / time.Second),
	}
}

// MediaOptions configure streaming (Options.Media).
type MediaOptions struct {
	// Limits are the limits at start; SetMediaLimits changes them live.
	// The zero value is DefaultMediaLimits.
	Limits *MediaLimits
	// RenderDevice is the render node a hardware transcode uses
	// (FILEX_MEDIA_RENDER_DEVICE): "" finds the first /dev/dri/renderD*,
	// "off" uses no hardware. A path filex opens, so it is the operator's
	// alone: never an admin setting, never the app's.
	RenderDevice string
}

// mediaEnvAllow are the variables of filex's own environment a media
// process sees, besides PATH and its throwaway home: the hardware drivers'.
// An operator sets them for a derived image whose drivers live elsewhere
// (docs/CONFIGURATION.md → Streaming media).
var mediaEnvAllow = []string{
	"LIBVA_DRIVER_NAME", "LIBVA_DRIVERS_PATH", "LIBVA_MESSAGING_LEVEL",
	"ONEVPL_SEARCH_PATH",
	"CUDA_VISIBLE_DEVICES", "NVIDIA_VISIBLE_DEVICES", "NVIDIA_DRIVER_CAPABILITIES",
}

// mediaEnv is a media process's whole environment.
func mediaEnv(runDir string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + runDir,
		"TMPDIR=" + runDir,
		"TMP=" + runDir,
		"TEMP=" + runDir,
		"LANG=C.UTF-8",
	}
	if sr := os.Getenv("SYSTEMROOT"); sr != "" {
		env = append(env, "SYSTEMROOT="+sr)
	}
	for _, k := range mediaEnvAllow {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// media returns the registry's session manager, made on first use.
func (r *Registry) media() *mediaManager {
	r.mediaOnce.Do(func() {
		r.mediaMgr = newMediaManager(r)
	})
	return r.mediaMgr
}

// SetMediaLimits changes the limits at once (instancesettings SetLive):
// sessions opened from then on are held to them, open ones keep running.
func (r *Registry) SetMediaLimits(l MediaLimits) { r.media().setLimits(l) }

// SetMediaAccess wires the question a person's stream asks again while it
// is read (handlers.MediaAccess): is the account on, does the credential the
// stream was opened with still stand (MediaGrant), does the tenant still
// have the storage, is the file still inside the request's root, may the
// person still read it, and is it not in an encrypted folder? Nil answers
// yes (a server with no accounts to switch off and no ACL).
func (r *Registry) SetMediaAccess(fn func(ctx context.Context, q MediaAccessQuery) bool) {
	r.media().setAccess(fn)
}

// MediaAccessQuery is what a person's stream asks again.
type MediaAccessQuery struct {
	UserID    int64
	StorageID int64
	Rel       string
	Grant     MediaGrant
}

// MediaGrant is what a person's request opened a stream with, as the door
// that ran the call read it (handlers: the interface's call, the screen's
// event, WithMediaGrant). A stream is a credential-free address that lives
// for hours; it lives only while what let it open still stands: signed out,
// the session ended, the token revoked or narrowed, the stream ends.
type MediaGrant struct {
	// TokenID is the API token the request carried; 0 for none.
	TokenID int64
	// Session asks again whether the sign-in session the request carried
	// still stands; nil when it carried none (a token, a header proxy).
	Session func(ctx context.Context) bool
	// Root is the request's root ("<adapter>://<rel>": a token's `root:`
	// narrowed by X-Filex-Root), "" for none.
	Root string
}

type mediaGrantKey struct{}

// WithMediaGrant is ctx carrying what the request was made with, for a
// stream a call on it opens. A person's media_stream_open without one is
// refused: only a door that says how the person signed in opens streams.
func WithMediaGrant(ctx context.Context, g MediaGrant) context.Context {
	return context.WithValue(ctx, mediaGrantKey{}, g)
}

func mediaGrantFrom(ctx context.Context) (MediaGrant, bool) {
	g, ok := ctx.Value(mediaGrantKey{}).(MediaGrant)
	return g, ok
}

// WarmMedia finds what this server's ffmpeg and hardware can do, so the
// first media_capabilities does not wait for the trial encodes - when an
// installed app holds media:stream; a server with none runs no ffmpeg for
// it (the first call finds it then). The server calls it once, in the
// background, after Load.
func (r *Registry) WarmMedia(ctx context.Context) {
	r.mu.RLock()
	wanted := false
	for _, p := range r.byID {
		if p.Grants.Has(PermMediaStream) {
			wanted = true
			break
		}
	}
	r.mu.RUnlock()
	if wanted {
		_ = r.media().capabilities(ctx)
	}
}

// mediaRegistryState is the registry's part of streaming (Registry embeds
// it so the constructor's literal does not change).
type mediaRegistryState struct {
	mediaOnce sync.Once
	mediaMgr  *mediaManager
}

// ── the host functions ─────────────────────────────────────────────────

// mediaCall is who may use media:stream at all: not a thumbnail (thumbHostFns
// refuses it before this) and not a route visit (routeHostFns likewise).
//
// mediaCaller is who may probe or open, and whose the sessions are: a call a
// person made - a screen or a job of theirs - or a share link's viewer
// (share_view.go: the link and the page visit), never an app's public page
// (a stranger the app answers itself), the wake-up (nobody) or a call
// without a person.
func mediaCaller(s *Scope) (mediaOwner, error) {
	if s.share != nil {
		return mediaOwner{shareID: s.share.id, visit: s.share.visit}, nil
	}
	if s.page != nil {
		return mediaOwner{}, hostErr(wire.ErrPermissionDenied, "a public page cannot use media:stream")
	}
	if s.system || s.actor == nil || s.actor.ID <= 0 {
		return mediaOwner{}, hostErr(wire.ErrPermissionDenied, "media:stream is used on a person's behalf, and this call has no person")
	}
	return mediaOwner{userID: s.actor.ID}, nil
}

func hfMediaCapabilities(ctx context.Context, s *Scope, _ json.RawMessage) (any, error) {
	m := s.reg.media()
	caps := m.capabilities(ctx)
	who, _ := mediaCaller(s)
	caps.Active = m.active(who)
	return caps, nil
}

func hfMediaProbe(ctx context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req wire.MediaProbeRequest
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	if _, err := mediaCaller(s); err != nil {
		return nil, err
	}
	if err := needRead(s); err != nil {
		return nil, err
	}
	if req.TimeoutS < 0 || req.TimeoutS > 60 {
		return nil, hostErr(wire.ErrInvalid, "timeout_s: at most 60 seconds")
	}
	f, size, err := mediaInput(ctx, s, req.Ref)
	if err != nil {
		return nil, err
	}
	timeout := 15 * time.Second
	if req.TimeoutS > 0 {
		timeout = time.Duration(req.TimeoutS) * time.Second
	}
	return s.reg.media().probe(ctx, mediaFile{storageID: s.storageID, rel: f.Rel, size: size}, timeout)
}

func hfMediaStreamOpen(ctx context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req wire.MediaStreamRequest
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	who, err := mediaCaller(s)
	if err != nil {
		return nil, err
	}
	if s.writable {
		return nil, hostErr(wire.ErrPermissionDenied, "a stream is opened from a screen (view_event or an interface's call), not a job")
	}
	if err := needRead(s); err != nil {
		return nil, err
	}
	// ⚠ A link that hands the file out a set number of times does not
	// stream: a stream is an address that serves the file for hours, any
	// number of times over, and would turn one download into as many as
	// a visitor likes. The visitor downloads the file instead.
	if sh := s.share; sh != nil && sh.capped {
		return nil, hostErr(wire.ErrLinkCapped, "this share link hands the file out a set number of times, and does not stream it: download it instead")
	}
	var grant MediaGrant
	if s.share == nil {
		g, ok := mediaGrantFrom(ctx)
		if !ok {
			return nil, hostErr(wire.ErrPermissionDenied, "a stream is opened from a screen (view_event or an interface's call)")
		}
		grant = g
	}
	f, size, err := mediaInput(ctx, s, req.Ref)
	if err != nil {
		return nil, err
	}
	m := s.reg.media()
	file, err := m.fingerprint(ctx, mediaFile{storageID: s.storageID, rel: f.Rel, size: size})
	if err != nil {
		return nil, err
	}
	o := mediaOpen{
		app: s.plugin.Row.Name, pluginID: s.plugin.Row.ID,
		userID: who.userID, shareID: who.shareID, visit: who.visit,
		grant: grant, file: file, mode: req.Mode,
	}
	if o.tenants, err = s.callTenants(ctx); err != nil {
		return nil, hostErr(wire.ErrUnavailable, "the call's tenant could not be read")
	}
	if sh := s.share; sh != nil {
		// A link's session lives while the link serves THIS file (its
		// expiry, PIN, creator and member rule, asked by the door's own
		// reading of them): mediaManager.checkAccess.
		rel := f.Rel
		o.alive = func(ctx context.Context) bool { return sh.alive != nil && sh.alive(ctx, rel) }
	}
	switch req.Mode {
	case wire.MediaModeDirect:
		ct := req.ContentType
		if ct != "" {
			if err := mediacmd.CheckContentType(ct); err != nil {
				return nil, hostErr(wire.ErrInvalid, err.Error())
			}
		} else {
			ct, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(f.Mime)), ";")
			ct = strings.TrimSpace(ct)
			if !mediacmd.IsMediaType(ct) {
				return nil, hostErr(wire.ErrInvalid, "the file is not audio or video ("+f.Mime+"): name content_type")
			}
		}
		o.contentType = ct
	case wire.MediaModeTranscode:
		if !mediacmd.HWAccelKnown(req.HWAccel) {
			return nil, hostErr(wire.ErrInvalid, "hwaccel "+req.HWAccel+": auto, vaapi, qsv, nvenc or none")
		}
		if err := mediacmd.CheckArgs(req.Args); err != nil {
			return nil, hostErr(wire.ErrInvalid, err.Error())
		}
		caps := m.capabilities(ctx)
		if !caps.Transcode {
			return nil, hostErr(wire.ErrUnavailable, caps.Reason)
		}
		hw := req.HWAccel
		switch hw {
		case "", wire.MediaHWNone:
			hw = wire.MediaHWNone
		case wire.MediaHWAuto:
			hw = caps.Preferred
		default:
			if info := caps.HWAccel[hw]; !info.Available {
				return nil, hostErr(wire.ErrUnavailable, hw+" is not available on this server: "+info.Reason)
			}
		}
		o.hwaccel = hw
		o.args = append([]string(nil), req.Args...)
		o.contentType = "video/mp4"
	default:
		return nil, hostErr(wire.ErrInvalid, "mode "+req.Mode+": direct or transcode")
	}
	out, err := m.open(o)
	if err != nil {
		return nil, err
	}
	// On a share link a session is counted in the link's downloads, the
	// way its page's own ?inline=1 is (a capped link was refused above).
	// Counted after the open, so a refused open counts nothing.
	if sh := s.share; sh != nil && (sh.claim == nil || !sh.claim(ctx)) {
		_ = m.closeSession(o.app, who, out.Session)
		return nil, hostErr(wire.ErrPermissionDenied, "this share link has no downloads left")
	}
	return out, nil
}

func hfMediaStreamState(_ context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req wire.MediaSessionRef
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	who, err := mediaCaller(s)
	if err != nil {
		return nil, err
	}
	return s.reg.media().state(s.plugin.Row.Name, who, req.Session)
}

func hfMediaStreamClose(_ context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req wire.MediaSessionRef
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	who, err := mediaCaller(s)
	if err != nil {
		return nil, err
	}
	if err := s.reg.media().closeSession(s.plugin.Row.Name, who, req.Session); err != nil {
		return nil, err
	}
	return map[string]bool{"closed": true}, nil
}

// mediaInput is the input file a probe or a session is about - one of the
// call's inputs on a storage (never an output, an engine artefact or an
// asset) - and its size.
func mediaInput(ctx context.Context, s *Scope, ref string) (*scopeFile, int64, error) {
	f, ok := s.file(ref)
	if !ok || f.Output || f.Asset || f.Rel == "" || f.Path != "" {
		return nil, 0, hostErr(wire.ErrNotFound, "no such input ref")
	}
	if s.storageID <= 0 || s.reg.opts.StorageResolver == nil {
		return nil, 0, hostErr(wire.ErrUnavailable, "no storage for this call")
	}
	size := f.Size
	if size <= 0 && s.drv != nil {
		if obj, err := s.drv.Stat(ctx, f.Rel); err == nil {
			size = obj.Size
		}
	}
	if size <= 0 {
		return nil, 0, hostErr(wire.ErrInvalid, "the file is empty, or its size is unknown")
	}
	return f, size, nil
}

// ── file_read_at ───────────────────────────────────────────────────────

// hfFileReadAt reads one range of an input without a handle: up to `max`
// bytes (1 MiB at most) from `offset`. The frame is file_read's: 0x00 + the
// bytes, 0x01 at or past the end, 0x02 + an error envelope (rawFn).
func hfFileReadAt(ctx context.Context, s *Scope, in []byte) ([]byte, error) {
	var req wire.FileReadAtRequest
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	f, ok := s.file(req.Ref)
	if !ok {
		return nil, hostErr(wire.ErrNotFound, "no such file ref")
	}
	if !s.thumb && !f.Asset {
		if err := needRead(s); err != nil {
			return nil, err
		}
	}
	if req.Offset < 0 {
		return nil, hostErr(wire.ErrInvalid, "offset may not be negative")
	}
	n := req.Max
	if n <= 0 || n > maxChunk {
		n = maxChunk
	}
	if f.Size > 0 && req.Offset >= f.Size {
		return []byte{1}, nil
	}
	rc, err := s.openRange(ctx, f, req.Offset, int64(n))
	if err != nil {
		if errors.Is(err, io.EOF) {
			return []byte{1}, nil
		}
		return nil, err
	}
	defer rc.Close()
	buf := make([]byte, 1+n)
	got, err := io.ReadFull(rc, buf[1:])
	if got == 0 {
		if err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return []byte{1}, nil
		}
		return nil, hostErr(wire.ErrUnavailable, "read: "+err.Error())
	}
	return buf[:1+got], nil
}

// openRange opens [off, off+n) of a scope file: a spool file by seeking, a
// storage file with the driver's ranged read where it has one, else by
// reading up to off and discarding it.
func (s *Scope) openRange(ctx context.Context, f *scopeFile, off, n int64) (io.ReadCloser, error) {
	if f.Path != "" {
		fh, err := os.Open(f.Path)
		if err != nil {
			return nil, hostErr(wire.ErrUnavailable, "open: "+err.Error())
		}
		if _, err := fh.Seek(off, io.SeekStart); err != nil {
			_ = fh.Close()
			return nil, hostErr(wire.ErrUnavailable, "seek: "+err.Error())
		}
		return storage.LimitReadCloser(fh, n), nil
	}
	if s.drv == nil {
		return nil, hostErr(wire.ErrUnavailable, "no storage for this call")
	}
	rc, err := rangeOf(s.drv, f.Rel).ReadRange(ctx, off, n)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, io.EOF
		}
		if errors.Is(err, storage.ErrNotFound) {
			return nil, hostErr(wire.ErrNotFound, "the file is gone")
		}
		return nil, hostErr(wire.ErrUnavailable, "open: "+err.Error())
	}
	return rc, nil
}
