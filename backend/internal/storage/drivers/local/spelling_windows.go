package local

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// hostHeld asks Windows for the name an entry has on the disk: one call for
// each part of a path, and no listing (measured on windows-latest: 18 µs in a
// folder of 5000, an Lstat there 11 µs, listing it 4.7 ms). A name with a pattern in it never gets
// here (storage.WindowsName).
func hostHeld() func(dir, name string) (string, error) {
	return func(dir, name string) (string, error) {
		p, err := syscall.UTF16PtrFromString(filepath.Join(dir, name))
		if err != nil {
			return "", err
		}
		var d syscall.Win32finddata
		h, err := syscall.FindFirstFile(p, &d)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			// dir may be a file: then nothing is in it.
			if _, lerr := os.Lstat(filepath.Join(dir, name)); errors.Is(lerr, fs.ErrNotExist) {
				return "", nil
			}
			return "", &fs.PathError{Op: "find", Path: filepath.Join(dir, name), Err: err}
		}
		_ = syscall.FindClose(h)
		return syscall.UTF16ToString(d.FileName[:]), nil
	}
}
