package update

import (
	"cmp"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// backupInfix stands between the binary's name and the version in the name of
// the copy an update leaves: filex.bak-0.76.0.
const backupInfix = ".bak-"

// releaseVersion is the version of a release as those copies carry it.
//
// ⚠ Nothing may follow it. "filex.bak-0.7.5-before-the-move" parses as a
// pre-release and is somebody's own copy.
var releaseVersion = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+$`)

// pruneBackups deletes the oldest copies of exePath that updates left beside
// it, so that keep of them stay, made included: the copy the update that has
// just succeeded made, which is never deleted. keep below 1 keeps them all.
//
// Only a regular file called <binary>.bak-<x.y.z> is ever looked at: not a
// link, not a folder, not the .old-<version> of Windows (replaceBinary), not a
// database snapshot.
func pruneBackups(exePath, made string, keep int) (removed []string, err error) {
	if keep < 1 {
		return nil, nil
	}
	dir, prefix := filepath.Dir(exePath), filepath.Base(exePath)+backupInfix
	// By name and not by a pattern: a folder may be called "tools [x]".
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	type copied struct {
		path string
		at   time.Time
		v    Version
	}
	var older []copied
	for _, e := range entries {
		ver, ok := strings.CutPrefix(e.Name(), prefix)
		path := filepath.Join(dir, e.Name())
		if !ok || path == made || !e.Type().IsRegular() || !releaseVersion.MatchString(ver) {
			continue
		}
		v, perr := ParseVersion(ver)
		info, ierr := e.Info()
		if perr != nil || ierr != nil {
			continue
		}
		older = append(older, copied{path, info.ModTime(), v})
	}
	// The newest first: by when the copy was made, so that a downgrade does not
	// make the version it came from the one worth keeping for ever.
	slices.SortFunc(older, func(a, b copied) int {
		return cmp.Or(b.at.Compare(a.at), b.v.Compare(a.v))
	})
	for _, c := range older[min(keep-1, len(older)):] {
		if rerr := os.Remove(c.path); rerr != nil {
			err = errors.Join(err, rerr)
			continue
		}
		removed = append(removed, c.path)
	}
	return removed, err
}

// keepBackups is pruneBackups after an update. What it cannot delete is no
// reason to call the update failed.
func (s *Service) keepBackups(exePath, made string) {
	removed, err := pruneBackups(exePath, made, s.cfg.KeepBackups)
	if len(removed) > 0 {
		slog.Info("older copies of the filex binary deleted", "kept", s.cfg.KeepBackups, "deleted", removed)
	}
	if err != nil {
		slog.Warn("could not delete older copies of the filex binary", "err", err)
	}
}

// keepBinary copies the binary in place to made before it is replaced, and
// reports whether made holds it.
//
// ⚠ pending: an earlier update is installed and this process still runs the
// version before it. The copy under this version's name is then the program
// that runs; the one in place was never started, and copied over it would take
// the only version known to work away.
func keepBinary(exePath, made string, pending bool) bool {
	if pending {
		if fi, err := os.Lstat(made); err == nil && fi.Mode().IsRegular() {
			return true
		}
	}
	if err := copyFile(exePath, made); err != nil {
		slog.Warn("could not keep a backup of the current binary", "err", err)
		return false
	}
	return true
}
