//go:build linux

package osmount

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

// Before: a question broken off by the end of the drive counted as an answer,
// and the drive of a killed filex stayed, answering nobody.
func TestWhatADriveLeavesBehind(t *testing.T) {
	stat := func(err error) error { return &os.PathError{Op: "stat", Path: "/drive", Err: err} }
	for _, c := range []struct {
		name    string
		err     error
		mounted bool
		left    bool
		again   bool
	}{
		{"its process is gone", stat(syscall.ENOTCONN), true, true, false},
		{"asked while it was going", stat(syscall.ECONNABORTED), true, false, true},
		{"it answers", nil, true, false, true},
		{"nothing is mounted there", nil, false, false, false},
		{"the folder is gone too", stat(syscall.ENOENT), false, false, false},
		{"the system cannot say", stat(syscall.EIO), true, false, true},
	} {
		left, err := leftBehind(c.err, func() bool { return c.mounted })
		if left != c.left || (err != nil) != c.again {
			t.Errorf("%s: left %v, %v", c.name, left, err)
		}
		if c.again && c.err != nil && !errors.Is(err, c.err) {
			t.Errorf("%s: the reason is lost: %v", c.name, err)
		}
	}
}
