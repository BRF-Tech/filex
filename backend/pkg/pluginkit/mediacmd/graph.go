package mediacmd

import (
	"errors"
	"fmt"
	"strings"
)

// ── Filter graphs, read the way ffmpeg reads them ───────────────────────
//
// A filter is judged by the name ffmpeg will look up, not by the text the app
// wrote: ffmpeg decodes a graph with av_get_token (libavutil/avstring.c),
// which drops quotes and backslashes, so `''zmq`, `z''mq`, `mo''vie` and
// `'lv2'` are the filters zmq, zmq, movie and lv2. Up to the first 0.63
// candidates the names were found with a regular expression over the raw
// text, and a quote hid any of them. parseGraph below follows
// avfilter_graph_segment_parse (libavfilter/graphparser.c, ffmpeg 8.0) step
// by step: the `sws_flags=…;` prefix, chains split on `;`, filters on `,`,
// `[label]` pads before and after a filter (their names decoded too), the
// name up to an unquoted `=`, `,`, `;` or `[`, an `@instance` suffix, the
// options up to an unquoted `[`, `]`, `,` or `;`. A graph it cannot read is
// one ffmpeg cannot read either, and is refused.

// graphWS are av_get_token's and the graph parser's whitespace.
const graphWS = " \n\t\r"

// avGetToken is av_get_token: from s[i], skip whitespace, then read up to an
// unquoted, unescaped byte of term - a backslash takes the next byte as it
// is, a single quote takes everything up to the next one - and drop the
// whitespace after the last quoted or escaped byte. It answers the token and
// where the reading stopped. A NUL ends the string, as in C.
func avGetToken(s string, i int, term string) (string, int) {
	if j := strings.IndexByte(s, 0); j >= 0 {
		s = s[:j]
	}
	for i < len(s) && strings.IndexByte(graphWS, s[i]) >= 0 {
		i++
	}
	var out []byte
	end := 0
	for i < len(s) && strings.IndexByte(term, s[i]) < 0 {
		c := s[i]
		i++
		switch {
		case c == '\\' && i < len(s):
			out = append(out, s[i])
			i++
			end = len(out)
		case c == '\'':
			for i < len(s) && s[i] != '\'' {
				out = append(out, s[i])
				i++
			}
			if i < len(s) {
				i++
				end = len(out)
			}
		default:
			out = append(out, c)
		}
	}
	for len(out) > end && strings.IndexByte(graphWS, out[len(out)-1]) >= 0 {
		out = out[:len(out)-1]
	}
	return string(out), i
}

func skipWS(s string, i int) int {
	for i < len(s) && strings.IndexByte(graphWS, s[i]) >= 0 {
		i++
	}
	return i
}

// errGraph is a graph ffmpeg's parser refuses as well.
var errGraph = errors.New("a filter graph ffmpeg cannot read")

// parseLabels reads `[label]` pads from s[i] (graphparser.c linklabels_parse
// and parse_link_name).
func parseLabels(s string, i int) (int, error) {
	for i < len(s) && s[i] == '[' {
		name, j := avGetToken(s, i+1, "]")
		if name == "" || j >= len(s) || s[j] != ']' {
			return i, errGraph
		}
		i = skipWS(s, j+1)
	}
	return i, nil
}

// parseGraph answers the names of the filters a graph names, as ffmpeg looks
// them up (the @instance suffix taken off).
func parseGraph(g string) ([]string, error) {
	if j := strings.IndexByte(g, 0); j >= 0 {
		g = g[:j]
	}
	i := skipWS(g, 0)
	// parse_sws_flags: everything up to the first `;`, wherever it is.
	if strings.HasPrefix(g[i:], "sws_flags=") {
		k := strings.IndexByte(g[i:], ';')
		if k < 0 {
			return nil, errGraph
		}
		i += k + 1
	}
	i = skipWS(g, i)
	var names []string
	for i < len(g) {
		// chain_parse
		for i < len(g) {
			// filter_parse
			var err error
			if i, err = parseLabels(g, i); err != nil {
				return nil, err
			}
			var name string
			name, i = avGetToken(g, i, "=,;[")
			if at := strings.IndexByte(name, '@'); at >= 0 {
				name = name[:at]
			}
			if name == "" {
				return nil, errGraph
			}
			names = append(names, name)
			if i < len(g) && g[i] == '=' {
				_, i = avGetToken(g, i+1, "[],;")
			}
			if i, err = parseLabels(g, i); err != nil {
				return nil, err
			}
			i = skipWS(g, i)
			if i >= len(g) {
				break
			}
			chr := g[i]
			if chr != ',' && chr != ';' {
				return nil, errGraph
			}
			i = skipWS(g, i+1)
			if chr == ';' {
				break
			}
		}
		i = skipWS(g, i)
	}
	if len(names) == 0 {
		return nil, errGraph
	}
	return names, nil
}

