package mediacmd

import (
	"strings"
	"testing"
)

// The options a player app writes for the usual cases pass: software H.264,
// VA-API and QSV with their own scalers, a hardware graph that falls back to
// software decode, audio only, and the muxer's timing.
func TestCheckArgs_APlayersUsualOptionsPass(t *testing.T) {
	cases := [][]string{
		{"-map", "0:v:0", "-map", "0:a:0?", "-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p", "-c:a", "aac", "-b:a", "160k", "-ac", "2"},
		{"-c:v", "h264_vaapi", "-vf", "format=nv12|vaapi,hwupload,scale_vaapi=w=1920:h=-2", "-qp", "24", "-c:a", "copy"},
		{"-c:v", "h264_qsv", "-global_quality", "25", "-vf", "scale_qsv=w=1280:h=-2:format=nv12", "-look_ahead", "0", "-an"},
		{"-c:v", "hevc_nvenc", "-preset", "p4", "-cq", "28", "-vf", "scale_cuda=1920:-2"},
		{"-vn", "-c:a", "libopus", "-b:a", "128k", "-ar", "48000"},
		{"-c:v", "libx264", "-g", "48", "-keyint_min", "48", "-sc_threshold", "0", "-frag_duration", "2000000", "-max_muxing_queue_size", "1024"},
		{"-c:v:0", "libx264", "-b:v:0", "4M", "-maxrate", "6M", "-bufsize", "8M", "-t", "30", "-sn", "-dn"},
		{},
	}
	for _, args := range cases {
		if err := CheckArgs(args); err != nil {
			t.Errorf("%q refused: %v", args, err)
		}
	}
}

// What would let an app write a file, read another, open a socket or undo
// the container filex writes is refused, each with a sentence that names it.
func TestCheckArgs_RefusesWhatReachesOutsideTheStream(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"out.mkv"}, "not an option"},
		{[]string{"-c:v", "libx264", "copy.mp4"}, "not an option"},
		{[]string{"-i", "x"}, "not one a stream may set"},
		{[]string{"-f", "matroska"}, "not one a stream may set"},
		{[]string{"-movflags", "faststart"}, "not one a stream may set"},
		{[]string{"-ss", "10"}, "not one a stream may set"},
		{[]string{"-y"}, "not one a stream may set"},
		{[]string{"-report"}, "not one a stream may set"},
		{[]string{"-vstats_file", "v"}, "not one a stream may set"},
		{[]string{"-passlogfile", "p"}, "not one a stream may set"},
		{[]string{"-progress", "tcp:x"}, "not one a stream may set"},
		{[]string{"-x264-params", "stats=s"}, "not one a stream may set"},
		{[]string{"-hwaccel", "vaapi"}, "not one a stream may set"},
		{[]string{"-init_hw_device", "vaapi=va:x"}, "not one a stream may set"},
		{[]string{"-vaapi_device", "x"}, "not one a stream may set"},
		{[]string{"-protocol_whitelist", "file"}, "not one a stream may set"},
		{[]string{"-filter_complex", "nullsrc"}, "not one a stream may set"},
		{[]string{"-dump_attachment:t", "x"}, "not one a stream may set"},
		{[]string{"-vf", "movie=x[a];[in][a]overlay"}, "movie filter"},
		{[]string{"-vf", "scale=640:-2,zmq"}, "zmq filter"},
		{[]string{"-af", "azmq=bind_address=tcp\\://0:5555"}, "path separators"},
		{[]string{"-af", "[0:a]ladspa=f=x"}, "ladspa filter"},
		{[]string{"-vf", "sendcmd=c=x,scale=1:1"}, "sendcmd filter"},
		{[]string{"-filter:v", "null;[x] frei0r=distort0r"}, "frei0r filter"},
		{[]string{"-vf", "drawtext=textfile=/etc/passwd"}, "path separators"},
		{[]string{"-vf", "subtitles=..x"}, "path separators"},
		{[]string{"-metadata", "title=x"}, "not one a stream may set"},
		{[]string{"-c:v", "@list"}, "file list"},
		{[]string{"-c:v"}, "needs a value"},
		{[]string{"-c:v", ""}, "empty value"},
		{[]string{"-c:v", strings.Repeat("a", 1025)}, "longer than"},
		{[]string{"-c:v:x/y", "libx264"}, "stream specifier"},
		{[]string{"-"}, "not an option"},
	}
	for _, c := range cases {
		err := CheckArgs(c.args)
		if err == nil {
			t.Errorf("%q passed", c.args)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want it to say %q", c.args, err, c.want)
		}
	}
	long := make([]string, MaxArgs+2)
	for i := range long {
		long[i] = "-an"
	}
	if err := CheckArgs(long); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Errorf("%d arguments: %v", len(long), err)
	}
}

// A filter is found wherever a graph may name one: first, after a comma or
// a semicolon, after one or more pad labels, in any case.
func TestCheckArgs_FindsAFilterWhereverAGraphNamesIt(t *testing.T) {
	for _, g := range []string{"zmq", "scale=1:1,zmq", "null;zmq", "[in]zmq", "[a][b] zmq", "scale=1:1, ZMQ", "null;[x]  [y]Movie=f"} {
		if err := CheckArgs([]string{"-vf", g}); err == nil {
			t.Errorf("graph %q passed", g)
		}
	}
	for _, g := range []string{"scale=1280:-2", "zscale=t=linear,tonemap=hable,zscale=t=bt709,format=yuv420p", "[0:v]scale=640:-2[v]"} {
		if err := CheckArgs([]string{"-vf", g}); err != nil {
			t.Errorf("graph %q refused: %v", g, err)
		}
	}
}

func TestParseStart_SecondsOnly(t *testing.T) {
	for raw, want := range map[string]float64{"": 0, "0": 0, "12": 12, "12.5": 12.5, "1830.123456": 1830.123456, "604800": 604800} {
		got, err := ParseStart(raw)
		if err != nil || got != want {
			t.Errorf("%q: %v %v, want %v", raw, got, err, want)
		}
	}
	for _, raw := range []string{"-1", "1e3", "NaN", "Inf", "0x10", "12.", ".5", "1.1234567", "604801", "12345678", "1,5", " 1", "1 "} {
		if _, err := ParseStart(raw); err == nil {
			t.Errorf("%q accepted", raw)
		}
	}
}

func TestContentTypes(t *testing.T) {
	for _, ct := range []string{"video/mp4", "video/webm", "audio/mpeg", "audio/ogg", "video/x-matroska", "audio/x-flac"} {
		if err := CheckContentType(ct); err != nil {
			t.Errorf("%q refused: %v", ct, err)
		}
	}
	for _, ct := range []string{"", "text/html", "image/svg+xml", "application/octet-stream", "video/mp4; codecs=avc1", "video/", "Video/MP4", "video/mp4\r\nX: y"} {
		if err := CheckContentType(ct); err == nil {
			t.Errorf("%q accepted", ct)
		}
	}
	if !IsMediaType("video/mp4; charset=binary") || IsMediaType("text/plain") || IsMediaType("") {
		t.Error("IsMediaType reads the type before its parameters")
	}
}

func TestHWAccelKnown(t *testing.T) {
	for _, k := range []string{"", "auto", "vaapi", "qsv", "nvenc", "none"} {
		if !HWAccelKnown(k) {
			t.Errorf("%q unknown", k)
		}
	}
	for _, k := range []string{"cuda", "/dev/dri/renderD128", "VAAPI", "vulkan"} {
		if HWAccelKnown(k) {
			t.Errorf("%q known", k)
		}
	}
}
