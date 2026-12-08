package storage

import (
	"errors"
	"syscall"
)

// ErrTooLarge is a driver's "this object is larger than I take", for a driver
// whose backend does not answer with the operating system's errno: an object
// store's EntityTooLarge, a WebDAV server's 413, an FTP server's 552, an SMB
// server's STATUS_FILE_TOO_LARGE. A local disk answers syscall.EFBIG (a FAT32
// or exFAT card past its file-size limit, a process past RLIMIT_FSIZE) and
// need not wrap it.
//
// A driver keeps the store's own error beside it (`fmt.Errorf("%w: %w",
// storage.ErrTooLarge, err)`), so the log still says what the store said.
var ErrTooLarge = errors.New("storage: the object is larger than this storage takes")

// IsTooLarge reports a write the storage refused because of the object's
// size: the ONE place that question is answered, whichever driver refused.
//
// ⚠ Every door answers it as a permanent refusal of this request - S3 400
// EntityTooLarge, the explorer 413, FTP 552 - never as a 500. A 500 reads to
// a client as "the server broke, try again": issue #159's client retried a
// completion that could never succeed, re-sending gigabytes every time.
//
// It is not the per-user quota (quota.Service, answered before the bytes
// move) and not a full disk (Space, space.go): those change when files go,
// this one does not.
func IsTooLarge(err error) bool {
	return err != nil && (errors.Is(err, ErrTooLarge) || errors.Is(err, syscall.EFBIG))
}
