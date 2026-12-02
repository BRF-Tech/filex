package wasmplugin

import (
	"os"
	"path"
	"strconv"
	"strings"
	"sync"

	"github.com/brf-tech/filex/backend/pkg/pluginkit/mediacmd"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── What an ffmpeg filex runs may use, and how it was ended (task #385) ──
//
// A stream's transcode and an engine_run ffmpeg get the thread counts of
// mediacmd.LimitThreads, sized by the processors filex itself may use; a
// transcode killed by a signal filex did not send says so in its session's
// state (wire.MediaStreamState.ExitReason), out of memory when the memory
// cgroup filex runs in counted a kill meanwhile.

// ffmpegThreads is the thread count filex gives a stream's or engine_run's
// ffmpeg: mediacmd.Processors, the one count every ffmpeg filex runs starts
// from. A variable for the tests.
var ffmpegThreads = mediacmd.Processors

// mediaOOMKills reads how many processes the memory cgroup filex runs in
// has killed for want of memory (cgroup v2 memory.events, oom_kill), and
// whether it could (cgroup v1, another system, no such file: false). A
// variable for the tests.
var mediaOOMKills = readOOMKills

// cgroupEvents is the memory.events file of filex's own cgroup ("" when
// there is none to read).
var cgroupEvents = sync.OnceValue(func() string {
	b, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	p, ok := cgroupV2Path(string(b))
	if !ok {
		return ""
	}
	return path.Join("/sys/fs/cgroup", p, "memory.events")
})

func readOOMKills() (uint64, bool) {
	p := cgroupEvents()
	if p == "" {
		return 0, false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return 0, false
	}
	return parseOOMKills(string(b))
}

// cgroupV2Path is the unified hierarchy's path in /proc/self/cgroup (the
// "0::/path" line).
func cgroupV2Path(procCgroup string) (string, bool) {
	for _, line := range strings.Split(procCgroup, "\n") {
		if rest, ok := strings.CutPrefix(line, "0::"); ok {
			rest = strings.TrimSpace(rest)
			return rest, strings.HasPrefix(rest, "/")
		}
	}
	return "", false
}

// parseOOMKills reads the oom_kill count of a memory.events file.
func parseOOMKills(events string) (uint64, bool) {
	for _, line := range strings.Split(events, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), " ")
		if ok && k == "oom_kill" {
			n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

// exitReason says how a transcode filex did not stop was ended when it did
// not exit by itself: code is its exit code, -1 for a signal. Out of memory
// when the cgroup's oom_kill count, read as it started (before, beforeOK),
// rose meanwhile (the count is the cgroup's, not the process's: another
// process of the cgroup killed for memory in that time reads the same).
func exitReason(code int, before uint64, beforeOK bool) string {
	if code != -1 {
		return ""
	}
	if after, ok := mediaOOMKills(); ok && beforeOK && after > before {
		return wire.MediaExitOutOfMemory
	}
	return wire.MediaExitKilled
}
