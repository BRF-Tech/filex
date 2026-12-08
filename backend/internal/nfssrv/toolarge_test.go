package nfssrv_test

// A file larger than the storage takes (storage.IsTooLarge: an object store's
// EntityTooLarge, a FAT32 disk's 4 GiB) is NFS3ERR_FBIG, "file too large",
// the status NFSv3 has for exactly this. It was NFS3ERR_IO, which a client
// reads as a disk fault and retries (task #425, issue #159).
//
// Break: drop the IsTooLarge case from mapErr (fs.go) and the write answers
// NFS3ERR_IO.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	nfsclient "github.com/willscott/go-nfs-client/nfs"

	"github.com/brf-tech/filex/backend/internal/nfssrv"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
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

func TestFileLargerThanTheStorageTakesIsFBIG(t *testing.T) {
	hz := newHarnessCfg(t, func(c *nfssrv.Config) {
		inner := c.Resolver
		c.Resolver = func(id int64) (storage.Driver, error) {
			d, err := inner(id)
			if err != nil {
				return nil, err
			}
			return sizeLimitedDriver{Driver: d.(*local.Driver), limit: 8}, nil
		}
	})
	u := hz.user(t, "nfs@example.com")
	st := hz.storage(t, "main")
	target := hz.mustMount(t, hz.export(t, u, protocolauth.IssueExportRequest{Storage: "main"}))

	wr, err := target.OpenFile("/big.bin", 0o644)
	if err != nil {
		t.Fatalf("openfile: %v", err)
	}
	// As with the quota (TestQuotaIsEnforcedBeforeTheBytesLand), which call
	// carries the refusal is the library's scheduling, not filex's.
	_, writeErr := wr.Write(bytes.Repeat([]byte("x"), 4096))
	closeErr := wr.Close()
	if nfsStatus(writeErr) != nfsclient.NFS3ErrFBig && nfsStatus(closeErr) != nfsclient.NFS3ErrFBig {
		t.Fatalf("write = %v, close = %v; want NFS3ERR_FBIG", writeErr, closeErr)
	}
	if fi, err := os.Stat(filepath.Join(hz.rootOf(t, st), "big.bin")); err == nil && fi.Size() > 0 {
		t.Fatalf("the refused bytes landed (%d bytes on disk)", fi.Size())
	}
}
