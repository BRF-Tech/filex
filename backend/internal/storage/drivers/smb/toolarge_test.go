package smb

import (
	"io/fs"
	"testing"

	smb2 "github.com/hirochachacha/go-smb2"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// Issue #159: a share that will not hold a file that large answers
// STATUS_FILE_TOO_LARGE. That is a storage size limit, the answer an object
// store's EntityTooLarge is; a full disk (STATUS_DISK_FULL) is not one.
func TestMapErr_FileTooLargeIsStorageTooLarge(t *testing.T) {
	tooLarge := &fs.PathError{Op: "write", Path: `share\big.iso`, Err: &smb2.ResponseError{Code: statusFileTooLarge}}
	if got := mapErr(tooLarge); !storage.IsTooLarge(got) {
		t.Fatalf("mapErr(STATUS_FILE_TOO_LARGE) = %v, want storage.ErrTooLarge", got)
	}
	const statusDiskFull = 0xC000007F
	full := &fs.PathError{Op: "write", Path: `share\big.iso`, Err: &smb2.ResponseError{Code: statusDiskFull}}
	if got := mapErr(full); storage.IsTooLarge(got) {
		t.Fatalf("mapErr(STATUS_DISK_FULL) = %v, read as a size limit", got)
	}
}
