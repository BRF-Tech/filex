//go:build !windows && !darwin && !linux

package osmount

import "context"

// MountDAV has nothing to ask here.
func MountDAV(context.Context, DAV) (*Mounted, error) { return nil, ErrNoClient }

// DAVFileLimit is the largest file the system opens over WebDAV, 0: no limit.
func DAVFileLimit() int64 { return 0 }

// DAVLeavesCopies: see dav_windows.go.
const DAVLeavesCopies = false
