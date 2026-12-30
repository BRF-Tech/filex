//go:build darwin

package osmount

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// MountDAV mounts it with mount_webdav at a folder.
func MountDAV(ctx context.Context, d DAV) (*Mounted, error) {
	dir, done, err := Folder(d.Mountpoint, d.Home, d.Label)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "/sbin/mount_webdav", webdavArgs(d, dir)...)
	var out string
	if d.Login != nil {
		out, err = d.Login.RunInTerminal(cmd)
	} else {
		var b []byte
		b, err = cmd.CombinedOutput()
		out = string(b)
	}
	if err != nil {
		done()
		return nil, fmt.Errorf("mount_webdav: %v: %s", err, strings.TrimSpace(out))
	}
	return &Mounted{
		Where:    dir,
		Path:     dir,
		Left:     Attachment{How: byUmount, At: dir, Made: d.Mountpoint == ""},
		Attached: func() bool { return isMount(dir) },
		Unmount: func() error {
			err := exec.Command("/sbin/umount", dir).Run()
			if err != nil {
				err = exec.Command("/usr/sbin/diskutil", "unmount", "force", dir).Run()
			}
			if err == nil {
				done()
			}
			return err
		},
	}, nil
}

// DAVFileLimit is the largest file the system opens over WebDAV, 0 when there
// is no such limit. ⚠ Not measured on a Mac; none is documented.
func DAVFileLimit() int64 { return 0 }

// DAVLeavesCopies reports whether the system leaves readable copies of the
// files on this computer's disk after they are closed: webdavfs keeps the
// whole file in /private/tmp/.webdavcache.* for up to an hour.
const DAVLeavesCopies = true
