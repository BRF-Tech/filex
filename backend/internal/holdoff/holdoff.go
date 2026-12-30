// Package holdoff has the computer's shutdown wait for a command of filex that
// is not done, as far as the system lets a program ask for that.
//
// Windows stops, says which program it waits for and why, and lets the person
// shut down anyway. Linux with systemd refuses a shutdown asked for from the
// desktop or by `systemctl` while it is on, and says who holds it; an
// administrator can shut down anyway. macOS asks only programs with a window:
// there the desktop app does this itself.
//
// ⚠ It is a warning and no guarantee: nothing holds off a power cut, a forced
// shutdown or a closed session on every system.
package holdoff

import "sync"

// Hold is one command's say in it.
type Hold struct {
	mu  sync.Mutex
	why string
	sys system
}

// system is what one operating system has for it. The caller serialises.
type system interface {
	set(why string) error // "" lets go
	close()
}

// New prepares one. ended is called when the session ends in spite of it, or
// with nothing to wait for: Windows tells a program with a window nothing else.
func New(ended func()) *Hold { return &Hold{sys: open(ended)} }

// Set has a shutdown wait, and why is what the person is told. "" ends that. An
// error is that the system does not do it, and is no reason to stop.
func (h *Hold) Set(why string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sys == nil || why == h.why {
		return nil
	}
	if err := h.sys.set(why); err != nil {
		return err
	}
	h.why = why
	return nil
}

// Close ends it.
func (h *Hold) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sys != nil {
		h.sys.close()
		h.sys = nil
	}
}
