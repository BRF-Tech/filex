package smbserve

import (
	"errors"
	"os"
	"time"

	"github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"
)

// What a Share answers beyond os.ErrNotExist, os.ErrExist and os.ErrPermission
// when it cannot do what was asked. Each is told to the client as the status of
// its own; anything else is "it did not work".
var (
	ErrInUse    = errors.New("smbserve: the file is in use")
	ErrNoSpace  = errors.New("smbserve: no space left")
	ErrTooLarge = errors.New("smbserve: the file is too large")
	ErrBadName  = errors.New("smbserve: the name cannot be used")
	ErrStale    = errors.New("smbserve: the file is another one by now")
	ErrNotEmpty = errors.New("smbserve: the folder is not empty")
	ErrReadOnly = errors.New("smbserve: nothing can be changed here")
)

// FileInfo describes a file or folder.
type FileInfo struct {
	Name    string
	Size    int64
	IsDir   bool
	ModTime time.Time
}

// File is an open file. Access is positional, and several requests run on one
// file at the same time.
type File interface {
	ReadAt(b []byte, off int64) (int, error)
	WriteAt(b []byte, off int64) (int, error)
	Truncate(size int64) error
	// Sync puts what was written where the file lives.
	Sync() error
	// Close may take minutes: it is where a file is uploaded. Its error is the
	// client's answer to its CLOSE.
	Close() error
	// Stat is the file as this open sees it.
	Stat() FileInfo
}

// Share is the folder that is served. Paths are relative to it, with forward
// slashes and no leading one; "" is the folder itself. No component is ever
// empty, "." or "..", or holds a slash, a backslash or a NUL.
//
// Open gets os.O_RDONLY or os.O_RDWR, with os.O_TRUNC to empty the file.
// Create makes a file nothing was at a moment ago, open for reading and
// writing.
type Share interface {
	// Name is what the client opens, as \\localhost\Name.
	Name() string
	ReadOnly() bool

	Stat(path string) (FileInfo, error)
	ReadDir(path string) ([]FileInfo, error)
	Open(path string, flag int) (File, error)
	Create(path string) (File, error)
	Mkdir(path string) error
	Remove(path string) error
	Rename(oldPath, newPath string) error
	// Usage returns the total and free bytes the user should see.
	Usage() (total, free uint64)
}

// statusOf maps a Share's error to a status.
func statusOf(err error) uint32 {
	switch {
	case err == nil:
		return wire.StatusOK
	case errors.Is(err, os.ErrNotExist):
		return wire.StatusObjectNameNotFound
	case errors.Is(err, os.ErrExist):
		return wire.StatusObjectNameCollision
	case errors.Is(err, os.ErrPermission):
		return wire.StatusAccessDenied
	case errors.Is(err, ErrReadOnly):
		return wire.StatusMediaWriteProtected
	case errors.Is(err, ErrInUse):
		return wire.StatusSharingViolation
	case errors.Is(err, ErrNoSpace):
		return wire.StatusDiskFull
	case errors.Is(err, ErrTooLarge):
		return wire.StatusFileTooLarge
	case errors.Is(err, ErrBadName):
		return wire.StatusObjectNameInvalid
	case errors.Is(err, ErrStale):
		return wire.StatusFileInvalid
	case errors.Is(err, ErrNotEmpty):
		return wire.StatusDirectoryNotEmpty
	}
	return wire.StatusUnsuccessful
}

func isMissing(err error) bool { return errors.Is(err, os.ErrNotExist) }
