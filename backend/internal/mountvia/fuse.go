package mountvia

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/oslitter"
	"github.com/brf-tech/filex/backend/internal/osmount"
)

// Driver is the FUSE face: mountfs's own binding to FUSE on Linux and to
// WinFsp on Windows.
type Driver struct{}

func (Driver) Name() string { return FUSE }

func (Driver) Attach(_ context.Context, req Request) (Mount, error) {
	at, done, err := driverPlace(req)
	if err != nil {
		return nil, err
	}
	srv, err := mountfs.Mount(req.FS, at, req.Debug)
	if err != nil {
		done()
		if hint := osmount.WhyNoFUSE(at); hint != "" && !errors.Is(err, mountfs.ErrUnsupported) {
			err = fmt.Errorf("%w - %s", err, hint)
		}
		return nil, err
	}
	return &driverMount{fs: req.FS, srv: srv, at: at, done: done, made: req.Mountpoint == ""}, nil
}

// driverPlace answers where to mount.
//
// ⚠⚠ The two systems want opposite things: on Linux the folder must be there,
// a Windows drive letter must not.
func driverPlace(req Request) (at string, done func(), err error) {
	at, done = req.Mountpoint, func() {}
	if runtime.GOOS != "windows" {
		return osmount.Folder(at, osmount.DrivesHome, req.Label)
	}
	if at == "" {
		if at = osmount.FreeDriveLetter(); at == "" {
			return "", nil, osmount.ErrNoLetter
		}
		return at, done, nil
	}
	if osmount.IsDriveLetter(at) {
		return at, done, nil // attach has seen that it is free
	}
	info, err := os.Stat(at)
	if err != nil {
		return "", nil, fmt.Errorf("mountpoint %s: %w", at, err)
	}
	if !info.IsDir() {
		return "", nil, fmt.Errorf("mountpoint %s is not a directory", at)
	}
	return at, done, nil
}

type driverMount struct {
	fs   *mountfs.FS
	srv  *mountfs.Server
	at   string
	done func()
	made bool
}

func (m *driverMount) Path() string {
	if osmount.IsDriveLetter(m.at) {
		return m.at + `\`
	}
	if abs, err := filepath.Abs(m.at); err == nil {
		return abs
	}
	return m.at
}

func (m *driverMount) Where() string      { return m.at }
func (m *driverMount) LeavesCopies() bool { return false }

func (m *driverMount) Litter() *oslitter.Store { return m.fs.Litter() }

// Left: Windows drops a WinFsp drive with its process, and Linux keeps a dead
// one.
func (m *driverMount) Left() osmount.Attachment {
	if runtime.GOOS == "windows" {
		return osmount.Attachment{}
	}
	return osmount.FUSEAttachment(m.Path(), m.made)
}

func (m *driverMount) Wait() {
	m.srv.Wait()
	m.done()
}

func (m *driverMount) Unmount() error { return m.srv.Unmount() }
