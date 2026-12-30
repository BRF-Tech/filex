package model

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"strings"

	"github.com/brf-tech/filex/backend/internal/leafname"
)

// FileLock is one row of file_locks (migration 00155, internal/filelock): who
// has a file open for editing, whatever they took the lock with. It is live
// while LeaseMs is in the future; a row that is not is kept for a day, to tell
// its holder how the lock was lost.
//
// Every time is Unix milliseconds in an integer column, as in VaultLock.
type FileLock struct {
	ID int64
	// StorageID and Rel are what is locked: the storage's id, never its name,
	// and the clean path in it ("" = the storage itself). PathHash is
	// FileLockHash of the path, what every question asks by.
	StorageID int64
	PathHash  string
	Rel       string
	// Infinite: a folder's lock that covers everything below it.
	Infinite bool
	Rev      int64
	// TokenHash is the hex SHA-256 of the token; the token is not stored.
	TokenHash string
	// HolderUserID is 0 for a lock whose holder is not known (one carried
	// over from the lock file of an older filex).
	HolderUserID int64
	HolderName   string
	// Client is what took it (webdav, mount, ...); Label its own word for
	// itself, a computer's name, shown to the holder alone. Device tells two
	// computers of one name apart: random, made once on each.
	Client   string
	Label    string
	Device   string
	OwnerXML string
	// DurationMs is how long the lock lasts without a renewal.
	DurationMs int64
	TakenMs    int64
	LeaseMs    int64
	// EndedReason and EndedBy say how a lock ended that did not run out.
	EndedReason string
	EndedBy     string
}

// FileLockHash is how a path is asked for in file_locks: `a\b` and `a/b` may be
// one file on the storage, and are one place to a lock.
func FileLockHash(rel string) string {
	sum := sha256.Sum256([]byte(lockPlace(rel)))
	return hex.EncodeToString(sum[:])
}

func lockPlace(rel string) string {
	if other, two := leafname.OtherReading(rel); two {
		return strings.Trim(path.Clean("/"+other), "/")
	}
	return rel
}

// PathBelow reports whether rel is strictly below dir ("" = the storage).
func PathBelow(rel, dir string) bool {
	if dir == "" {
		return rel != ""
	}
	return strings.HasPrefix(rel, dir+"/")
}

// FileLockInTheWay reports whether a lock on root (covering everything below
// it when rootInfinite) stands in the way of one on rel: the same path, a
// folder's lock above it, or - when the new one is to cover what is below rel
// - any lock below it.
func FileLockInTheWay(root string, rootInfinite bool, rel string, infinite bool) bool {
	root, rel = lockPlace(root), lockPlace(rel)
	return root == rel || (rootInfinite && PathBelow(rel, root)) || (infinite && PathBelow(root, rel))
}
