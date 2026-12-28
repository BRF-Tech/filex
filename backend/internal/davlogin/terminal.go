//go:build darwin || linux

package davlogin

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// answers types the login when a program asks for it: the user name after a
// "Username:", the password after a "Password:", each once. ⚠ Only after the
// question: a program that turns the echo off throws away what was typed before
// that.
type answers struct {
	l    *Login
	seen strings.Builder
	from int // where in seen the next question is looked for
	next int
}

func (a *answers) read(p []byte) (reply string) {
	a.seen.Write(p)
	for a.next < 2 {
		ask, say := "username:", a.l.user
		if a.next == 1 {
			ask, say = "password:", a.l.password
		}
		i := strings.Index(strings.ToLower(a.seen.String()[a.from:]), ask)
		if i < 0 {
			break
		}
		a.from += i + len(ask)
		a.next++
		reply += say + "\n"
	}
	return reply
}

// runInTerminal runs cmd in a terminal of its own, made by open, types the
// login when it asks for it, and returns what it printed, without the login.
// (On Linux only the tests call it.)
func (l *Login) runInTerminal(cmd *exec.Cmd, open func() (master, slave *os.File, err error)) (string, error) {
	master, slave, err := open()
	if err != nil {
		return "", err
	}
	defer func() { _ = master.Close() }()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	err = cmd.Start()
	_ = slave.Close()
	if err != nil {
		return "", err
	}
	a := &answers{l: l}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			if reply := a.read(buf[:n]); reply != "" {
				_, _ = master.WriteString(reply)
			}
			if err != nil {
				return
			}
		}
	}()
	err = cmd.Wait()
	select {
	case <-done:
		return l.hide(strings.TrimSpace(a.seen.String())), err
	case <-time.After(5 * time.Second):
		// Something it started still has the terminal open.
		return "", err
	}
}
