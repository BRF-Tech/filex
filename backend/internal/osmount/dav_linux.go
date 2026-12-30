//go:build linux

package osmount

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
)

// MountDAV: Linux has no WebDAV mount every desktop shares. With a folder
// named, davfs2 is asked (`mount -t davfs`: root, or a `user` line for the
// address in /etc/fstab); without one, GNOME's gio, whose mounts appear under
// /run/user/<uid>/gvfs and in the file manager's "Other Locations".
func MountDAV(ctx context.Context, d DAV) (*Mounted, error) {
	if d.Mountpoint != "" {
		return mountDavfs(ctx, d)
	}
	if _, err := exec.LookPath("gio"); err != nil {
		return nil, errors.New("neither gio (GNOME) nor davfs2 is installed - install one, or open the address in a WebDAV client")
	}
	dav := "dav" + strings.TrimPrefix(d.URL, "http")
	cmd := exec.CommandContext(ctx, "gio", "mount", dav)
	cmd.Stdin = d.Login.Input()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("gio mount: %v: %s", err, strings.TrimSpace(string(out)))
	}
	at := gvfsPath(d.URL)
	m := &Mounted{
		Where:    at + " (" + d.Label + ", also under Other Locations in the file manager)",
		Attached: func() bool { return true },
		Left:     Attachment{How: byGio, At: dav},
		Unmount:  func() error { return exec.Command("gio", "mount", "-u", dav).Run() },
	}
	// Only where gvfs has its FUSE helper: without it the file manager and
	// GNOME's own programs open the drive, and there is no folder.
	if info, err := os.Stat(at); err == nil && info.IsDir() {
		m.Path = at
		m.Attached = func() bool { return exists(at) }
	}
	return m, nil
}

func mountDavfs(ctx context.Context, d DAV) (*Mounted, error) {
	if _, err := exec.LookPath("mount.davfs"); err != nil {
		return nil, errors.New("mounting at a folder needs davfs2 (mount.davfs); without a folder, filex uses gio (GNOME)")
	}
	cmd := exec.CommandContext(ctx, "mount", "-t", "davfs", "-o", fmt.Sprintf("uid=%d,gid=%d", os.Getuid(), os.Getgid()), d.URL, d.Mountpoint)
	cmd.Stdin = d.Login.Input()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("mount -t davfs: %v: %s (davfs2 needs root, or a user line for this address in /etc/fstab)", err, strings.TrimSpace(string(out)))
	}
	return &Mounted{
		Where:    d.Mountpoint,
		Path:     d.Mountpoint,
		Left:     Attachment{How: byUmount, At: d.Mountpoint},
		Attached: func() bool { return isMount(d.Mountpoint) },
		Unmount:  func() error { return exec.Command("umount", d.Mountpoint).Run() },
	}, nil
}

// gvfsPath is where gvfs shows a dav mount of addr.
func gvfsPath(addr string) string {
	u, err := url.Parse(addr)
	if err != nil {
		return "/run/user/" + fmt.Sprint(os.Getuid()) + "/gvfs"
	}
	prefix := url.QueryEscape(strings.TrimSuffix(u.Path, "/"))
	return fmt.Sprintf("/run/user/%d/gvfs/dav:host=%s,port=%s,ssl=false,prefix=%s", os.Getuid(), u.Hostname(), u.Port(), prefix)
}

// DAVFileLimit is the largest file the system opens over WebDAV, 0: no limit.
func DAVFileLimit() int64 { return 0 }

// DAVLeavesCopies reports whether the system is known to leave readable copies
// of the files on this computer's disk after they are closed. ⚠ Not measured
// for gvfs.
const DAVLeavesCopies = false
