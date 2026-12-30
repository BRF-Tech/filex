//go:build !windows && !darwin

package osmount

import "context"

// MountSMB: Linux attaches an SMB share only for an administrator, and has FUSE.
func MountSMB(context.Context, SMB) (*Mounted, error) { return nil, ErrNoClient }
