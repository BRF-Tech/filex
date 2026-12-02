package mediacmd

import (
	"fmt"
	"regexp"
	"strings"
)

// ── engine_run's ffmpeg: the command line, read option by option ────────
//
// engine_run hands ffmpeg the app's own command line, so the rule is about
// its SHAPE, not a list of bad words. Up to 0.62 it was a list of protocol
// prefixes (`tcp:`, `http:`, …) looked for at the start of an argument and
// after an `=`, and ffmpeg has more protocols than any such list (`tee:`,
// `tls:`, `async:`, `cache:`, `crypto:`, `gopher:`, `srt:`, `rtmps:`,
// `icecast:`, …), finds one after a `|` or a `]` too, and needs no `//`.
// CheckCommand reads the line the way ffmpeg's option parser does:
//
//   - an argument starting with `-` is an option; it takes the next argument
//     as its value unless it is one of the options that take none
//     (commandFlags, and `-no<flag>`);
//   - an option is one of a closed list (command_options.go): ffmpeg's own
//     options that open nothing, the few whose value is a file, and the
//     codec and format options whose value cannot name a file or an
//     address. Any other option is refused, and so, by name, are the ones
//     that open an address or a file of their own, apply a file of options
//     (the presets), or loosen what an input may read
//     (commandDeniedOptions);
//   - any other argument is an OUTPUT file, and must be a bare name in the
//     run directory: letters, digits, `.`, `_`, `-`, `%` (an image sequence's
//     number) - no `:` and no `,`, so no protocol;
//   - `-i` names an INPUT, held to the same bare name, except right after
//     `-f lavfi`, where it is a filter graph; so is a file option's value
//     (`-attach`, `-passlogfile`, libx265's `-x265-stats`);
//   - `-f` names a format from commandFormats (files ffmpeg reads and writes
//     itself: no tee, segment, hls, dash, rtp, rtsp, fifo, whip, devices);
//   - every filter graph (-vf, -af, -filter[:spec], -filter_complex, -lavfi,
//     lavfi's -graph and a lavfi input) is decoded the way ffmpeg decodes it
//     and may not name a filter of commandDeniedFilters (graph.go);
//   - no other value may start with a protocol, whatever option it belongs
//     to: `name:`, and `subfile,` (the one protocol ffmpeg finds before a
//     comma, `subfile,,start,0,end,0,,:<address>`); an encoder's own list
//     (commandListOption) may start with a word and a colon but names no
//     drive after `=`, `:` or `,` (`stats=D:x.log`: on Windows, drive D's
//     current directory); and no argument names a playlist (.m3u8, .m3u,
//     .mpd) or a chunk list (.chk), whose formats write and read further
//     files.
//
// The host then reads every input through the file protocol and a list of
// formats that hold their media themselves (GuardCommandInputs,
// CommandFormatWhitelist).

// commandFlags are the ffmpeg options that take no value: ffmpeg 8.0's
// boolean and argument-less options (fftools/ffmpeg_opt.c, opt_common.h).
// Every other option takes one - ffmpeg's codec, format and filter options
// (AVOptions) all do - and a boolean may be written `-no<name>`.
var commandFlags = map[string]bool{
	"y": true, "n": true, "ignore_unknown": true, "copy_unknown": true, "recast_media": true,
	"accurate_seek": true, "benchmark": true, "benchmark_all": true, "stdin": true, "dump": true,
	"hex": true, "re": true, "copyts": true, "start_at_zero": true, "shortest": true, "bitexact": true,
	"xerror": true, "copyinkf": true, "print_graphs": true, "auto_conversion_filters": true,
	"stats": true, "debug_ts": true, "find_stream_info": true, "display_hflip": true,
	"display_vflip": true, "vn": true, "vstats": true, "force_fps": true, "hwaccels": true,
	"autorotate": true, "autoscale": true, "fix_sub_duration_heartbeat": true, "an": true, "sn": true,
	"fix_sub_duration": true, "dn": true, "qphist": true,
	"L": true, "h": true, "?": true, "help": true, "-help": true, "version": true, "buildconf": true,
	"formats": true, "muxers": true, "demuxers": true, "devices": true, "codecs": true, "decoders": true,
	"encoders": true, "bsfs": true, "protocols": true, "filters": true, "pix_fmts": true, "layouts": true,
	"sample_fmts": true, "dispositions": true, "colors": true, "report": true, "hide_banner": true,
}

