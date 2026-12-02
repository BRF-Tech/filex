// Package mediacmd is the rule a transcode stream's ffmpeg options are held
// to (permission `media:stream`, filex 0.63). It is shared by the host
// (internal/wasmplugin) and the test kit (pluginkit/plugintest), so an app's
// tests refuse exactly what filex refuses.
//
// # Why a list, not the engine argument rule
//
// engine_run's rule is "every argument is a bare token": nothing that names
// a path, a list or a protocol. That keeps an engine inside its run
// directory, and a run directory is thrown away when the job ends. A stream
// runs for hours, while somebody watches, from a screen; a bare token that
// ffmpeg reads as one more OUTPUT file (`out.mkv`), a `-report`, a
// `-vstats`, or a second `-movflags` that unfragments the stream would each
// be a bare token too. So the app writes only OUTPUT options, each of them
// on this list with the number of values it takes, and filex writes the rest
// of the command line: the hardware flags, the start time, the input, the
// container and where it goes (stdout).
//
// # Filters
//
// A `-vf` / `-af` graph is free text. It is decoded the way ffmpeg decodes
// it (graph.go: quotes and backslashes taken out, pads, @instances) and every
// filter it names must be on a closed list of what a player needs
// (streamFilters): scaling, deinterlacing, pixel formats, tone-mapping,
// resampling. Every value also keeps the bare-token shape: no `/`, no `\`, no
// `..`, no NUL, no leading `@`. engine_run's ffmpeg is held to a rule of its
// own (CheckCommand, command.go), through pluginkit/enginecmd.
package mediacmd

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// MaxArgs is how many arguments a stream's options may be.
const MaxArgs = 128

// maxValue is the longest one value may be (a filter graph included).
const maxValue = 1024

// options are the OUTPUT options a stream may name, by their base name (the
// part before a stream specifier: `-c:v:0` is `c`), with whether they take a
// value. Anything else is refused - an option ffmpeg reads as global or as
// an input option, one that writes a file (`-report`, `-vstats`,
// `-passlogfile`, `-progress`, `-dump_attachment`, encoder parameter strings
// that name stats or dump files), and the ones filex writes itself (`-f`,
// `-movflags`, `-ss`, `-i`, `-y`, the hardware flags).
var options = map[string]bool{
	// codecs and rate control
	"c": true, "codec": true, "vcodec": true, "acodec": true,
	"b": true, "maxrate": true, "minrate": true, "bufsize": true,
	"crf": true, "qp": true, "q": true, "qscale": true, "global_quality": true,
	"preset": true, "tune": true, "profile": true, "level": true,
	"rc": true, "rc_mode": true, "cq": true, "qmin": true, "qmax": true,
	"low_power": true, "look_ahead": true, "look_ahead_depth": true, "async_depth": true,
	"bf": true, "refs": true, "g": true, "keyint_min": true, "sc_threshold": true,
	"forced-idr": true, "quality": true, "compression_level": true,
	"deadline": true, "cpu-used": true, "row-mt": true, "tag": true, "bsf": true,
	"strict": true,
	// pictures, sound, filters
	"vf": true, "af": true, "filter": true, "pix_fmt": true, "s": true, "r": true,
	"aspect": true, "fps_mode": true, "vsync": true,
	"ac": true, "ar": true, "sample_fmt": true, "ch_layout": true,
	// what goes in, and for how long
	"map": true, "map_metadata": true, "map_chapters": true, "t": true, "to": true,
	"an": false, "vn": false, "sn": false, "dn": false, "shortest": false,
	// the muxer's timing
	"threads": true, "filter_threads": true, "max_muxing_queue_size": true,
	"frag_duration": true, "min_frag_duration": true, "avoid_negative_ts": true,
	"muxdelay": true, "muxpreload": true,
}

// filterOptions are the options whose value is a filter graph.
var filterOptions = map[string]bool{"vf": true, "af": true, "filter": true}

// specRe is a stream specifier after an option's base name (`v`, `a:1`,
// `0`, `v:0`).
var specRe = regexp.MustCompile(`^[vVasdt0-9]+(:[a-z0-9]+){0,2}$`)

