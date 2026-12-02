package mediacmd

import (
	"context"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

// ⚠ Task #388: engine_run's ffmpeg rule was a list of protocol prefixes, and
// ffmpeg has more protocols than the list, finds them after `|` and `]`,
// writes to a playlist's or a tee's further files, and reports progress to
// any address. Every line below passed up to 0.62.1; each is refused now,
// by the shape of the command line rather than by a word.
func TestCheckCommand_NoAddressNoFurtherFile(t *testing.T) {
	cases := map[string][]string{
		"an input that is an address":             {"-i", "tls:example.org:443", "out.mp4"},
		"an async input":                          {"-i", "async:in.mp4", "out.mp4"},
		"a cache input":                           {"-i", "cache:in.mp4", "out.mp4"},
		"a gopher input":                          {"-i", "gopher:example.org", "out.mp4"},
		"an srt input":                            {"-i", "srt:example.org:9000", "out.mp4"},
		"a subfile input":                         {"-i", "subfile,,start,0,end,0,,:in.mp4", "out.mp4"},
		"an output that is an address":            {"-i", "in.mp4", "icecast:example.org", "out.mp4"},
		"a tee output":                            {"-i", "in.mp4", "tee:a.mp4|b.mp4"},
		"a tee muxer":                             {"-i", "in.mp4", "-f", "tee", "a.mp4"},
		"a segment muxer":                         {"-i", "in.mp4", "-f", "segment", "seg%03d.ts"},
		"a stream_segment muxer":                  {"-i", "in.mp4", "-f", "stream_segment", "seg%03d.ts"},
		"an hls muxer":                            {"-i", "in.mp4", "-f", "hls", "out.ts"},
		"a dash muxer":                            {"-i", "in.mp4", "-f", "dash", "out.mp4"},
		"an rtp muxer":                            {"-i", "in.mp4", "-f", "rtp", "out.rtp"},
		"an rtp_mpegts muxer":                     {"-i", "in.mp4", "-f", "rtp_mpegts", "out.ts"},
		"an rtsp muxer":                           {"-i", "in.mp4", "-f", "rtsp", "out.mp4"},
		"a fifo muxer":                            {"-i", "in.mp4", "-f", "fifo", "out.mp4"},
		"a whip muxer":                            {"-i", "in.mp4", "-f", "whip", "out.mp4"},
		"a concat input":                          {"-f", "concat", "-i", "list.txt", "out.mp4"},
		"a script input":                          {"-f", "vapoursynth", "-i", "in.vpy", "out.mp4"},
		"a device input":                          {"-f", "v4l2", "-i", "video0", "out.mp4"},
		"a playlist output":                       {"-i", "in.mp4", "out.m3u8"},
		"a manifest output":                       {"-i", "in.mp4", "out.mpd"},
		"a playlist input":                        {"-i", "in.m3u8", "out.mp4"},
		"progress to an address":                  {"-progress", "tcp:example.org:80", "-i", "in.mp4", "out.mp4"},
		"progress to a file":                      {"-progress", "p.txt", "-i", "in.mp4", "out.mp4"},
		"an sdp file":                             {"-i", "in.mp4", "-sdp_file", "x.sdp", "out.mp4"},
		"an attachment named by the input":        {"-dump_attachment:t", "", "-i", "in.mkv"},
		"stats files":                             {"-i", "in.mp4", "-stats_enc_pre", "s.log", "out.mp4"},
		"a vstats file":                           {"-i", "in.mp4", "-vstats_file", "v.log", "out.mp4"},
		"the graph printout":                      {"-i", "in.mp4", "-print_graphs_file", "g.json", "out.mp4"},
		"concat's safe mode":                      {"-safe", "0", "-i", "in.mp4", "out.mp4"},
		"mov's external references":               {"-enable_drefs", "1", "-i", "in.mov", "out.mp4"},
		"mov's absolute references":               {"-use_absolute_path", "1", "-i", "in.mov", "out.mp4"},
		"the playlist readers' extensions":        {"-allowed_extensions", "ALL", "-i", "in.mp4", "out.mp4"},
		"a format list of the app's":              {"-format_whitelist", "hls", "-i", "in.mp4", "out.mp4"},
		"a protocol list of the app's":            {"-protocol_whitelist", "file", "-i", "in.mp4", "out.mp4"},
		"an attachment from an address":           {"-i", "in.mp4", "-attach", "http:example.org", "out.mkv"},
		"a graph from a file":                     {"-i", "in.mp4", "-filter_complex_script", "g.txt", "out.mp4"},
		"a lavfi graph from a file":               {"-f", "lavfi", "-graph_file", "g.txt", "-i", "x", "out.mp4"},
		"a value that is an address":              {"-i", "in.mp4", "-metadata", "comment=x", "-passlogfile", "ftp:example.org", "out.mp4"},
		"an option that needs a value at the end": {"-i", "in.mp4", "out.mp4", "-c:v"},
		"a stream specifier that is not one":      {"-i", "in.mp4", "-c:v|x", "libx264", "out.mp4"},
	}
	for why, args := range cases {
		if err := CheckCommand(args); err == nil {
			t.Errorf("%s: %q passed", why, args)
		}
	}
}

// ⚠ Task #388, second review: every line below passed the first 0.63
// candidate (26fb4e266). -attach opened what it was given past the input
// guard, and `subfile,…:` is a protocol ffmpeg finds without a `:` after
// the first word; the presets apply a file of options; an option on no
// list (an IFO palette, QSV plugins, image2's protocol options, a device
// listing) went through because only a list of refusals was read; a
// `-f lavfi` before an output made the next file input read as a graph;
// the capture sources were not on the filter list.
func TestCheckCommand_SecondReview(t *testing.T) {
	cases := map[string][]string{
		"an attachment through subfile":        {"-i", "in.mp4", "-attach", "subfile,,start,0,end,0,,:in.mp4", "out.mkv"},
		"an attachment through another prefix": {"-i", "in.mp4", "-attach", "cache,x:in.mp4", "out.mkv"},
		"an attachment that is not a name":     {"-i", "in.mp4", "-attach", "in.mp4|x", "out.mkv"},
		"a pass log through subfile":           {"-i", "in.mp4", "-passlogfile", "subfile,,start,0,end,0,,:x", "out.mp4"},
		"a codec named like a nested protocol": {"-i", "in.mp4", "-c:v", "subfile,,start,0,end,0,,:x", "out.mp4"},
		"metadata named like one":              {"-i", "in.mp4", "-tag:v", "subfile,x", "out.mp4"},
		"a file preset":                        {"-i", "in.mp4", "-fpre", "p.ffpreset", "out.mp4"},
		"a video preset":                       {"-i", "in.mp4", "-vpre", "slow", "out.mp4"},
		"a video preset per stream":            {"-i", "in.mp4", "-vpre:v", "slow", "out.mp4"},
		"an audio preset":                      {"-i", "in.mp4", "-apre", "x", "out.mp4"},
		"a subtitle preset":                    {"-i", "in.mp4", "-spre", "x", "out.mp4"},
		"a preset":                             {"-i", "in.mp4", "-pre", "x", "out.mp4"},
		"an IFO palette":                       {"-ifo_palette", "pal.ifo", "-i", "in.vob", "out.mp4"},
		"QSV plugins":                          {"-i", "in.mp4", "-c:v", "hevc_qsv", "-load_plugins", "x", "out.mp4"},
		"image2's protocol options":            {"-i", "in.mp4", "-protocol_opts", "x=1", "out-%03d.png"},
		"a device listing":                     {"-sources", "pulse"},
		"image2's path metadata":               {"-export_path_metadata", "1", "-i", "in-%03d.png", "out.mp4"},
		"an option no list has":                {"-i", "in.mp4", "-no_such_option", "1", "out.mp4"},
		"a lavfi format before an output":      {"-f", "lavfi", "out.nut", "-i", "tls:example.org:443", "x.mp4"},
		"the desktop (Windows)":                {"-f", "lavfi", "-i", "ddagrab", "out.mp4"},
		"a window (Windows, ffmpeg 8)":         {"-f", "lavfi", "-i", "gfxcapture=window_text=x", "out.mp4"},
		"the desktop through AMF":              {"-f", "lavfi", "-i", "amf_capture", "out.mp4"},
		"the desktop in a complex graph":       {"-filter_complex", "ddagrab[v]", "-map", "[v]", "out.mp4"},
		"speech of a text file":                {"-f", "lavfi", "-i", "flite=textfile=t.txt", "out.wav"},
		"a weights file":                       {"-i", "in.mp4", "-vf", "nnedi=weights=w.bin", "out.mp4"},
	}
	for why, args := range cases {
		if err := CheckCommand(args); err == nil {
			t.Errorf("%s: %q passed", why, args)
		}
	}
}

// What a conversion app writes passes: every command line filex-convert
// (internal/engines ffmpeg) builds, and the usual shapes besides.
func TestCheckCommand_FilexConvertsLinesPass(t *testing.T) {
	const even = "scale=trunc(iw*0.5)*2:trunc(ih*0.5)*2"
	const height = "scale=-2:'min(ih,720)'"
	h := []string{"-hide_banner", "-nostdin", "-y"}
	line := func(parts ...string) []string { return append(append([]string(nil), h...), parts...) }
	for _, args := range [][]string{
		line("-loop", "1", "-framerate", "25", "-i", "in.png", "-t", "10", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-movflags", "+faststart", "-crf", "23", "-preset", "medium", "-an", "-vf", even, "out.mp4"),
		line("-i", "in.gif", "-c:v", "libvpx-vp9", "-b:v", "0", "-row-mt", "1", "-c:a", "libopus", "-crf", "30", "-an", "-vf", even, "out.webm"),
		line("-i", "in.mkv", "-c", "copy", "-movflags", "+faststart", "out.mp4"),
		line("-i", "in.avi", "-c:v", "wmv2", "-pix_fmt", "yuv420p", "-c:a", "wmav2", "-q:v", "5", "-vf", height, "out.wmv"),
		line("-i", "in.mp4", "-vf", "fps=12,scale=-2:'min(ih,480)':flags=lanczos,split[a][b];[a]palettegen[p];[b][p]paletteuse", "-loop", "0", "-an", "out.gif"),
		line("-i", "in.mp4", "-vf", "fps=12,scale=-2:'min(ih,480)':flags=lanczos", "-c:v", "libwebp", "-lossless", "0", "-q:v", "75", "-loop", "0", "-an", "out.webp"),
		line("-i", "in.mp4", "-vf", "fps=12,scale=-2:'min(ih,480)':flags=lanczos", "-f", "apng", "-plays", "0", "-an", "out.apng"),
		line("-i", "in.mp4", "-vf", "fps=0.200000,"+height, "-frames:v", "64", "-q:v", "5", "out-%03d.jpg"),
		line("-ss", "5", "-i", "in.mp4", "-frames:v", "1", "out-%03d.png"),
		line("-i", "in.mp3", "-filter_complex", "[0:a]showwavespic=s=1600x480:colors=0x2563eb:split_channels=1[v]", "-map", "[v]", "-frames:v", "1", "out.png"),
		line("-i", "in.wav", "-filter_complex", "[0:a]showspectrumpic=s=1600x480:legend=1[v]", "-map", "[v]", "-frames:v", "1", "-q:v", "4", "out.jpg"),
		line("-i", "in.flac", "-filter_complex", "[0:a]showwaves=s=1280x720:mode=cline:rate=25:colors=0x2563eb,format=yuv420p[v]", "-map", "[v]", "-map", "0:a", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-crf", "23", "-preset", "medium", "-shortest", "out.mp4"),
		line("-i", "in.mp4", "-vn", "-c:a", "aac", "-b:a", "192k", "-f", "mp4", "out.m4a"),
		line("-i", "in.mp4", "-vn", "-c:a", "libmp3lame", "-b:a", "192k", "out.mp3"),
		line("-i", "in.srt", "out.vtt"),
		line("-i", "in.mov", "-c:v", "mpeg2video", "-pix_fmt", "yuv420p", "-c:a", "mp2", "-q:v", "5", "out.mpg"),
		line("-i", "in.mp4", "-c:v", "libtheora", "-pix_fmt", "yuv420p", "-c:a", "libvorbis", "-q:v", "6", "out.ogv"),
		line("-i", "in.webm", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "libmp3lame", "-crf", "23", "-preset", "medium", "out.avi"),
		line("-i", "in.wav", "-c:a", "libvorbis", "-b:a", "192k", "out.ogg"),
		line("-i", "in.wav", "-c:a", "libopus", "-b:a", "128k", "out.opus"),
		line("-i", "in.mp3", "-c:a", "wmav2", "-b:a", "192k", "out.wma"),
		line("-i", "in.mp3", "-c:a", "ac3", "-b:a", "192k", "out.ac3"),
		line("-i", "in.mp3", "-c:a", "flac", "out.flac"),
		line("-i", "in.mp3", "-c:a", "pcm_s16le", "out.wav"),
		line("-i", "in.mp3", "-c:a", "pcm_s16be", "out.aiff"),
		line("-framerate", "0.200000", "-i", "frame-%03d.png", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-movflags", "+faststart", "-crf", "23", "-preset", "medium", "-r", "25", "-vf", even, "out.mp4"),
		line("-framerate", "0.200000", "-i", "frame-%03d.png", "-vf", height+":flags=lanczos,split[a][b];[a]palettegen[p];[b][p]paletteuse", "-loop", "0", "out.gif"),
		line("-i", "in.ass", "out.srt"),
		{"-i", "in.mp4", "-c:v", "libx264", "-partitions", "i8x8,i4x4", "-bsf:v", "h264_mp4toannexb,dump_extra", "out.ts"},
		{"-init_hw_device", "qsv:hw", "-hwaccel", "qsv", "-i", "in.mp4", "-c:v", "h264_qsv", "-global_quality", "25", "out.mp4"},
		{"-i", "in.mp4", "-c:v", "libx265", "-x265-params", "log-level=error:keyint=60", "-tag:v", "hvc1", "out.mp4"},
		{"-i", "in.mp4", "-c:v", "libx264", "-pass", "1", "-passlogfile", "pass", "-f", "null", "out.null"},
		{"-i", "in.mp4", "-attach", "cover.jpg", "-metadata:s:t", "filename=cover.jpg", "out.mkv"},
		{"-f", "lavfi", "-i", "anullsrc", "-f", "lavfi", "-i", "testsrc2=s=320x240", "-t", "2", "out.mp4"},
		{"-i", "in.mp4", "-c:v", "libx264", "-x264-params", "keyint=60:min-keyint=60", "-force_key_frames", "expr:gte(t,n_forced*2)", "out.mp4"},
		{"-i", "in.mp4", "-map", "0:v:0", "-map", "0:a:0?", "-metadata:s:a:0", "language=eng", "-disposition:a:0", "default", "out.mkv"},
		{"-f", "lavfi", "-i", "color=c=black:s=640x360:d=5", "-f", "lavfi", "-i", "anullsrc", "-shortest", "out.mp4"},
		{"-i", "in.mp4", "-i", "in.srt", "-c:s", "mov_text", "-strict", "-2", "out.mp4"},
		{"-i", "movie.mp4", "-f", "mp4", "zmq.mp4"},
	} {
		if err := CheckCommand(args); err != nil {
			t.Errorf("%q refused: %v", args, err)
		}
	}
}

// The host reads every input through the file protocol and its own format
// list: the guard goes before each -i, and nowhere else.
func TestGuardCommandInputs(t *testing.T) {
	got := GuardCommandInputs([]string{"-y", "-ss", "5", "-i", "a.mp4", "-f", "lavfi", "-i", "anullsrc", "-c:v", "libx264", "-nostats", "out.mp4"})
	g := []string{"-protocol_whitelist", "file", "-format_whitelist", CommandFormatWhitelist}
	want := []string{"-y", "-ss", "5"}
	want = append(append(want, g...), "-i", "a.mp4", "-f", "lavfi")
	want = append(append(want, g...), "-i", "anullsrc", "-c:v", "libx264", "-nostats", "out.mp4")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("GuardCommandInputs:\n got %q\nwant %q", got, want)
	}
}

// ⚠ Second review: the input formats were this ffmpeg's `-demuxers` but
// the ones known to follow references, so a newer ffmpeg's new demuxer was
// on the list unread. CommandFormatWhitelist is a closed list now, built on
// the containers a user's file is read as everywhere else
// (FormatWhitelist), with what a conversion reads besides; every format
// filex-convert's ffmpeg is measured to read its inputs with (the 0.62.1
// image's ffmpeg 8.1.3, one file of each) is on it, and no reader of a
// list of other places or of a device.
func TestCommandFormatWhitelist_ClosedAndBuiltOnTheContainers(t *testing.T) {
	names := map[string]bool{}
	for _, n := range strings.Split(CommandFormatWhitelist, ",") {
		if n == "" || strings.TrimSpace(n) != n {
			t.Fatalf("CommandFormatWhitelist has an empty or padded entry: %q", CommandFormatWhitelist)
		}
		if names[n] {
			t.Errorf("CommandFormatWhitelist names %q twice", n)
		}
		names[n] = true
	}
	for _, n := range strings.Split(FormatWhitelist, ",") {
		if !names[n] {
			t.Errorf("FormatWhitelist's %q is not on CommandFormatWhitelist: one list of containers, not two", n)
		}
	}
	measured := []string{
		"png_pipe", "jpeg_pipe", "bmp_pipe", "tiff_pipe", "ppm_pipe", "image2", "gif", "webp_pipe", "apng",
		"mov", "matroska", "avi", "flv", "asf", "mpeg", "mpegts", "ogg", "mp3", "wav", "flac", "aac", "aiff", "ac3",
		"srt", "webvtt", "ass", "lavfi",
	}
	for _, n := range measured {
		if !names[n] {
			t.Errorf("%q is not on CommandFormatWhitelist: filex-convert reads its inputs with it", n)
		}
	}
	for _, n := range []string{
		"hls", "dash", "concat", "sdp", "imf", "rtp", "rtsp", "sap", "webm_dash_manifest", "avisynth",
		"vapoursynth", "dvdvideo", "tee", "jacosub", "svg_pipe",
		"v4l2", "video4linux2", "alsa", "pulse", "x11grab", "fbdev", "kmsgrab", "oss", "jack", "openal",
		"dshow", "gdigrab", "vfwcap", "avfoundation", "decklink", "android_camera",
	} {
		if names[n] {
			t.Errorf("CommandFormatWhitelist lets an input be read as %q, which opens what the file names or reads a device", n)
		}
	}
}

// Every name is one of ffmpeg's demuxer names: a name ffmpeg does not have
// matches nothing, and the inputs it was meant for are refused.
func TestCommandFormatWhitelist_EveryNameIsADemuxerOfThisFFmpeg(t *testing.T) {
	bin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not in PATH; the list's names are unproven on this machine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "-hide_banner", "-demuxers").Output()
	if err != nil {
		t.Fatalf("ffmpeg -demuxers: %v", err)
	}
	have := parseDemuxerNames(string(out))
	if len(have) < 100 {
		t.Skipf("this ffmpeg lists %d demuxers; a build that small cannot judge the list", len(have))
	}
	for _, n := range strings.Split(commandOwnInputs, ",") {
		if !have[n] {
			t.Errorf("%q is not a demuxer of %s: it matches nothing in -format_whitelist", n, bin)
		}
	}
}

// The option lists: none of them names an option that opens a file or an
// address by its value (those are commandFileOptions, a bare name each) or
// one that is refused by name; and the options filex-convert writes are on
// them.
func TestCommandOptions_TheListsOpenNothing(t *testing.T) {
	opens := []string{
		"attach", "passlogfile", "stats", "x265-stats", "i", "f",
		"progress", "sdp_file", "vstats_file", "dump_attachment", "print_graphs_file", "stats_enc_pre",
		"filter_script", "filter_complex_script", "graph_file", "fpre", "vpre", "apre", "spre", "pre",
		"ifo_palette", "load_plugins", "load_plugin", "protocol_opts", "export_path_metadata",
		"enable_drefs", "use_absolute_path", "protocol_whitelist", "protocol_blacklist", "format_whitelist",
		"codec_whitelist", "cookies", "headers", "http_proxy", "key_file", "cert_file", "ca_file",
		"hls_key_info_file", "segment_list", "sources", "sinks", "dumpgraph", "dump_separator",
		"vf", "af", "filter", "filter_complex", "lavfi", "graph",
	}
	for _, n := range opens {
		if commandMainOptions[n] || commandStringOptions[n] || commandTypedOptions[n] || commandHardwareOptions[n] {
			t.Errorf("%q is on a list of options that open nothing", n)
		}
	}
	for n := range commandDeniedOptions {
		if commandOptionKind(n) != kindUnknown {
			t.Errorf("%q is refused by name and on a list as well", n)
		}
	}
	for _, n := range []string{
		"c", "pix_fmt", "movflags", "crf", "preset", "b", "row-mt", "q", "loop", "lossless", "plays",
		"frames", "ss", "t", "r", "map", "framerate", "metadata", "disposition", "strict", "x264-params",
		"force_key_frames",
	} {
		if commandOptionKind(n) != kindText {
			t.Errorf("%q, which filex-convert writes, is not on the list", n)
		}
	}
}

// ⚠ Task #388, third review. ffmpeg finds a protocol before a comma for one
// name only, `subfile,` (libavformat/avio.c url_find_protocol, 8.0 and
// master), so a flag list with commas is not an address: the second
// review's `name,` rule refused `-disposition default,forced`. An encoder's
// own list names no drive (on Windows `stats=D:x.log` is drive D's current
// directory), and a bitstream filter chain is held to "no protocol" again.
func TestCheckCommand_ThirdReview(t *testing.T) {
	refused := map[string][]string{
		"a stats file on another drive":         {"-i", "in.mp4", "-c:v", "libx264", "-x264-params", "pass=1:stats=D:x.log", "out.mp4"},
		"a drive first in a list":               {"-i", "in.mp4", "-c:v", "libx265", "-x265-params", "D:x", "out.mp4"},
		"a drive after a comma":                 {"-i", "in.mp4", "-c:v", "libx264", "-x264opts", "ref=4,d:x", "out.mp4"},
		"x265's CSV on another drive":           {"-i", "in.mp4", "-c:v", "libx265", "-x265-params", "csv=d:log.csv", "out.mp4"},
		"a hardware device on a drive":          {"-init_hw_device", "qsv=hw:D:x", "-i", "in.mp4", "out.mp4"},
		"a drive as a tag":                      {"-i", "in.mp4", "-tag:v", "D:x", "out.mp4"},
		"subfile in a codec":                    {"-i", "in.mp4", "-c:v", "subfile,,start,0,end,0,,:in.mp4", "out.mp4"},
		"subfile in another case":               {"-i", "in.mp4", "-tag:v", "SUBFILE,x", "out.mp4"},
		"a bitstream filter that is an address": {"-i", "in.mp4", "-bsf:v", "tcp:example.org:1", "out.mp4"},
		"partitions that are an address":        {"-i", "in.mp4", "-c:v", "libx264", "-partitions", "udp:x", "out.mp4"},
	}
	for why, args := range refused {
		if err := CheckCommand(args); err == nil {
			t.Errorf("%s: %q passed", why, args)
		}
	}
	for _, args := range [][]string{
		{"-fflags", "genpts,igndts", "-i", "in.mkv", "-c", "copy", "out.mp4"},
		{"-err_detect", "crccheck,bitstream", "-i", "in.mp4", "-c", "copy", "out.mkv"},
		{"-i", "in.mkv", "-map", "0", "-c", "copy", "-disposition:s:0", "default,forced", "out.mkv"},
		{"-i", "in.mkv", "-map", "0", "-c", "copy", "-disposition:a:1", "default+forced", "out.mkv"},
		{"-i", "in.mp4", "-c:v", "libx264", "-partitions", "p8x8,b8x8", "-bsf:v", "h264_mp4toannexb,dump_extra", "out.ts"},
		{"-i", "in.mp4", "-c:v", "libx264", "-x264-params", "keyint=50:min-keyint=50:scenecut=0:stats=pass.log", "out.mp4"},
		{"-i", "in.mp4", "-c:v", "libx264", "-force_key_frames", "expr:gte(t,n_forced*2)", "out.mp4"},
		{"-init_hw_device", "qsv:hw", "-i", "in.mp4", "out.mp4"},
		{"-i", "in.mp4", "-metadata", "title=A: New Hope, part 1", "-c", "copy", "out.mp4"},
		// filex-video's encoder lines (internal/plan transcode.go
		// videoArgs) as one engine_run line, on every kind it writes.
		{"-i", "in.mkv", "-map", "0:v:0", "-map", "0:a:0?", "-map_chapters", "-1", "-map_metadata", "-1", "-sn", "-dn",
			"-c:v", "libx264", "-preset", "veryfast", "-profile:v", "high", "-crf", "23", "-maxrate", "4500k", "-bufsize", "6000k", "-g", "50",
			"-c:a", "aac", "-b:a", "160k", "-ac", "2", "-ar", "48000", "-max_muxing_queue_size", "1024", "-movflags", "+faststart", "out.mp4"},
		{"-i", "in.mkv", "-c:v", "h264_nvenc", "-preset", "p4", "-profile:v", "high", "-rc", "vbr",
			"-b:v", "3000k", "-maxrate", "4500k", "-bufsize", "6000k", "-g", "50", "-an", "out.mp4"},
		{"-i", "in.mkv", "-c:v", "h264_qsv", "-preset", "veryfast", "-profile:v", "high",
			"-b:v", "3000k", "-maxrate", "4500k", "-bufsize", "6000k", "-g", "50", "-an", "out.mp4"},
		{"-i", "in.mkv", "-c:v", "h264_vaapi", "-profile:v", "high",
			"-b:v", "3000k", "-maxrate", "4500k", "-bufsize", "6000k", "-g", "50", "-an", "out.mp4"},
	} {
		if err := CheckCommand(args); err != nil {
			t.Errorf("%q refused: %v", args, err)
		}
	}
}
