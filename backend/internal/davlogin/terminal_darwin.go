//go:build darwin

package davlogin

import (
	"os"
	"os/exec"
	"unsafe"

	"golang.org/x/sys/unix"
)

// RunInTerminal runs a program that asks for the login on a terminal and
// nowhere else, as `mount_webdav -i` and mount_smbfs do, and answers it.
func (l *Login) RunInTerminal(cmd *exec.Cmd) (string, error) {
	return l.runInTerminal(cmd, openTerminal)
}

func openTerminal() (master, slave *os.File, err error) {
	master, err = os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if err != nil {
			_ = master.Close()
		}
	}()
	fd := int(master.Fd())
	if err = unix.IoctlSetInt(fd, unix.TIOCPTYGRANT, 0); err != nil {
		return nil, nil, os.NewSyscallError("TIOCPTYGRANT", err)
	}
	if err = unix.IoctlSetInt(fd, unix.TIOCPTYUNLK, 0); err != nil {
		return nil, nil, os.NewSyscallError("TIOCPTYUNLK", err)
	}
	// The size of the name is part of the request's number (0x80 bytes).
	var name [128]byte
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&name[0]))); e != 0 {
		err = os.NewSyscallError("TIOCPTYGNAME", e)
		return nil, nil, err
	}
	slave, err = os.OpenFile(unix.ByteSliceToString(name[:]), os.O_RDWR|unix.O_NOCTTY, 0)
	return master, slave, err
}
