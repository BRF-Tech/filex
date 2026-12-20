//go:build windows

package mountfs

import (
	"os"
	"syscall"
	"testing"
)

// closeSaysSo: Windows asks the file system to close after CloseHandle has
// returned, and throws the answer away.
const closeSaysSo = false

// liveDriver: never by itself. A mount is a drive the person at this computer
// sees in Explorer, so on Windows the tests mount only where liveEnv asks.
func liveDriver() bool { return false }

// liveMountpoint is a free drive letter, from the end of the alphabet.
func liveMountpoint(t *testing.T) string {
	t.Helper()
	for c := 'Y'; c > 'G'; c-- {
		d := string(c) + ":"
		if _, err := os.Stat(d + `\`); os.IsNotExist(err) {
			return d
		}
	}
	t.Skip("no free drive letter")
	return ""
}

func closeACopy(*os.File) error { return nil }

// openShared opens a file that may be renamed and deleted meanwhile. On Windows
// the program that opens it has to allow that.
func openShared(p string) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), p), nil
}
