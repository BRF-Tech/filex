package mediacmd

import (
	"runtime"
	"strconv"
	"strings"
)

// MaxThreads is the most threads filex gives an ffmpeg's decoders and filter
// graphs by itself (LimitThreads).
const MaxThreads = 16

// Processors is the n every ffmpeg filex runs starts from (LimitThreads):
// the processors this process may use, Go's GOMAXPROCS, held to
// 1..MaxThreads. Go sets GOMAXPROCS from the container's CPU limit (Go 1.25
// and later, with go.mod's go line at 1.25 or later), so a container given 4
// CPUs on a 20-core machine counts 4 where ffmpeg counts 20; an operator
// lowers it with the GOMAXPROCS environment variable, which Go's scheduler
// for filex itself follows too. A stream's transcode and engine_run give
// ffmpeg this; a thumbnail at most its own cap (internal/thumb).
func Processors() int { return Threads(runtime.GOMAXPROCS(0)) }

// Threads is n held to 1..MaxThreads, as LimitThreads writes it.
func Threads(n int) int { return min(max(n, 1), MaxThreads) }

// HWAccelThreads is the most decoder threads filex gives an input decoded on
// the graphics card (`-hwaccel` other than none and auto). Every frame thread
// adds a surface to the card's frame pool (libavcodec decode.c: the pool
// grows by thread_count when frame threading is on) and the speed stays the
// GPU's: a 4K 4:2:2 HLG decode with VA-API peaked at 448 MB with 1 thread,
// 535 MB with 4 and 1166 MB with 16, all at the same speed. Not 1: filex does
// not check that the card decodes the file, and one it cannot decode (ProRes,
// 4:2:2 or 10-bit H.264 on Intel) falls back to the processor without a word,
// where one thread would hold a 4K decode to a single core.
const HWAccelThreads = 4

// LimitThreads is an ffmpeg command line with the thread counts filex sets
// (task #385): `-threads n` before every input whose own options do not say
// `-threads`, and `-filter_threads n` and `-filter_complex_threads n` first
// unless the line says them. ffmpeg sizes its threads by the processors the
// machine has, not by the share a container may use: seeing 20 cores with 4
// allowed, a software HEVC decode of a 4K 4:2:2 10-bit file opened a frame
// thread per core, reached 1.19 GB and was killed by a 1280 MiB memory
// limit, again and again.
//
// An input whose options say `-hwaccel` with a method (not none or auto,
// which may decode on the processor) gets at most HWAccelThreads.
//
// An app's `-threads` among an input's options (before its `-i`) is that
// input's and is left as it is; one among an output's options is the
// encoder's and does not stand for the input's. args are held to
// CheckCommand or CheckArgs already: an option's value is told from the next
// option by the same flags they use. n is held to 1..MaxThreads.
func LimitThreads(args []string, n int) []string {
	n = Threads(n)
	v := strconv.Itoa(n)
	hv := strconv.Itoa(min(n, HWAccelThreads))
	out := make([]string, 0, len(args)+8)
	for _, g := range []string{"filter_threads", "filter_complex_threads"} {
		if !hasOption(args, g) {
			out = append(out, "-"+g, v)
		}
	}
	// own: the options read since the last input or output say -threads;
	// hw: they say -hwaccel with a method.
	own, hw := false, false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || len(a) < 2 {
			// An output file: the options before it were the output's.
			out = append(out, a)
			own, hw = false, false
			continue
		}
		base, flag := optionBase(a)
		switch {
		case base == "threads":
			own = true
		case base == "hwaccel" && i+1 < len(args):
			hw = args[i+1] != "none" && args[i+1] != "auto"
		}
		if base == "i" && !own {
			if hw {
				out = append(out, "-threads", hv)
			} else {
				out = append(out, "-threads", v)
			}
		}
		out = append(out, a)
		if !flag && i+1 < len(args) {
			i++
			out = append(out, args[i])
		}
		if base == "i" {
			own, hw = false, false
		}
	}
	return out
}

// hasOption reports whether an ffmpeg command line gives the option name
// (with or without a stream specifier).
func hasOption(args []string, name string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || len(a) < 2 {
			continue
		}
		base, flag := optionBase(a)
		if base == name {
			return true
		}
		if !flag {
			i++
		}
	}
	return false
}
