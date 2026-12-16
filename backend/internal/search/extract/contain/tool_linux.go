//go:build linux

package contain

import (
	"bytes"
	"os"
	"strconv"
	"sync/atomic"
	"time"
)

// offerProcessToOOMKiller makes the process pid (a tool filex started) the
// first one the kernel's OOM killer picks. Raising another process's score
// needs no privilege when it is filex's own child. It is written right after
// the start, before the tool has read its input.
func offerProcessToOOMKiller(pid int) {
	_ = os.WriteFile("/proc/"+strconv.Itoa(pid)+"/oom_score_adj", []byte("1000"), 0)
}

// watchProcess kills p once its resident memory passes ceiling, and marks
// over. It ends when stop closes (the process was waited for).
func watchProcess(p *os.Process, ceiling uint64, stop <-chan struct{}, over *atomic.Bool) {
	statm := "/proc/" + strconv.Itoa(p.Pid) + "/statm"
	page := uint64(os.Getpagesize())
	t := time.NewTicker(watchEvery)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		if rss, ok := resident(statm, page); ok && rss > ceiling {
			over.Store(true)
			_ = p.Kill()
			return
		}
	}
}

// resident is the resident set, in bytes, /proc/<pid>/statm reports: its
// second field, in pages.
func resident(statm string, page uint64) (uint64, bool) {
	b, err := os.ReadFile(statm)
	if err != nil {
		return 0, false
	}
	f := bytes.Fields(b)
	if len(f) < 2 {
		return 0, false
	}
	pages, err := strconv.ParseUint(string(f[1]), 10, 64)
	if err != nil {
		return 0, false
	}
	return pages * page, true
}
