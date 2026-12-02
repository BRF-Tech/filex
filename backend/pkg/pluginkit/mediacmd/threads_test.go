package mediacmd

import (
	"runtime"
	"strings"
	"testing"
)

// ⚠ Task #385: ffmpeg sized its threads by the machine's cores, not the
// container's share, and a 4K HEVC decode ran out of a 1280 MiB limit. filex
// gives every input `-threads n` unless its own options say `-threads`, and
// the filter graphs `-filter_threads n` and `-filter_complex_threads n`
// unless the line says them. An input decoded on the graphics card gets at
// most HWAccelThreads: each thread is a surface in the card's pool, and a
// file the card cannot decode falls back to the processor, so not 1.
func TestLimitThreads(t *testing.T) {
	for _, c := range []struct {
		why  string
		args string
		n    int
		want string
	}{
		{"one input, nothing said",
			"-i in.mp4 -c:v libx264 out.mp4", 4,
			"-filter_threads 4 -filter_complex_threads 4 -threads 4 -i in.mp4 -c:v libx264 out.mp4"},
		{"every input",
			"-y -i a.mp4 -f lavfi -i anullsrc -shortest out.mp4", 3,
			"-filter_threads 3 -filter_complex_threads 3 -y -threads 3 -i a.mp4 -f lavfi -threads 3 -i anullsrc -shortest out.mp4"},
		{"an input's own -threads is kept, the other input gets filex's",
			"-threads 2 -i a.mp4 -i b.mp4 out.mkv", 8,
			"-filter_threads 8 -filter_complex_threads 8 -threads 2 -i a.mp4 -threads 8 -i b.mp4 out.mkv"},
		{"with a stream specifier",
			"-threads:v 1 -i a.mp4 out.mkv", 8,
			"-filter_threads 8 -filter_complex_threads 8 -threads:v 1 -i a.mp4 out.mkv"},
		{"an encoder's -threads is the output's, not the next input's",
			"-i a.mp4 -c:v libx264 -threads 2 out.mp4 -i b.mp4 out2.mp4", 4,
			"-filter_threads 4 -filter_complex_threads 4 -threads 4 -i a.mp4 -c:v libx264 -threads 2 out.mp4 -threads 4 -i b.mp4 out2.mp4"},
		{"-threads between two inputs is the second's",
			"-i a.mp4 -threads 2 -i b.mp4 out.mkv", 4,
			"-filter_threads 4 -filter_complex_threads 4 -threads 4 -i a.mp4 -threads 2 -i b.mp4 out.mkv"},
		{"the app's filter threads are kept",
			"-filter_threads 2 -i a.mp4 -vf scale=-2:720 out.mp4", 8,
			"-filter_complex_threads 8 -filter_threads 2 -threads 8 -i a.mp4 -vf scale=-2:720 out.mp4"},
		{"the app's complex filter threads are kept",
			"-i a.mp4 -filter_complex_threads 1 -filter_complex [0:v]null[v] -map [v] out.mp4", 8,
			"-filter_threads 8 -threads 8 -i a.mp4 -filter_complex_threads 1 -filter_complex [0:v]null[v] -map [v] out.mp4"},
		{"a value is not an option",
			"-metadata -threads -i a.mp4 out.mp4", 4,
			"-filter_threads 4 -filter_complex_threads 4 -metadata -threads -threads 4 -i a.mp4 out.mp4"},
		{"flags take no value (a stream's line)",
			"-nostdin -hide_banner -nostats -loglevel error -ss 5 -i http://x -an -c:v libx264 -f mp4 pipe:1", 4,
			"-filter_threads 4 -filter_complex_threads 4 -nostdin -hide_banner -nostats -loglevel error -ss 5 -threads 4 -i http://x -an -c:v libx264 -f mp4 pipe:1"},
		{"at least one", "-i a.mp4 out.mp4", 0,
			"-filter_threads 1 -filter_complex_threads 1 -threads 1 -i a.mp4 out.mp4"},
		{"at most MaxThreads", "-i a.mp4 out.mp4", 64,
			"-filter_threads 16 -filter_complex_threads 16 -threads 16 -i a.mp4 out.mp4"},
		{"a stream's VA-API line: the input decoded on the card gets HWAccelThreads, the filter graphs n",
			"-nostdin -init_hw_device vaapi=va:/dev/dri/renderD128 -filter_hw_device va -hwaccel vaapi -hwaccel_device va -hwaccel_output_format vaapi -ss 5 -i http://x -vf format=nv12|vaapi,hwupload -c:v h264_vaapi -f mp4 pipe:1", 16,
			"-filter_threads 16 -filter_complex_threads 16 -nostdin -init_hw_device vaapi=va:/dev/dri/renderD128 -filter_hw_device va -hwaccel vaapi -hwaccel_device va -hwaccel_output_format vaapi -ss 5 -threads 4 -i http://x -vf format=nv12|vaapi,hwupload -c:v h264_vaapi -f mp4 pipe:1"},
		{"a file the card cannot decode falls back to the processor: HWAccelThreads, not one thread",
			"-hwaccel cuda -hwaccel_output_format cuda -i prores.mov -vf format=nv12|cuda,hwupload -c:v h264_nvenc out.mp4", 12,
			"-filter_threads 12 -filter_complex_threads 12 -hwaccel cuda -hwaccel_output_format cuda -threads 4 -i prores.mov -vf format=nv12|cuda,hwupload -c:v h264_nvenc out.mp4"},
		{"fewer than HWAccelThreads allowed: n",
			"-hwaccel qsv -i a.mp4 out.mp4", 2,
			"-filter_threads 2 -filter_complex_threads 2 -hwaccel qsv -threads 2 -i a.mp4 out.mp4"},
		{"engine_run: only the input that says -hwaccel is the card's",
			"-hwaccel vaapi -i a.mp4 -i b.mp4 -filter_complex [0:v][1:v]hstack out.mp4", 8,
			"-filter_threads 8 -filter_complex_threads 8 -hwaccel vaapi -threads 4 -i a.mp4 -threads 8 -i b.mp4 -filter_complex [0:v][1:v]hstack out.mp4"},
		{"-hwaccel none and auto may decode on the processor: n",
			"-hwaccel none -i a.mp4 -hwaccel auto -i b.mp4 out.mp4", 8,
			"-filter_threads 8 -filter_complex_threads 8 -hwaccel none -threads 8 -i a.mp4 -hwaccel auto -threads 8 -i b.mp4 out.mp4"},
		{"the app's -threads on a card's input is kept",
			"-hwaccel vaapi -threads 1 -i a.mp4 out.mp4", 8,
			"-filter_threads 8 -filter_complex_threads 8 -hwaccel vaapi -threads 1 -i a.mp4 out.mp4"},
		{"-hwaccel among an output's options does not stand for the next input",
			"-i a.mp4 -hwaccel vaapi out.mp4 -i b.mp4 out2.mp4", 8,
			"-filter_threads 8 -filter_complex_threads 8 -threads 8 -i a.mp4 -hwaccel vaapi out.mp4 -threads 8 -i b.mp4 out2.mp4"},
	} {
		got := strings.Join(LimitThreads(strings.Fields(c.args), c.n), " ")
		if got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.why, got, c.want)
		}
	}
}

// ⚠ Task #385: every ffmpeg filex runs starts from one count, the processors
// filex may use (GOMAXPROCS, which Go sets from the container's CPU limit),
// held to 1..MaxThreads.
func TestThreads(t *testing.T) {
	for in, want := range map[int]int{-1: 1, 0: 1, 1: 1, 4: 4, 16: 16, 20: 16, 128: 16} {
		if got := Threads(in); got != want {
			t.Errorf("Threads(%d) = %d, want %d", in, got, want)
		}
	}
	if got, want := Processors(), Threads(runtime.GOMAXPROCS(0)); got != want {
		t.Errorf("Processors() = %d, want %d", got, want)
	}
}