// commandDeniedOptions are refused by name, with the reason: they write to
// or read from an address of their own (progress, sdp_file, the stats
// files, the graph printout, an attachment named by the input's own
// metadata), read a graph from a file, apply a file of options (the presets:
// -fpre, -vpre, -apre, -spre, -pre read `key=value` lines from the run
// directory and set them as codec and format options, unread by this
// rule), or loosen what an input may read (the protocol and format lists
// the host writes, concat's safe mode, mov's external references, the
// playlist readers' extension list, IMF's asset maps). An option on no list
// at all is refused too (commandOptionKind).
var commandDeniedOptions = map[string]bool{
	"progress": true, "sdp_file": true, "stats_enc_pre": true, "stats_enc_post": true, "stats_mux_pre": true,
	"print_graphs_file": true, "dump_attachment": true, "vstats": true, "vstats_file": true, "report": true,
	"filter_script": true, "filter_complex_script": true, "graph_file": true,
	"fpre": true, "vpre": true, "apre": true, "spre": true, "pre": true,
	"protocol_whitelist": true, "protocol_blacklist": true, "format_whitelist": true, "codec_whitelist": true,
	"safe": true, "enable_drefs": true, "use_absolute_path": true, "allowed_extensions": true,
	"allowed_segment_extensions": true, "extension_picky": true, "assetmaps": true,
}

// commandGraphOptions are the options whose value is a filter graph.
var commandGraphOptions = map[string]bool{
	"vf": true, "af": true, "filter": true, "filter_complex": true, "lavfi": true, "graph": true,
}

// commandFormats are the formats an engine_run's -f may name: files ffmpeg
// reads or writes whole, by itself. lavfi is an input of filters, judged as
// a graph.
var commandFormats = map[string]bool{
	"mp4": true, "mov": true, "ipod": true, "ismv": true, "3gp": true, "3g2": true, "f4v": true,
	"matroska": true, "webm": true, "avi": true, "mpegts": true, "mpeg": true, "vob": true, "dvd": true,
	"svcd": true, "vcd": true, "mpeg1video": true, "mpeg2video": true, "flv": true, "nut": true, "mxf": true,
	"mxf_d10": true, "mxf_opatom": true, "asf": true, "wtv": true, "gxf": true, "rm": true, "swf": true,
	"ogg": true, "oga": true, "ogv": true, "opus": true, "spx": true,
	"wav": true, "w64": true, "aiff": true, "caf": true, "au": true, "mp3": true, "mp2": true, "flac": true,
	"adts": true, "aac": true, "ac3": true, "eac3": true, "dts": true, "truehd": true, "mlp": true,
	"amr": true, "tta": true, "wv": true, "ape": true, "mpc": true, "gsm": true, "ilbc": true,
	"g722": true, "g723_1": true, "g726": true, "g726le": true, "alaw": true, "mulaw": true,
	"s8": true, "u8": true, "s16le": true, "s16be": true, "u16le": true, "u16be": true, "s24le": true,
	"s24be": true, "u24le": true, "u24be": true, "s32le": true, "s32be": true, "u32le": true, "u32be": true,
	"f32le": true, "f32be": true, "f64le": true, "f64be": true,
	"gif": true, "apng": true, "webp": true, "avif": true, "ico": true, "image2": true, "image2pipe": true,
	"mjpeg": true, "rawvideo": true, "yuv4mpegpipe": true,
	"h264": true, "hevc": true, "vvc": true, "m4v": true, "obu": true, "ivf": true, "dirac": true, "dnxhd": true,
	"srt": true, "webvtt": true, "ass": true, "microdvd": true, "subviewer": true, "lrc": true, "ttml": true, "sup": true,
	"ffmetadata": true, "null": true, "md5": true, "framemd5": true, "hash": true, "framehash": true,
	"crc": true, "framecrc": true, "streamhash": true,
	"lavfi": true,
}

// commandSpecRe is a stream specifier after an option's name.
var commandSpecRe = regexp.MustCompile(`^[A-Za-z0-9_]+(:[A-Za-z0-9_#=.+-]*)*$`)

// bareFileRe is an input or output file name in the run directory.
var bareFileRe = regexp.MustCompile(`^[A-Za-z0-9._%-]+$`)

// protocolRe is a token that starts with a protocol, as ffmpeg finds one
// (libavformat/avio.c url_find_protocol, 8.0 and master: letters, digits,
// `+`, `-`, `.`, then `:`; a letter and a colon, a drive, is a file on
// Windows but not in the run directory), or with `subfile,`: the one name
// url_find_protocol takes before a comma (`subfile,,start,0,end,0,,:<url>`,
// subfile around another address; url_alloc_for_protocol refuses options
// after a comma for every other protocol). A flag list such as
// `-fflags +genpts,+igndts` or `-disposition default,forced` is not one.
var protocolRe = regexp.MustCompile(`^\s*([A-Za-z][A-Za-z0-9+.-]*:|(?i:subfile),)`)

