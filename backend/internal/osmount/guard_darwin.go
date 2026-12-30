//go:build darwin

package osmount

import (
	"errors"
	"os/exec"
	"path/filepath"
)

func (a Attachment) detach() error {
	at := a.At
	// The system lists it without the links in its name. The folder itself is
	// not asked: its server is gone.
	if dir, err := filepath.EvalSymlinks(filepath.Dir(at)); err == nil {
		at = filepath.Join(dir, filepath.Base(at))
	}
	if !listed(at) {
		return nil
	}
	if exec.Command("/sbin/umount", "-f", at).Run() != nil {
		_ = exec.Command("/usr/sbin/diskutil", "unmount", "force", at).Run()
	}
	if listed(at) {
		return errors.New("the drive is still there")
	}
	return nil
}
