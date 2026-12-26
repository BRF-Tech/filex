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
