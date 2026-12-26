package smb

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	smb2 "github.com/hirochachacha/go-smb2"

	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// onePath refuses a path no name on a share is part of: a backslash separates
// there (storage.OnePath), and a colon names a stream of a file.
func onePath(paths ...string) error {
	if err := storage.OnePath(paths...); err != nil {
		return err
	}
	for _, p := range paths {
		if strings.Contains(p, ":") {
			return fmt.Errorf("%w: %w", &leafname.Error{Name: path.Base(p), Reason: leafname.Host}, storage.ErrNotFound)
		}
	}
	return nil
}

// An SMB server does not tell one letter case from another, and may find a file
// by a second, short name. The protocol has no question for the name it holds,
// so the folder is listed (storage.Listed).

// there refuses a path that does not name what is on the share as the share
// holds it: another spelling is not there.
func (d *Driver) there(ctx context.Context, p string) error {
	return storage.NotThere(d.target(ctx, p))
}

// target is there for a path that is written to: another spelling of what is on
// the share is storage.ErrOtherSpelling.
func (d *Driver) target(ctx context.Context, p string) error {
	if err := onePath(p); err != nil {
		return err
	}
	return storage.AsHeld(ctx, p, d.names.Held)
}

// bothEnds is there for src and target for dst. A dst that is src itself under
// another letter case is let through: the rename changes the case.
func (d *Driver) bothEnds(ctx context.Context, src, dst string) error {
	if err := onePath(src, dst); err != nil {
		return err // before the server is asked anything
	}
	if err := d.there(ctx, src); err != nil {
		return err
	}
	err := d.target(ctx, dst)
	if errors.Is(err, storage.ErrOtherSpelling) {
		a, b := path.Clean("/"+src), path.Clean("/"+dst)
		if path.Dir(a) == path.Dir(b) && strings.EqualFold(path.Base(a), path.Base(b)) {
			return nil
		}
	}
	return err
}

func (d *Driver) listNames(ctx context.Context, dir string) ([]string, error) {
	var entries []os.FileInfo
	if err := d.run(ctx, readWork, func(fs *smb2.Share) error {
		var err error
		entries, err = fs.ReadDir(d.join(dir))
		return err
	}); err != nil {
		return nil, err
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names, nil
}

func (d *Driver) found(ctx context.Context, p string) (bool, error) {
	err := d.run(ctx, readWork, func(fs *smb2.Share) error {
		_, err := fs.Stat(d.join(p))
		return err
	})
	if errors.Is(err, storage.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}
