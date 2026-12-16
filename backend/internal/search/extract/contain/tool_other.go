//go:build !linux

package contain

import (
	"os"
	"sync/atomic"
)

// offerProcessToOOMKiller has nothing to do here: there is no OOM score.
func offerProcessToOOMKiller(int) {}

// watchProcess reads nothing here: another process's memory has no portable
// reading, so the tool is bounded by its time limit alone.
func watchProcess(*os.Process, uint64, <-chan struct{}, *atomic.Bool) {}
