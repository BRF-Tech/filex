//go:build !linux && !windows

package mountfs

import "runtime"

// Everything that is neither Linux nor Windows.
//
// ⚠⚠ This is a REFUSAL, not a stub that pretends. A FUSE mount on macOS needs
// macFUSE, whose licence since 4.0 forbids automated download or installation
// "in the context of commercial software" - so filex cannot ship or fetch it.
// The drive is connected without a driver there, by the system's own network
// client (internal/mountvia: --via smb, --via dav).

// Server is the platform-independent shape; nothing constructs one here.
type Server struct{}

func (s *Server) Wait()              {}
func (s *Server) Unmount() error     { return nil }
func (s *Server) Mountpoint() string { return "" }

// noDriver is ErrUnsupported with the way that works here.
type noDriver struct{}

func (noDriver) Error() string {
	return "there is no file system driver filex can use on " + runtime.GOOS + "; leave --via out, or name dav"
}

func (noDriver) Is(err error) bool { return err == ErrUnsupported }

// Mount refuses.
func Mount(_ *FS, _ string, _ bool) (*Server, error) { return nil, noDriver{} }
