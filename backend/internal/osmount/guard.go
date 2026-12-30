package osmount

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"
)

// A drive whose filex has crashed, or was killed, is worse than no drive:
// programs that touch it get errors or wait, and nothing takes it away. So a
// small process beside filex waits for it to go, and detaches what it left.

// Attachment is what stays with the system when the process that serves a
// drive is gone without detaching it. The zero one is a drive that goes by
// itself (WinFsp).
type Attachment struct {
	How string
	// At is the folder, the drive letter or the address.
	At string
	// Made: the folder was made for the drive, and goes with it.
	Made bool
}

// The ways a system lets go of a drive.
const (
	byFUSE   = "fuse"   // Linux
	byUmount = "umount" // macOS, davfs2
	byGio    = "gio"    // GNOME
	byLetter = "letter" // Windows' network drives
)

// FUSEAttachment is a FUSE mount at the folder dir.
func FUSEAttachment(dir string, made bool) Attachment {
	return Attachment{How: byFUSE, At: dir, Made: made}
}

// GuardCommand is the hidden command of filex that runs RunGuard.
const GuardCommand = "mount-guard"

const (
	guardOver   = "over"
	guardWithin = time.Minute
)

// Guard starts the process that detaches a when this one goes without calling
// off. No guard is no reason not to have the drive: err is only to be told.
//
// ⚠ What is to be detached goes through a pipe and not on the command line: a
// drive's address is nobody else's business. The same pipe says that this
// process is gone, whatever ended it: the system closes it.
func Guard(a Attachment) (off func(), err error) {
	if a == (Attachment{}) {
		return func() {}, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return func() {}, err
	}
	return guard(exec.Command(exe, GuardCommand), a)
}

func guard(cmd *exec.Cmd, a Attachment) (off func(), err error) {
	none := func() {}
	in, err := cmd.StdinPipe()
	if err != nil {
		return none, err
	}
	apart(cmd)
	if err := cmd.Start(); err != nil {
		return none, err
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = cmd.Wait()
	}()
	line, err := json.Marshal(a)
	if err == nil {
		_, err = in.Write(append(line, '\n'))
	}
	if err != nil {
		_ = in.Close()
		return none, err
	}
	return func() {
		_, _ = io.WriteString(in, guardOver+"\n")
		_ = in.Close()
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
		}
	}, nil
}

// RunGuard is that process: it reads what to detach from in, waits until in
// ends, and detaches it unless it was called off.
//
// ⚠ It outlives being asked to stop: when the main process of a systemd service
// dies, systemd sends SIGTERM to everything else the service started, and that
// is this process, at the moment it is needed. It ends by itself, with filex or
// within guardWithin after it.
func RunGuard(in io.Reader) error {
	signal.Ignore(os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	return runGuard(in, Attachment.detach, time.Second)
}

func runGuard(in io.Reader, detach func(Attachment) error, every time.Duration) error {
	r := bufio.NewReader(in)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return errors.New("this command is started by filex itself, beside a drive")
	}
	var a Attachment
	if err := json.Unmarshal(line, &a); err != nil {
		return err
	}
	if said, _ := r.ReadString('\n'); said == guardOver+"\n" {
		return nil
	}
	for end := time.Now().Add(guardWithin); ; time.Sleep(every) {
		if err = detach(a); err == nil {
			if a.Made {
				_ = os.Remove(a.At) // Only when it is empty
			}
			return nil
		}
		if time.Now().After(end) {
			return err
		}
	}
}