// CheckArgs holds a transcode's options to the rule (the package comment).
// The error is a sentence for the app's author.
func CheckArgs(args []string) error {
	if len(args) > MaxArgs {
		return fmt.Errorf("too many arguments (at most %d)", MaxArgs)
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || len(a) < 2 {
			return fmt.Errorf("argument %d %q is not an option: a stream's arguments are ffmpeg output options, and filex writes the input and the output itself", i, clip(a))
		}
		base, spec, _ := strings.Cut(a[1:], ":")
		takes, ok := options[base]
		if !ok {
			return fmt.Errorf("option %q is not one a stream may set (docs: What a transcode may say)", clip(a))
		}
		if spec != "" && !specRe.MatchString(spec) {
			return fmt.Errorf("option %q: %q is not a stream specifier", clip(a), clip(spec))
		}
		if !takes {
			continue
		}
		if i+1 >= len(args) {
			return fmt.Errorf("option %q needs a value", clip(a))
		}
		i++
		if err := checkValue(args[i]); err != nil {
			return fmt.Errorf("option %q: %w", clip(a), err)
		}
		if filterOptions[base] {
			if err := checkStreamGraph(args[i]); err != nil {
				return fmt.Errorf("option %q: %w", clip(a), err)
			}
		}
	}
	return nil
}

// checkValue is the bare-token shape every value keeps.
func checkValue(v string) error {
	switch {
	case v == "":
		return errors.New("an empty value")
	case len(v) > maxValue:
		return fmt.Errorf("a value longer than %d characters", maxValue)
	case strings.ContainsAny(v, "/\\\x00"), strings.Contains(v, ".."):
		return fmt.Errorf("value %q may not contain path separators or '..'", clip(v))
	case strings.HasPrefix(v, "@"):
		return fmt.Errorf("value %q may not read a file list", clip(v))
	}
	return nil
}

// HWAccelKnown reports whether s names a hardware kind a stream may ask for
// (wire.MediaHW*). An empty string is none.
func HWAccelKnown(s string) bool {
	switch s {
	case "", wire.MediaHWAuto, wire.MediaHWVAAPI, wire.MediaHWQSV, wire.MediaHWNVENC, wire.MediaHWNone:
		return true
	}
	return false
}

// contentTypeRe is a type a direct stream may be served as.
var contentTypeRe = regexp.MustCompile(`^(audio|video)/[a-z0-9][a-z0-9.+-]{0,63}$`)

// CheckContentType holds a direct stream's type to audio/* or video/*.
func CheckContentType(ct string) error {
	if !contentTypeRe.MatchString(ct) {
		return fmt.Errorf("content_type %q: a stream is served as audio/* or video/*", clip(ct))
	}
	return nil
}

// IsMediaType reports whether a file's own type is one a direct stream
// serves as it is.
func IsMediaType(ct string) bool {
	ct, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(ct)), ";")
	return contentTypeRe.MatchString(strings.TrimSpace(ct))
}

// MaxStart is the latest `start` a transcode may be asked for (a week).
const MaxStart = 7 * 24 * 3600

// startRe is `start` as the address carries it: seconds, at most six
// decimals.
var startRe = regexp.MustCompile(`^[0-9]{1,7}(\.[0-9]{1,6})?$`)

// ParseStart reads the `start` query parameter of a transcode's address;
// "" is 0.
func ParseStart(raw string) (float64, error) {
	if raw == "" {
		return 0, nil
	}
	if !startRe.MatchString(raw) {
		return 0, fmt.Errorf("start %q: seconds, as 12 or 12.5", clip(raw))
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f > MaxStart {
		return 0, fmt.Errorf("start %q: at most %d seconds", clip(raw), MaxStart)
	}
	return f, nil
}

// FormatWhitelist are the demuxers a user's file may be read with (ffmpeg's
// `-format_whitelist`, through InputGuard: a stream, a probe, a thumbnail):
// containers that hold their media themselves, by ffmpeg's demuxer names
// (`ffmpeg -demuxers`; a name ffmpeg does not have matches nothing). Left out
// on purpose: the list, playlist and manifest readers (hls, dash, concat,
// sdp, imf), which open whatever a file names (input.go), and the
// image-sequence and device readers.
const FormatWhitelist = "mov,matroska,avi,mpegts,mpeg,mpegvideo,flv,ogg,wav,mp3,flac,aac,asf,mxf," +
	"h264,hevc,m4v,dv,ivf,nut,wtv,rm,gxf,aiff,ac3,eac3,dts,truehd,amr,au,caf,w64,tta,wv,ape,mpc,mpc8," +
	"dsf,iff,vc1,obu,av1,yuv4mpegpipe"

// ProtocolWhitelist is the only protocol a stream's or a probe's input is
// read over: filex's own loopback address.
const ProtocolWhitelist = "http,tcp"

func clip(s string) string {
	if len(s) > 40 {
		return s[:40] + "…"
	}
	return s
}
