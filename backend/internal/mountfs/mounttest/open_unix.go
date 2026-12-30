//go:build !windows

package mounttest

import "os"

func openShared(p string, edit bool) (*os.File, error) {
	if edit {
		return os.OpenFile(p, os.O_RDWR, 0)
	}
	return os.Open(p)
}
