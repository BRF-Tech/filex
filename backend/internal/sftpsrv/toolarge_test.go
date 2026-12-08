package sftpsrv_test

// A file larger than the storage takes (storage.IsTooLarge: an object store's
// EntityTooLarge, a FAT32 disk's 4 GiB) is the client's to change. SFTP v3
// has no status for it, so it is SSH_FX_FAILURE with a status message that
// says why - it was a bare "failure", which WinSCP and rclone read as a fault
// to retry, sending the whole file again (task #425, issue #159).
//
// Break: drop the IsTooLarge case from mapStorageErr (handlers.go) and the
// message is "failure".

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pkg/sftp"

	"github.com/brf-tech/filex/backend/internal/sftpsrv"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
)

// sizeLimitedDriver is the local disk with a store's size limit in front of
// it: a write over limit is refused as the S3 driver refuses one, the store's
// own words kept beside storage.ErrTooLarge.
type sizeLimitedDriver struct {
	*local.Driver
	limit int64
}

func (d sizeLimitedDriver) Write(ctx context.Context, p string, r io.Reader, size int64) error {
	if size > d.limit {
		return fmt.Errorf("%w: s3: api error EntityTooLarge: Your proposed upload exceeds the maximum allowed size", storage.ErrTooLarge)
	}
	return d.Driver.Write(ctx, p, r, size)
}

func TestFileLargerThanTheStorageTakesSaysSo(t *testing.T) {
	hz := newHarnessCfg(t, func(c *sftpsrv.Config) {
		inner := c.Resolver
		c.Resolver = func(id int64) (storage.Driver, error) {
			d, err := inner(id)
			if err != nil {
				return nil, err
			}
			return sizeLimitedDriver{Driver: d.(*local.Driver), limit: 8}, nil
		}
	})
	hz.user(t, "sftp@example.com")
	st := hz.storage(t, "main")
	cl := hz.mustDial(t, "sftp@example.com", testPassword)

	if err := putFile(cl, "/main/small.txt", "small"); err != nil {
		t.Fatalf("a file the storage takes was refused: %v", err)
	}
	err := putFile(cl, "/main/big.bin", "more than eight bytes")
	if err == nil {
		t.Fatal("a file larger than the storage takes was accepted")
	}
	var se *sftp.StatusError
	if !errors.As(err, &se) || se.FxCode() != sftp.ErrSSHFxFailure {
		t.Fatalf("err = %v, want SSH_FX_FAILURE", err)
	}
	if msg := err.Error(); !strings.Contains(msg, "larger than this storage takes") || strings.Contains(msg, "EntityTooLarge") {
		t.Fatalf("the status message = %q, want the reason in filex's words", msg)
	}
	if _, serr := os.Stat(filepath.Join(hz.rootOf(t, st), "big.bin")); !os.IsNotExist(serr) {
		t.Fatalf("the refused file landed on the storage: %v", serr)
	}
}