// streamFilters are the filters a stream's -vf / -af may name (CheckArgs):
// what a player needs to make a picture and a sound every browser plays -
// deinterlace, drop frames, scale on the processor or the graphics card,
// convert the pixel format, tone-map HDR, turn the picture, resample and mix
// down the sound. A closed list: a filter that is not on it is refused,
// whatever it does, so a filter a newer ffmpeg adds is not let in unread.
var streamFilters = map[string]bool{
	"null": true, "anull": true, "copy": true, "acopy": true,
	"scale": true, "scale_vaapi": true, "scale_qsv": true, "scale_cuda": true, "scale_npp": true,
	"vpp_qsv": true, "hwupload": true, "hwupload_cuda": true, "hwdownload": true, "hwmap": true,
	"format": true, "aformat": true,
	"yadif": true, "yadif_cuda": true, "bwdif": true, "bwdif_cuda": true, "bwdif_vulkan": true,
	"deinterlace_vaapi": true, "deinterlace_qsv": true,
	"fps": true, "setsar": true, "setdar": true, "setparams": true, "setpts": true, "asetpts": true,
	"zscale": true, "tonemap": true, "tonemap_vaapi": true,
	"transpose": true, "transpose_vaapi": true, "hflip": true, "vflip": true, "crop": true, "pad": true,
	"aresample": true, "pan": true, "volume": true,
}

// commandDeniedFilters are the filters engine_run's ffmpeg may not name
// (CheckCommand): they open a network socket (zmq, azmq), load code or a
// model (frei0r, ladspa, lv2, OpenCL programs, libplacebo shaders, the dnn
// filters, arnndn, sr, derain, asr, whisper, ocr), read another input or a
// command file (movie, amovie, sendcmd, asendcmd), or read or write a file
// of their own - several through ffmpeg's protocols, so a "file" there is
// any address (metadata, ametadata, signature, the stats and log files of
// psnr, ssim, xpsnr, vmafmotion, libvmaf and loudnorm, vidstab's transforms,
// subtitles, ass, drawtext, lut1d, lut3d, sofalizer, fsync, firequalizer's
// dump, deshake's, removelogo's, the Photoshop curve files, cover_rect,
// find_rect, cellauto's and life's patterns, showcqt's fonts, lensfun,
// qrencode, flite's text file, nnedi's weights), or read the screen: the
// desktop and window capture sources of Windows builds (ddagrab, ffmpeg 8's
// gfxcapture) and AMF's (amf_capture) - an engine runs as the server, and
// on a Windows host that is the desktop of whoever is signed in. The other
// sources ffmpeg 8.1 has generate what they draw (testsrc, color, sine,
// anullsrc, …). engine_run's graphs may name any other filter: a
// conversion app needs far more than a player (showwavespic, palettegen,
// …).
var commandDeniedFilters = map[string]bool{
	"zmq": true, "azmq": true,
	"frei0r": true, "frei0r_src": true, "ladspa": true, "lv2": true,
	"movie": true, "amovie": true, "sendcmd": true, "asendcmd": true,
	"program_opencl": true, "openclsrc": true, "libplacebo": true,
	"dnn_processing": true, "dnn_detect": true, "dnn_classify": true, "sr": true, "derain": true,
	"arnndn": true, "asr": true, "whisper": true, "ocr": true,
	"metadata": true, "ametadata": true, "signature": true,
	"psnr": true, "ssim": true, "ssim360": true, "xpsnr": true, "vmafmotion": true, "libvmaf": true, "loudnorm": true,
	"vidstabdetect": true, "vidstabtransform": true,
	"subtitles": true, "ass": true, "drawtext": true,
	"lut1d": true, "lut3d": true, "sofalizer": true, "fsync": true, "firequalizer": true,
	"deshake": true, "removelogo": true, "curves": true, "selectivecolor": true,
	"cover_rect": true, "find_rect": true, "cellauto": true, "life": true, "showcqt": true,
	"lensfun": true, "qrencode": true, "qrencodesrc": true, "flite": true, "nnedi": true,
	"ddagrab": true, "gfxcapture": true, "amf_capture": true,
}

// checkStreamGraph holds a stream's graph to streamFilters.
func checkStreamGraph(g string) error {
	names, err := parseGraph(g)
	if err != nil {
		return err
	}
	for _, n := range names {
		if !streamFilters[n] {
			return fmt.Errorf("the %s filter is not available to an app's stream (docs: What a transcode may say)", clip(n))
		}
	}
	return nil
}

// checkCommandGraph holds an engine_run graph to commandDeniedFilters.
func checkCommandGraph(g string) error {
	names, err := parseGraph(g)
	if err != nil {
		return err
	}
	for _, n := range names {
		if commandDeniedFilters[strings.ToLower(n)] {
			return fmt.Errorf("the %s filter is not available to an app (it opens a socket, loads code or reads or writes a file of its own)", clip(n))
		}
	}
	return nil
}
