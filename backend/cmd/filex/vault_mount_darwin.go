//go:build darwin

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/brf-tech/filex/backend/internal/davlogin"
)

// macOS mounts the vault's WebDAV server with mount_webdav at a folder: the
// one named, or ~/filex-vaults/<vault>, made for the mount and removed after
// it.

func mountVaultOS(ctx context.Context, url string, login *davlogin.Login, mountpoint, label string, w io.Writer) (*osMount, error) {
	dir := mountpoint
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(home, "filex-vaults", vaultVolumeName(label))
	}
	created := false
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		created = true
	}
	out, err := login.RunInTerminal(exec.CommandContext(ctx, "/sbin/mount_webdav", mountWebdavArgs(label, url, dir)...))
	if err != nil {
		if created {
			_ = os.Remove(dir)
		}
		return nil, fmt.Errorf("mount_webdav: %v: %s", err, out)
	}
	return &osMount{
		where: dir,
		unmount: func() error {
			err := exec.Command("/sbin/umount", dir).Run()
			if err != nil {
				err = exec.Command("/usr/sbin/diskutil", "unmount", "force", dir).Run()
			}
			if err == nil && created {
				_ = os.Remove(dir)
			}
			return err
		},
	}, nil
}
