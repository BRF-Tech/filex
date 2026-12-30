//go:build !linux

package mountsmb

import "github.com/brf-tech/filex/backend/internal/osmount"

var liveClient = osmount.MountSMB
