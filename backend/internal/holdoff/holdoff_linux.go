package holdoff

import (
	"io"
	"os/exec"
	"time"
)

func open(func()) system { return &inhibitor{} }

// inhibitor is a systemd-inhibit that runs for as long as a shutdown is to
// wait. The command under it ends with its stdin, and so with this process,
// however that ends.
type inhibitor struct {
	stop func()
}

func (i *inhibitor) set(why string) error {
	i.close()
	if why == "" {
		return nil
	}
	tool, err := exec.LookPath("systemd-inhibit")
	if err != nil {
		return err
	}
	cmd := exec.Command(tool, "--what=shutdown", "--mode=block", "--who=filex", "--why="+why, "cat")
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	cmd.Stdout = io.Discard
	if err := cmd.Start(); err != nil {
		return err
	}
	over := make(chan error, 1)
	go func() { over <- cmd.Wait() }()
	select {
	case err := <-over: // no systemd-logind, or the person may not
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return err
	case <-time.After(refusedWithin):
	}
	i.stop = func() {
		_ = in.Close()
		select {
		case <-over:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-over
		}
	}
	return nil
}

// refusedWithin is how long a refusal takes to show.
const refusedWithin = 300 * time.Millisecond

func (i *inhibitor) close() {
	if i.stop != nil {
		i.stop()
		i.stop = nil
	}
}
