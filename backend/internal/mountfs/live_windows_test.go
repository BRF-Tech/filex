//go:build windows

package mountfs

import (
	"errors"
	"os"
	"testing"
)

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

// cgofuse panics where WinFsp is not installed. That is an error of the mount,
// so that the drive is attached another way, and never the end of the process.
func TestAMountWithoutItsDriverIsAnError(t *testing.T) {
	var d driver
	if err := d.hosted(func() bool { return false }); !errors.Is(err, ErrMountFailed) {
		t.Error(err)
	}
	if err := d.hosted(func() bool { return true }); err != nil {
		t.Error(err)
	}
	if err := d.hosted(func() bool { panic("cgofuse: cannot find winfsp") }); !errors.Is(err, ErrNoDriver) {
		t.Error(err)
	}
	// It would call functions that it did not find.
	if err := d.hosted(func() bool { t.Error("asked again"); return true }); !errors.Is(err, ErrNoDriver) {
		t.Error(err)
	}
	for _, dll := range []string{`C:\Program Files (x86)\WinFsp`, `C:\Program Files\WinFsp`} {
		if _, err := os.Stat(dll); err == nil {
			return // installed here: the mount itself is what TestLive tries
		}
	}
	if srv, err := Mount(newRig(t).fs(nil), "Q:", false); !errors.Is(err, ErrNoDriver) {
		t.Errorf("%v %v", srv, err)
	}
}
