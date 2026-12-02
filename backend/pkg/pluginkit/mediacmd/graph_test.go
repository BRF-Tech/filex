package mediacmd

import (
	"reflect"
	"strings"
	"testing"
)

// avGetToken is ffmpeg's av_get_token (libavutil/avstring.c), byte for byte:
// leading whitespace skipped, a backslash takes the next byte, a quote takes
// everything to the next quote, the whitespace after the last quoted or
// escaped byte dropped, and it stops at an unquoted byte of term.
func TestAVGetToken_IsFFmpegs(t *testing.T) {
	cases := []struct {
		in, term string
		tok      string
		stop     int
	}{
		{"scale=1:2", "=,;[", "scale", 5},
		{"''zmq,x", "=,;[", "zmq", 5},
		{"z''mq", "=,;[", "zmq", 5},
		{"mo''vie=f", "=,;[", "movie", 7},
		{"'lv2'=p", "=,;[", "lv2", 5},
		{`z\mq`, "=,;[", "zmq", 4},
		{`\,zmq`, "=,;[", ",zmq", 5},
		{"  zmq  ,", "=,;[", "zmq", 7},
		{"'zm q' ,", "=,;[", "zm q", 7},
		{"'a,b' c", "=,;[", "a,b c", 7},
		{"'unclosed", "=,;[", "unclosed", 9},
		{"x\\", "=,;[", "x\\", 2},
		{"zmq\x00movie", "=,;[", "zmq", 3},
		{"", "=,;[", "", 0},
	}
	for _, c := range cases {
		tok, stop := avGetToken(c.in, 0, c.term)
		if tok != c.tok || stop != c.stop {
			t.Errorf("avGetToken(%q) = %q, %d; want %q, %d", c.in, tok, stop, c.tok, c.stop)
		}
	}
}

// A graph's filters are the names ffmpeg looks up: quotes and escapes taken
// out, pads before and after, an @instance taken off, the sws_flags prefix
// skipped up to its `;`.
func TestParseGraph_TheNamesFFmpegLooksUp(t *testing.T) {
	cases := map[string][]string{
		"scale=1280:-2":                        {"scale"},
		"''zmq":                                {"zmq"},
		"null,z''mq":                           {"null", "zmq"},
		"mo''vie=f.mp4[a];[in][a]overlay":      {"movie", "overlay"},
		"'lv2'=p=x":                            {"lv2"},
		"zmq@ctl":                              {"zmq"},
		"[in] [x]zmq[out]":                     {"zmq"},
		"sws_flags=bicubic;zmq":                {"zmq"},
		"sws_flags=a'b;zmq'":                   {"zmq"},
		"scale=-2:'min(ih,720)':flags=lanczos": {"scale"},
		"fps=12,scale=-2:'min(ih,480)',split[a][b];[a]palettegen[p];[b][p]paletteuse": {"fps", "scale", "split", "palettegen", "paletteuse"},
		`null,\movie=x`:              {"null", "movie"},
		"format=nv12|vaapi,hwupload": {"format", "hwupload"},
	}
	for g, want := range cases {
		got, err := parseGraph(g)
		if err != nil {
			t.Errorf("parseGraph(%q): %v", g, err)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("parseGraph(%q) = %q, want %q", g, got, want)
		}
	}
	// What ffmpeg's parser refuses is refused: an empty name, an empty or
	// unclosed pad, trailing garbage, an sws_flags with no `;`.
	for _, g := range []string{"", ",zmq", "[]zmq", "[a zmq", "null[a] zmq", "sws_flags=bicubic", "@x", "null,,zmq"} {
		if names, err := parseGraph(g); err == nil {
			t.Errorf("parseGraph(%q) = %q, want an error", g, names)
		}
	}
}

// ⚠ Task #388: a quote or a backslash hid a filter from the rule (it read
// the raw text). Every spelling ffmpeg decodes to a refused filter is
// refused, for a stream and for engine_run.
func TestFilterRule_QuotesAndEscapesHideNothing(t *testing.T) {
	for _, g := range []string{
		"''zmq", "z''mq", "'zmq'", "zm''q=bind_address=x", "null,''azmq",
		"mo''vie=f", "'movie'=f", "am''ovie=f", "[a]'lv2'=p=x", "'ladspa'=f=x",
		"null;'frei0r'=x", "s''endcmd=c=x", "'sendcmd'", "zmq@ctl", "[in] zmq@ctl",
		`z\mq`, `\zmq`, `null,mo\vie=f`, "sws_flags=x;zmq", "sws_flags=fast_bilinear;'movie'=f",
	} {
		if err := CheckArgs([]string{"-vf", g}); err == nil {
			t.Errorf("stream: graph %q passed", g)
		}
		if err := CheckCommand([]string{"-i", "in.mp4", "-vf", g, "out.mp4"}); err == nil {
			t.Errorf("engine_run: graph %q passed", g)
		}
	}
}

