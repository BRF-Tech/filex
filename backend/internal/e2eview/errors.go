package e2eview

import (
	"errors"
	"io/fs"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
)

// refusal is something this layer will not do. To a file system it is
// "permission denied" (errors.Is(err, fs.ErrPermission)); the sentence says why.
type refusal string

func (r refusal) Error() string        { return string(r) }
func (r refusal) Is(target error) bool { return target == fs.ErrPermission }

// Boundary reports whether an encrypted folder's boundary is the reason: the
// file could be saved on the other side of it, and not moved there.
func (r refusal) Boundary() bool {
	return r == ErrInto || r == ErrOut || r == ErrAcross || r == ErrNested
}

// Nothing was written after any of these.
const (
	// ErrUnknown: the server could not tell whether the folder is encrypted.
	ErrUnknown = refusal("the server could not tell whether this folder is encrypted; nothing was written, try again")
	// ErrNotThere: the folder was unlocked at this path, and the server says no
	// encrypted folder is here now: it was moved, or is not encrypted any more.
	ErrNotThere = refusal("the encrypted folder is not at this place any more; nothing was written")
	// ErrKeyFile: the folder's key file, .filex-e2e.json, is no program's to
	// write, move or delete.
	ErrKeyFile = refusal("this is the name of an encrypted folder's key file")
	// The boundary of an encrypted folder, which the server cannot carry a file
	// across: it has no key (e2e.GuardTransfer).
	ErrInto   = refusal("a file cannot be moved or copied into an encrypted folder: save it there instead")
	ErrOut    = refusal("a file cannot be moved or copied out of its encrypted folder: it would stay encrypted, and nothing outside knows its password")
	ErrAcross = refusal("a file cannot be moved or copied between two encrypted folders: each has its own key")
	ErrNested = refusal("an encrypted folder cannot be put into another one")
)

// Unlocking.
var (
	// ErrNotEncryptedFolder: there is nothing to unlock at the path.
	ErrNotEncryptedFolder = errors.New("this folder is not encrypted")
	// ErrVault: a vault has no files on the server to view.
	ErrVault = errors.New("this is a vault; open it with `filex vault mount`")
)

// LockedError: the path is in an encrypted folder whose password this view was
// not given.
type LockedError struct{ Root string }

func (e *LockedError) Error() string {
	return e.Root + " is an encrypted folder: unlock it with its password first"
}

// Is makes it a "permission denied".
func (e *LockedError) Is(target error) bool { return target == fs.ErrPermission }

// LockedFolder is the folder that has to be unlocked, and whether it was and
// its key has been changed since (KeyChangedError).
func (e *LockedError) LockedFolder() (root string, changed bool) { return e.Root, false }

// KeyChangedError: the folder was unlocked, and its key has been changed
// elsewhere since. What is written now is not written into it before it is
// unlocked with the password it has now.
type KeyChangedError struct{ Root string }

func (e *KeyChangedError) Error() string {
	return "the password of " + e.Root + " was changed on another computer: unlock it with the new one"
}

// Is makes it a "permission denied".
func (e *KeyChangedError) Is(target error) bool { return target == fs.ErrPermission }

// LockedFolder is LockedError's.
func (e *KeyChangedError) LockedFolder() (root string, changed bool) { return e.Root, true }

// FileError is one file of an unlocked folder that cannot be opened. What is
// wrong with it is one of
//
//	e2edecrypt.ErrNotEncrypted  it lies there as it is, readable
//	e2edecrypt.ErrTruncated     it ends too early (also ErrContent)
//	e2edecrypt.ErrFileKey       its key is not this folder's (also ErrContent)
//	e2edecrypt.ErrContent       it is damaged, or a cut 0x01 file
//	*e2edecrypt.UnsupportedError a newer filex wrote it
//
// None of its bytes are handed over.
type FileError struct {
	Remote string
	Err    error
}

func (e *FileError) Error() string { return e.Remote + ": " + e.Err.Error() }
func (e *FileError) Unwrap() error { return e.Err }

func broken(remote string, err error) error {
	var newer *e2edecrypt.UnsupportedError
	if errors.Is(err, e2edecrypt.ErrContent) || errors.Is(err, e2edecrypt.ErrNotEncrypted) || errors.As(err, &newer) {
		return &FileError{Remote: remote, Err: err}
	}
	return err
}

// noSuchFile is the answer for the key file, as the server gives it for a name
// that is not there.
func noSuchFile() error {
	return &cliclient.APIError{Status: 404, Code: "not_found", Message: "no such path"}
}
