package cliclient

import (
	"context"
	"errors"

	"github.com/brf-tech/filex/backend/internal/syspath"
)

// ErrE2EUnknown: the server could not tell whether the folder is encrypted, so
// neither can KeyFile.
var ErrE2EUnknown = errors.New("cliclient: the server could not tell whether the folder is encrypted")

// KeyFile is the entry of an end-to-end encrypted folder's key file, for a
// caller that COPIES what a listing names: l is remote's listing, and the
// server leaves the key file out of it. (nil, nil) when remote is no encrypted
// folder - a folder inside one has none of its own.
//
// The listing is written for people, who would only see a file that is not
// theirs to touch. A copy without it cannot be opened by anyone. It is asked
// for here rather than listed by the server, so that a copy is whole from a
// server that is not upgraded too.
func (c *Client) KeyFile(ctx context.Context, remote string, l *ListResult) (*ListEntry, error) {
	if !l.E2E {
		if l.E2EUnknown {
			return nil, ErrE2EUnknown
		}
		return nil, nil
	}
	for _, f := range l.Files {
		if f.Basename == syspath.E2EKeyFile {
			return nil, nil // this server lists it
		}
	}
	rp, err := ParseRemotePath(remote)
	if err != nil {
		return nil, err
	}
	at := rp.Join(syspath.E2EKeyFile)
	v, err := c.Version(ctx, at.String())
	if err != nil {
		return nil, err
	}
	e := &ListEntry{Path: at.String(), Basename: syspath.E2EKeyFile, Type: "file", Size: v.Size}
	if !v.ModTime.IsZero() {
		e.LastModified = v.ModTime.UnixMilli()
	}
	return e, nil
}