// listDriveRe is a drive in an encoder's own list: a letter and a colon at
// its start or after `=`, `:` or `,` (`-x264-params stats=D:x.log`). The
// encoder opens such a value as a file, and Windows reads `D:x.log` in
// drive D's current directory.
var listDriveRe = regexp.MustCompile(`(^|[=:,])\s*[A-Za-z]:`)

// playlistRe names a playlist or chunk list: their formats write and read
// further files.
var playlistRe = regexp.MustCompile(`(?i)\.(m3u8|m3u|mpd|chk)\s*$`)

// commandListOption takes values that may start with a word and a colon
// and are not an address: an expression (force_key_frames `expr:…`), an
// encoder's own `key=value:…` list (whose values may name a file in the run
// directory: x264's `stats=`, x265's `csv=`), a hardware device (`qsv:hw`).
// Their values are held to listDriveRe instead of protocolRe.
func commandListOption(base string) bool {
	switch base {
	case "force_key_frames", "x264opts", "init_hw_device":
		return true
	}
	return strings.HasSuffix(base, "-params")
}

// optionKind is what an option's value is.
type optionKind int

const (
	kindUnknown optionKind = iota
	kindText               // opens nothing: a codec, a number, an expression, text
	kindFile               // a file in the run directory
	kindInput              // -i
	kindFormat             // -f
	kindGraph              // a filter graph
)

// commandOptionKind places an option on the closed list
// (command_options.go), kindUnknown when it is on none.
func commandOptionKind(base string) optionKind {
	switch {
	case base == "i":
		return kindInput
	case base == "f":
		return kindFormat
	case commandGraphOptions[base]:
		return kindGraph
	case commandFileOptions[base]:
		return kindFile
	case commandMainOptions[base], commandStringOptions[base], commandTypedOptions[base], commandHardwareOptions[base]:
		return kindText
	}
	return kindUnknown
}

// optionBase splits `-c:v:0` into `c` and whether a stream specifier
// follows, and answers whether the option takes no value.
func optionBase(a string) (base string, flag bool) {
	base, _, _ = strings.Cut(a[1:], ":")
	if commandFlags[base] {
		return base, true
	}
	if strings.HasPrefix(base, "no") && commandFlags[base[2:]] {
		return base, true
	}
	return base, false
}

// CheckCommand holds engine_run's ffmpeg command line to the rule above.
// The error is a sentence for the app's author.
func CheckCommand(args []string) error {
	lavfi := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if playlistRe.MatchString(a) {
			return fmt.Errorf("%q names a playlist or a chunk list, whose formats read and write further files: not available to an app", clip(a))
		}
		if !strings.HasPrefix(a, "-") || len(a) < 2 {
			// An output file. A `-f lavfi` before it was an output's format,
			// not the next input's: the input after it is a file again.
			lavfi = false
			if !bareFileRe.MatchString(a) {
				return fmt.Errorf("output %q is not a bare file name in the run directory (letters, digits, '.', '_', '-', '%%')", clip(a))
			}
			continue
		}
		base, flag := optionBase(a)
		if _, spec, ok := strings.Cut(a[1:], ":"); ok && !commandSpecRe.MatchString(base+":"+spec) {
			return fmt.Errorf("option %q: %q is not a stream specifier", clip(a), clip(spec))
		}
		if commandDeniedOptions[base] {
			return fmt.Errorf("option %q is not available to an app (it opens an address or a file of its own, applies a file of options, or loosens what an input may read)", clip(a))
		}
		if flag {
			continue
		}
		kind := commandOptionKind(base)
		if kind == kindUnknown {
			return fmt.Errorf("option %q is not one engine_run passes to ffmpeg: an app may use ffmpeg's own options and the codec and format options whose value cannot name a file or an address (APP-PLUGINS-API.md, engine_run)", clip(a))
		}
		if i+1 >= len(args) {
			return fmt.Errorf("option %q needs a value", clip(a))
		}
		i++
		v := args[i]
		graph := kind == kindGraph || (kind == kindInput && lavfi)
		if !graph && playlistRe.MatchString(v) {
			return fmt.Errorf("%q names a playlist or a chunk list, whose formats read and write further files: not available to an app", clip(v))
		}
		switch kind {
		case kindGraph:
			if err := checkCommandGraph(v); err != nil {
				return fmt.Errorf("option %q: %w", clip(a), err)
			}
			continue
		case kindInput:
			if lavfi {
				if err := checkCommandGraph(v); err != nil {
					return fmt.Errorf("the lavfi input: %w", err)
				}
			} else if !bareFileRe.MatchString(v) {
				return fmt.Errorf("input %q is not a bare file name in the run directory (letters, digits, '.', '_', '-', '%%')", clip(v))
			}
			lavfi = false
			continue
		case kindFile:
			if !bareFileRe.MatchString(v) {
				return fmt.Errorf("option %q: %q is not a bare file name in the run directory (letters, digits, '.', '_', '-', '%%')", clip(a), clip(v))
			}
			continue
		case kindFormat:
			if !commandFormats[strings.ToLower(v)] {
				return fmt.Errorf("the %s format is not available to an app (formats that read or write further files, networks and devices are not)", clip(v))
			}
			lavfi = strings.EqualFold(v, "lavfi")
		}
		if commandListOption(base) {
			if listDriveRe.MatchString(v) {
				return fmt.Errorf("option %q: %q names a drive; an engine reads and writes only its run directory", clip(a), clip(v))
			}
		} else if protocolRe.MatchString(v) {
			return fmt.Errorf("option %q: %q starts with a protocol; an engine reads and writes only its run directory", clip(a), clip(v))
		}
	}
	return nil
}

