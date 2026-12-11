//go:build windows && (amd64 || arm64)

package cloudfiles

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// watchFilter is what WatchTree reports: names (create, delete, rename),
// attributes (the pin marks Explorer's "Always keep on this device" and
// "Free up space" set), sizes and write times (a program saving a file).
const watchFilter = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME |
	windows.FILE_NOTIFY_CHANGE_ATTRIBUTES | windows.FILE_NOTIFY_CHANGE_SIZE | windows.FILE_NOTIFY_CHANGE_LAST_WRITE

// WatchTree calls fn with the path of everything that changes under root
// until ctx ends: one recursive ReadDirectoryChangesW on the root.
//
// ⚠ Not a watch per folder (fsnotify's way): adding a watch walks the tree,
// and walking a folder Windows has not listed makes it ask the provider for
// the listing, so a watcher would list the whole server. A change notification
// on the root reads nothing. When the change buffer overflows, fn gets root.
func WatchTree(ctx context.Context, root string, fn func(path string)) error {
	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return fmt.Errorf("cloudfiles: watch %s: %w", root, err)
	}
	defer windows.CloseHandle(h)
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(ev)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			_ = windows.CancelIoEx(h, nil)
		case <-stop:
		}
	}()
	buf := make([]byte, 64<<10)
	for {
		ov := &windows.Overlapped{HEvent: ev}
		if err := windows.ReadDirectoryChanges(h, &buf[0], uint32(len(buf)), true, watchFilter, nil, ov, 0); err != nil {
			return fmt.Errorf("cloudfiles: watch %s: %w", root, err)
		}
		var n uint32
		err := windows.GetOverlappedResult(h, ov, &n, true)
		runtime.KeepAlive(ov)
		if errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("cloudfiles: watch %s: %w", root, err)
		}
		if err != nil {
			return fmt.Errorf("cloudfiles: watch %s: %w", root, err)
		}
		if n == 0 {
			fn(root) // the buffer overflowed: something changed somewhere
			continue
		}
		for off := uint32(0); off+12 <= n; {
			rec := (*windows.FileNotifyInformation)(unsafe.Pointer(&buf[off]))
			nameLen := rec.FileNameLength / 2
			if off+12+rec.FileNameLength > n {
				break
			}
			name := windows.UTF16ToString(unsafe.Slice(&rec.FileName, nameLen))
			fn(filepath.Join(root, name))
			if rec.NextEntryOffset == 0 {
				break
			}
			off += rec.NextEntryOffset
		}
	}
}

// UserSID is the security identifier of the user this process runs as, the
// middle part of a sync root id (RootID).
func UserSID() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String(), nil
}

// Revert makes a placeholder an ordinary file or folder again (what
// removing a root from Explorer does to what stays on the disk). A file
// must be fully here: Windows refuses to revert one whose bytes are not.
func Revert(path string) error {
	return withHandleAsync(path, true, "revert placeholder", OpLimit, nil, func(h windows.Handle, ov *windows.Overlapped) uintptr {
		r, _, _ := procCfRevertPlaceholder.Call(uintptr(h), 0, uintptr(unsafe.Pointer(ov)))
		return r
	})
}

// FileSystem is the name of the file system holding path ("NTFS", "exFAT",
// ...): Cloud Files works on NTFS only.
func FileSystem(path string) (string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	vol := make([]uint16, windows.MAX_PATH+1)
	if err := windows.GetVolumePathName(p, &vol[0], uint32(len(vol))); err != nil {
		return "", fmt.Errorf("cloudfiles: volume of %s: %w", path, err)
	}
	name := make([]uint16, windows.MAX_PATH+1)
	if err := windows.GetVolumeInformation(&vol[0], nil, 0, nil, nil, nil, &name[0], uint32(len(name))); err != nil {
		return "", fmt.Errorf("cloudfiles: file system of %s: %w", path, err)
	}
	return windows.UTF16ToString(name), nil
}
