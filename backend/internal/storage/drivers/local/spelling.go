package local

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// diskNames answers Driver.held on a host that has no question for it. Most
// disks there tell every spelling apart; a macOS disk does not, nor does a FAT,
// NTFS or SMB volume mounted on Linux, or a folder of a Windows or a macOS
// machine bound into a container.
//
// It asks for the other spelling (storage.OtherSpellings): a disk that does not
// find it tells them apart, and that is one lstat for each part of a path. Only
// when it is found is the folder listed, to see whether both are in it; and for
// a name whose other spelling nothing leads to (storage.MayBeAnother).
type diskNames struct {
	lstat func(string) (fs.FileInfo, error) // nil: os.Lstat

	mu   sync.Mutex
	dirs map[string]dirNames
}

// dirNames are the names of a folder, true while its modification time is mtime.
type dirNames struct {
	mtime time.Time
	names []string // sorted
}

const (
	// settled is how old a modification time has to be before the names read
	// under it are kept: a FAT volume counts in steps of two seconds, and a
	// change in the same step would not be seen.
	settled = 3 * time.Second
	// dirsMost bounds the folders kept; past it all of them are forgotten.
	dirsMost = 1000
)

func (n *diskNames) held(dir, name string) (string, error) {
	lstat := n.lstat
	if lstat == nil {
		lstat = os.Lstat
	}
	if _, err := lstat(filepath.Join(dir, name)); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		// The verb about to run meets the same, and says it in its own words.
		return name, nil //nolint:nilerr // deliberate, see comment
	}
	if !storage.MayBeAnother(name) && !slices.ContainsFunc(storage.OtherSpellings(name), func(other string) bool {
		_, err := lstat(filepath.Join(dir, other))
		return err == nil
	}) {
		return name, nil
	}
	// The names kept first, and then the folder as it is now: a name that is not
	// among the kept ones may have been made since.
	var names []string
	for _, fresh := range []bool{false, true} {
		var err error
		if names, err = n.names(dir, fresh); err != nil {
			return "", err
		}
		if _, exact := slices.BinarySearch(names, name); exact {
			return name, nil
		}
	}
	if _, err := lstat(filepath.Join(dir, name)); errors.Is(err, fs.ErrNotExist) {
		return "", nil // gone since
	}
	for _, c := range names {
		if storage.SameLetters(c, name) {
			return c, nil
		}
	}
	return storage.UnknownName(), nil
}

// names are the names in dir; fresh reads them from the disk whatever is kept.
func (n *diskNames) names(dir string, fresh bool) ([]string, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	n.mu.Lock()
	kept, ok := n.dirs[dir]
	n.mu.Unlock()
	if ok && !fresh && kept.mtime.Equal(info.ModTime()) {
		return kept.names, nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	if time.Since(info.ModTime()) > settled {
		n.mu.Lock()
		if n.dirs == nil || len(n.dirs) >= dirsMost {
			n.dirs = map[string]dirNames{}
		}
		n.dirs[dir] = dirNames{info.ModTime(), names}
		n.mu.Unlock()
	}
	return names, nil
}
