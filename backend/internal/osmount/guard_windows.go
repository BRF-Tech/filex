//go:build windows

package osmount

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// apart: Ctrl-C and a closed window end what is in the console, and the process
// that cleans up is not.
func apart(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP, HideWindow: true}
}

func (a Attachment) detach() error { return unmapSMB(a.At) }
