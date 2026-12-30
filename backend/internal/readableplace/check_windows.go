//go:build windows

package readableplace

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// check asks for the volume dir is on. A drive attached at a folder inside dir
// is no matter here: Windows shows it as a mount point, which a synced folder
// does not go into.
func check(dir, real string, _ bool) []found {
	at := real
	for up := filepath.Dir(at); up != at; at, up = up, filepath.Dir(up) {
		if _, err := os.Lstat(at); err == nil || !os.IsNotExist(err) {
			break
		}
	}
	as := func(f found) []found {
		if f.kind == 0 {
			return nil
		}
		f.path, f.at = dir, real
		return []found{f}
	}
	held := func(k Kind) []found { return as(found{kind: k}) }
	if f, ok := uncKind(at); ok {
		return as(f)
	}
	// A mapped letter answers with the server's address.
	final, ferr := finalPath(at)
	if ferr == nil {
		if f, ok := uncKind(final); ok {
			return as(f)
		}
	}
	p, err := windows.UTF16PtrFromString(at)
	if err != nil {
		return held(Unknown)
	}
	root := make([]uint16, windows.MAX_LONG_PATH)
	if err := windows.GetVolumePathName(p, &root[0], uint32(len(root))); err != nil {
		if ferr == nil {
			return nil
		}
		return held(Unknown)
	}
	if ferr != nil && windows.GetDriveType(&root[0]) == windows.DRIVE_REMOTE {
		return held(Unknown)
	}
	label, fsname := make([]uint16, windows.MAX_PATH+1), make([]uint16, windows.MAX_PATH+1)
	if err := windows.GetVolumeInformation(&root[0], &label[0], uint32(len(label)), nil, nil, nil, &fsname[0], uint32(len(fsname))); err != nil {
		if ferr == nil || !exists(windows.UTF16ToString(root)) {
			return nil // a disk; or none at all, which the sync says itself
		}
		return held(Unknown)
	}
	return held(volumeKind(windows.UTF16ToString(label), windows.UTF16ToString(fsname)))
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return !os.IsNotExist(err)
}

func finalPath(p string) (string, error) {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil {
		return "", err
	}
	if int(n) > len(buf) {
		return "", windows.ERROR_INSUFFICIENT_BUFFER
	}
	return windows.UTF16ToString(buf[:n]), nil
}
