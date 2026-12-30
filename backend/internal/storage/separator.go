package storage

import (
	"fmt"
	"path"
	"strings"

	"github.com/brf-tech/filex/backend/internal/leafname"
)

// OnePath refuses a path with a backslash in it, for a driver whose storage
// reads one as a separator (a local folder on a Windows host, an SMB share).
// It is called by every verb, before the storage is asked anything.
//
// A path has one separator in filex, `/`. No file on such a storage can have a
// backslash in its name, so a path with one names nothing there.
//
// The refusal is both "not there" (for a question) and a name no door accepts
// (leafname, for a write), so each caller answers it as it answers those.
func OnePath(paths ...string) error {
	for _, p := range paths {
		if strings.Contains(p, `\`) {
			return fmt.Errorf("%w: %w", &leafname.Error{Name: path.Base(p), Reason: leafname.Separator}, ErrNotFound)
		}
	}
	return nil
}

// StaysUnder refuses a path that leaves its folder when a backslash in it is
// read as a separator, for a driver that hands its paths to a server: whether
// that server reads one so is not known here. It is called by every verb,
// before the server is asked anything. Any other path with a backslash goes
// through: on most servers it is a name.
//
// A `..` between slashes is resolved by the drivers themselves, below the root.
func StaysUnder(paths ...string) error {
	for _, p := range paths {
		if leafname.LeavesByBackslash(path.Clean("/" + p)) {
			return fmt.Errorf("%w: %w", &leafname.Error{Name: path.Base(p), Reason: leafname.Separator}, ErrNotFound)
		}
	}
	return nil
}
