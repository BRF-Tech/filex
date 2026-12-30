//go:build linux

package readableplace

import (
	"os"
	"path/filepath"

	"github.com/brf-tech/filex/backend/internal/netfs"
)

func check(dir, real string, tree bool) []found {
	if b, err := readMountinfo(); err == nil {
		out := judge(dir, real, parseMountinfo(string(b)), tree, false)
		if len(out) == 0 || out[0].kind != Unknown {
			return out
		}
	}
	// A sandbox may keep the list from us (a snap), and in a chroot it does
	// not name what the root is on. A file system with somebody behind it is
	// then one we cannot tell from a drive of filex.
	at := real
	for up := filepath.Dir(at); up != at; at, up = up, filepath.Dir(up) {
		if _, err := os.Lstat(at); err == nil || !os.IsNotExist(err) {
			break
		}
	}
	info, err := netfs.Probe(at)
	if err == nil {
		switch info.Type {
		case "FUSE", "SMB", "SMB2", "CIFS":
		default:
			return nil
		}
	}
	return []found{{path: dir, at: real, kind: Unknown, from: info.Type}}
}
