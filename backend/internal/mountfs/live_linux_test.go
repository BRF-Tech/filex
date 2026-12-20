//go:build linux

package mountfs

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
)

// closeSaysSo: close(2) carries the file system's answer to the program.
const closeSaysSo = true

// liveDriver says whether this machine can mount: the kernel's FUSE device,
// and the program that attaches it for somebody who is not root.
func liveDriver() bool {
	f, err := os.OpenFile("/dev/fuse", os.O_RDWR, 0)
	if err != nil {
		return false
	}
	_ = f.Close()
	if _, err := exec.LookPath("fusermount3"); err == nil {
		return true
	}
	_, err = exec.LookPath("fusermount")
	return err == nil
}

func liveMountpoint(t *testing.T) string { return t.TempDir() }

// closeACopy closes a duplicate of f, as a command that inherited it does when
// it exits.
func closeACopy(f *os.File) error {
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		return err
	}
	return syscall.Close(fd)
}

// openShared opens a file that may be renamed and deleted meanwhile: any file.
func openShared(p string) (*os.File, error) { return os.OpenFile(p, os.O_RDWR, 0) }
