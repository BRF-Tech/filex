//go:build linux

package osmount

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

func (a Attachment) detach() error {
	switch a.How {
	case byGio:
		// Not there any more is as good, and gio says no word about which it is.
		_ = exec.Command("gio", "mount", "-u", a.At).Run()
		return nil
	case byUmount:
		if !isMount(a.At) {
			return nil
		}
		return ran(exec.Command("umount", "-l", a.At))
	}
	_, err := os.Stat(a.At)
	if left, err := leftBehind(err, func() bool { return isMount(a.At) }); !left {
		return err
	}
	tool := "fusermount3"
	if !inPath(tool) {
		tool = "fusermount"
	}
	// -z: programs that have files open on it do not keep it.
	return ran(exec.Command(tool, "-u", "-z", a.At))
}

// leftBehind says what the answer of a drive's folder means: the drive of a
// process that is gone, or nothing to detach, or, with an error, ask again.
//
// ⚠ A mount that answers is somebody else's by now: a drive whose process is
// gone does not. ⚠ The pipe ends a moment before the drive does: a question
// asked in between is broken off (ECONNABORTED), and says nothing yet.
func leftBehind(err error, mounted func() bool) (bool, error) {
	switch {
	case errors.Is(err, syscall.ENOTCONN):
		return true, nil
	case err == nil && mounted():
		return false, errors.New("the drive still answers")
	case err == nil || os.IsNotExist(err):
		return false, nil
	}
	return false, err
}

func ran(cmd *exec.Cmd) error {
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w: %s", cmd.Args[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}
