//go:build !windows

package osmount

import (
	"os/exec"
	"syscall"
)

// apart: Ctrl-C and a closed terminal end the process group the drive's own
// process is in, and not the one that cleans up after it.
func apart(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
