package importer

import "sync/atomic"

// Switches are the administrator's two settings about imports, in force at
// once when they are saved (instancesettings import.enabled and
// import.allow_private).
type Switches struct {
	off          atomic.Bool
	allowPrivate atomic.Bool
	loopback     atomic.Bool
}

// SetEnabled turns imports on or off for everybody.
func (s *Switches) SetEnabled(on bool) { s.off.Store(!on) }

// Enabled: people may import. True until something says otherwise.
func (s *Switches) Enabled() bool { return s == nil || !s.off.Load() }

// SetAllowPrivate lets a source be on the internal network, and plain http.
func (s *Switches) SetAllowPrivate(on bool) { s.allowPrivate.Store(on) }

// SetLoopback lets a source be on this machine. Tests only.
func (s *Switches) SetLoopback(on bool) { s.loopback.Store(on) }

// Rules are the switches as a request is held to them.
func (s *Switches) Rules() Rules {
	if s == nil {
		return Rules{}
	}
	return Rules{AllowPrivate: s.allowPrivate.Load(), Loopback: s.loopback.Load()}
}