// GuardCommandInputs is the command line the host runs: args (already held
// to CheckCommand) with `-protocol_whitelist file -format_whitelist
// <CommandFormatWhitelist>` before every input, so an input is read from
// the run directory and only by a format that holds its media itself.
func GuardCommandInputs(args []string) []string {
	out := make([]string, 0, len(args)+8)
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || len(a) < 2 {
			out = append(out, a)
			continue
		}
		base, flag := optionBase(a)
		if base == "i" {
			out = append(out, "-protocol_whitelist", LocalProtocols, "-format_whitelist", CommandFormatWhitelist)
		}
		out = append(out, a)
		if !flag && i+1 < len(args) {
			i++
			out = append(out, args[i])
		}
	}
	return out
}

// CommandFormatWhitelist are the demuxers an engine_run input may be read
// with: a closed list, like the one a user's file is read with everywhere
// else, and built on it - FormatWhitelist's containers (input.go), then
// what a conversion reads besides (commandOwnInputs). Up to the first 0.63
// candidate it was this ffmpeg's `-demuxers` but the ones known to follow
// references; a newer ffmpeg's new demuxer would have been on it unread.
// By ffmpeg's demuxer names: a name a build does not have matches nothing.
const CommandFormatWhitelist = FormatWhitelist + "," + commandOwnInputs

// commandOwnInputs are what an engine_run input is read as beyond the
// containers, measured on the 0.62.1 image's ffmpeg 8.1.3 against every
// format filex-convert converts: a picture (in.png is png_pipe, in.tga and
// frame-%03d.png are image2, a GIF is gif, an animated PNG apng, a WebP
// webp_pipe), subtitles (srt, webvtt, ass and the other text formats),
// raw audio and video given with -f, ffmetadata (chapters and tags given as
// a file), and lavfi, whose graph CheckCommand reads as a graph. image2
// reads a numbered sequence of files in the run directory, nothing else.
const commandOwnInputs = "image2,image2pipe,png_pipe,jpeg_pipe,bmp_pipe,tiff_pipe,webp_pipe,ppm_pipe," +
	"pgm_pipe,pgmyuv_pipe,pbm_pipe,pam_pipe,pfm_pipe,qoi_pipe,dpx_pipe,exr_pipe,j2k_pipe,jpegls_pipe," +
	"jpegxl_pipe,sgi_pipe,sunrast_pipe,xbm_pipe,xpm_pipe,gem_pipe,hdr_pipe,phm_pipe,pcx_pipe,psd_pipe," +
	"gif,apng,ico,mjpeg,rawvideo," +
	"srt,webvtt,ass,microdvd,subviewer,subviewer1,mpl2,pjs,realtext,sami,stl,vplayer,aqtitle,lrc,sup," +
	"s8,u8,s16le,s16be,u16le,u16be,s24le,s24be,u24le,u24be,s32le,s32be,u32le,u32be,f32le,f32be,f64le,f64be," +
	"alaw,mulaw,gsm,g722,g723_1,g726,g726le,ilbc,mlp,dirac,dnxhd,vvc," +
	"ffmetadata,lavfi"
