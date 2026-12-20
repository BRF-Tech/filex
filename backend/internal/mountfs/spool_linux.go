//go:build linux

package mountfs

import (
	"os"
	"strconv"
)

// spoolName unlinks the spool at once: the bytes stay reachable through the
// open file, and a crash leaves nothing behind. An upload takes a path, and
// /proc is the one place an unlinked file still has a name.
func spoolName(f *os.File) string {
	_ = os.Remove(f.Name())
	return "/proc/self/fd/" + strconv.Itoa(int(f.Fd()))
}

func removeSpool(string) {}
