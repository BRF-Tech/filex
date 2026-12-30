//go:build windows

package mounttest

import (
	"os"
	"syscall"
)

// openShared opens a file that may be renamed and deleted meanwhile: on Windows
// the program that opens it has to allow that.
func openShared(p string, edit bool) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return nil, err
	}
	access := uint32(syscall.GENERIC_READ)
	if edit {
		access |= syscall.GENERIC_WRITE
	}
	h, err := syscall.CreateFile(name, access,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: p, Err: err}
	}
	return os.NewFile(uintptr(h), p), nil
}
