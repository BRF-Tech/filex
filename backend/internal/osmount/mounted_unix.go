//go:build linux || darwin

package osmount

import (
	"os"
	"path/filepath"
	"syscall"
)

// isMount reports whether something is mounted at dir. A folder that cannot be
// asked counts as mounted: the network behind it may be slow.
func isMount(dir string) bool {
	here, err := os.Stat(dir)
	if err != nil {
		return !os.IsNotExist(err)
	}
	above, err := os.Stat(filepath.Dir(dir))
	if err != nil {
		return true
	}
	a, ok := here.Sys().(*syscall.Stat_t)
	b, ok2 := above.Sys().(*syscall.Stat_t)
	return !ok || !ok2 || a.Dev != b.Dev
}