// A stream's graph names only what a player needs (streamFilters): a filter
// that reads or writes a file, or does anything else, is not on the list.
func TestStreamGraph_IsAClosedList(t *testing.T) {
	for _, g := range []string{
		"drawtext=text=x", "subtitles=x.srt", "metadata=mode=print:file=x", "showinfo",
		"signature=filename=x", "lut3d=file=x", "vidstabdetect", "libplacebo", "select=1",
		"ocr", "arnndn=m=x", "sofalizer=sofa=x", "ametadata=mode=print",
	} {
		err := CheckArgs([]string{"-vf", g})
		if err == nil || !strings.Contains(err.Error(), "not available to an app's stream") {
			t.Errorf("stream graph %q: %v", g, err)
		}
	}
	// What filex-video writes (internal/plan graph), on every kind.
	for _, g := range []string{
		"yadif=deint=interlaced,scale=w=1280:h=720:flags=fast_bilinear,format=yuv420p",
		"yadif=deint=interlaced,fps=30,scale=w=-2:h=720:flags=fast_bilinear,format=yuv420p",
		"format=nv12|vaapi,hwupload,deinterlace_vaapi=auto=1,scale_vaapi=w=1920:h=1080:format=nv12",
		"format=nv12|qsv,hwupload=extra_hw_frames=16,vpp_qsv=deinterlace=1,scale_qsv=w=-2:h=720:format=nv12",
		"format=nv12|cuda,hwupload,yadif_cuda=deint=interlaced,scale_cuda=w=1280:h=720:format=nv12",
	} {
		if err := CheckArgs([]string{"-vf", g}); err != nil {
			t.Errorf("filex-video graph %q refused: %v", g, err)
		}
	}
}

// engine_run's graphs may not name a filter that opens a socket, loads code
// or a model, or reads or writes a file of its own.
func TestCommandGraph_RefusesFilesSocketsAndCode(t *testing.T) {
	for _, f := range []string{
		"zmq", "azmq", "frei0r=x", "ladspa=f=x", "lv2=p=x", "movie=f", "amovie=f", "sendcmd=f=x",
		"asendcmd=f=x", "program_opencl=source=x", "openclsrc=source=x", "libplacebo=custom_shader_path=x",
		"dnn_processing=model=x", "arnndn=m=x", "sr=model=x", "derain=model=x", "whisper=model=x", "ocr",
		"metadata=mode=print:file=x", "ametadata=mode=print:file=x", "signature=filename=x",
		"psnr=stats_file=x", "ssim=stats_file=x", "loudnorm=print_format=json", "vidstabdetect=result=x",
		"vidstabtransform=input=x", "subtitles=x.srt", "ass=x.ass", "drawtext=textfile=x",
		"lut1d=file=x", "lut3d=file=x", "sofalizer=sofa=x", "firequalizer=dumpfile=x", "deshake=filename=x",
		"removelogo=f=x", "curves=psfile=x", "selectivecolor=psfile=x", "cover_rect=cover=x",
		"find_rect=object=x", "cellauto=filename=x", "life=filename=x", "showcqt=fontfile=x", "lensfun",
		"qrencode", "qrencodesrc", "fsync=file=x", "libvmaf=log_path=x", "xpsnr=stats_file=x",
		// ⚠ Second review: the screen (Windows' desktop and window capture,
		// AMF's), a text file read aloud, a weights file.
		"ddagrab", "ddagrab=output_idx=0", "gfxcapture=window_text=x", "amf_capture", "DDAGRAB",
		"flite=textfile=x", "nnedi=weights=x",
	} {
		if err := CheckCommand([]string{"-i", "in.mp4", "-filter_complex", "[0:v]" + f + "[v]", "-map", "[v]", "out.mp4"}); err == nil {
			t.Errorf("engine_run graph with %q passed", f)
		}
	}
}
