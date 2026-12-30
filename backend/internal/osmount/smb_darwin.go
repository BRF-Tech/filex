//go:build darwin

package osmount

import (
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/brf-tech/filex/backend/internal/davlogin"
)

// MountSMB mounts the share with mount_smbfs at a folder.
//
// ⚠ mount_smbfs takes the password in its address, where every program can read
// it, or asks for it at a terminal. It is given a terminal, and told there.
//
// ⚠ soft: when the server is gone without a word, `ls` answers with an error
// after 13 seconds; without it, not within two minutes (measured,
// filex-windows-lab).
func MountSMB(ctx context.Context, s SMB) (*Mounted, error) {
	for end := time.Now().Add(stillThere); ; {
		m, err := mountSMB(ctx, s)
		if err == nil || time.Now().After(end) || !(strings.Contains(err.Error(), "Resource busy") || strings.Contains(err.Error(), "No such file")) {
			return m, err
		}
		select {
		case <-time.After(500 * time.Millisecond):
		case <-ctx.Done():
			return nil, err
		}
	}
}

// stillThere is how long a drive whose program was killed may be in the way of
// the next one: its guard is detaching it and removes its folder ("Resource
// busy" in 7 of 10 tries, filex-windows-lab run 52388740618).
const stillThere = 15 * time.Second

func mountSMB(ctx context.Context, s SMB) (*Mounted, error) {
	dir, done, err := Folder(s.Mountpoint, DrivesHome, s.Share)
	if err != nil {
		return nil, err
	}
	// As the system will list it
	at, err := filepath.EvalSymlinks(dir)
	if err != nil {
		done()
		return nil, err
	}
	addr := "//" + url.PathEscape(s.Username) + "@" + host + ":" + s.port() + "/" + url.PathEscape(s.Share)
	cmd := exec.CommandContext(ctx, "/sbin/mount_smbfs", "-o", "soft", addr, dir)
	if out, err := davlogin.Password(s.Password).RunInTerminal(cmd); err != nil {
		done()
		return nil, fmt.Errorf("mount_smbfs: %w: %s", err, out)
	}
	return &Mounted{
		Where:    dir,
		Path:     dir,
		Left:     Attachment{How: byUmount, At: dir, Made: s.Mountpoint == ""},
		Attached: func() bool { return listed(at) },
		Unmount: func() error {
			err := exec.Command("/sbin/umount", dir).Run()
			if err != nil {
				err = exec.Command("/usr/sbin/diskutil", "unmount", "force", dir).Run()
			}
			// macOS 15 says "Resource busy" and detaches it all the same
			for try := 0; err != nil && try < 10; try++ {
				if !listed(at) {
					err = nil
					break
				}
				time.Sleep(200 * time.Millisecond)
			}
			if err == nil {
				done()
			}
			return err
		},
	}, nil
}

// listed reports whether the system has something mounted at dir. It asks the
// system's list and not the drive, whose server may be slow to answer.
func listed(dir string) bool {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return true
	}
	list := make([]unix.Statfs_t, n+8)
	if n, err = unix.Getfsstat(list, unix.MNT_NOWAIT); err != nil {
		return true
	}
	for _, fs := range list[:n] {
		if unix.ByteSliceToString(fs.Mntonname[:]) == dir {
			return true
		}
	}
	return false
}
