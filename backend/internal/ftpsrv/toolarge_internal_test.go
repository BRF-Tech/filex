package ftpsrv

import (
	"errors"
	"fmt"
	iofs "io/fs"
	"strings"
	"syscall"
	"testing"

	ftpserver "github.com/fclairamb/ftpserverlib"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// Issue #159: a file larger than the storage takes is answered 552 (the
// library's ErrStorageExceeded), whichever driver refused it, and the reply
// carries none of the driver's words - they name the server's own disk.
func TestMapStorageErr_TooLargeIs552(t *testing.T) {
	for name, err := range map[string]error{
		"a driver's size refusal": fmt.Errorf("%w: s3: api error EntityTooLarge", storage.ErrTooLarge),
		"a local disk's EFBIG":    &iofs.PathError{Op: "write", Path: "/srv/storage-root/big.iso", Err: syscall.EFBIG},
	} {
		t.Run(name, func(t *testing.T) {
			got := mapStorageErr(err)
			if !errors.Is(got, ftpserver.ErrStorageExceeded) {
				t.Fatalf("mapStorageErr(%v) = %v, want ftpserver.ErrStorageExceeded (552)", err, got)
			}
			if strings.Contains(got.Error(), "/srv/") || strings.Contains(got.Error(), "EntityTooLarge") {
				t.Errorf("the reply carries the driver's words: %q", got.Error())
			}
		})
	}
}
