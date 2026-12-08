package dav

// A file larger than the storage takes (storage.IsTooLarge: an object store's
// EntityTooLarge, a WebDAV server's 413, a FAT32 disk's 4 GiB) is the client's
// to change, and the answer has to say so: 413 with words that say why. It
// was the 405 x/net/webdav gives a failed PUT - "uploads are not allowed
// here" - and a COPY's 500, which a client retries with the whole file each
// time (task #425, issue #159).
//
// Break: drop the IsTooLarge case from noteMapErr (refusal.go) and the PUT
// answers 405, the COPY 500.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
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

// sizeLimitedHarness is the /dav harness with a way to serve one storage
// through a sizeLimitedDriver.
func sizeLimitedHarness(t *testing.T) (*harness, func(st *model.Storage, limit int64)) {
	t.Helper()
	var mu sync.Mutex
	limited := map[int64]storage.Driver{}
	ha := newHarnessWith(t, func(s db.Store) db.Store { return s }, func(cfg *Config) {
		orig := cfg.Resolver
		cfg.Resolver = func(id int64) (storage.Driver, error) {
			mu.Lock()
			d, ok := limited[id]
			mu.Unlock()
			if ok {
				return d, nil
			}
			return orig(id)
		}
	})
	limit := func(st *model.Storage, n int64) {
		cfg := map[string]any{}
		require.NoError(t, json.Unmarshal(st.ConfigJSON, &cfg))
		base := &local.Driver{}
		require.NoError(t, base.Init(context.Background(), cfg))
		mu.Lock()
		limited[st.ID] = sizeLimitedDriver{Driver: base, limit: n}
		mu.Unlock()
	}
	return ha, limit
}

func TestDav_FileLargerThanTheStorageTakesIs413(t *testing.T) {
	ha, limit := sizeLimitedHarness(t)
	st := ha.addStorage(t, "depo", false, false)
	limit(st, 8)
	srv := hnServer(t, ha)

	status, msg := hnDo(t, srv, http.MethodPut, hnPath("depo", "small.txt"), ha.adminEmail, ha.adminPass, "small", nil)
	require.Equal(t, http.StatusCreated, status, "a file the storage takes: %s", msg)

	for _, c := range []struct {
		method, path, body string
		hdr                map[string]string
	}{
		{http.MethodPut, hnPath("depo", "big.bin"), "more than eight bytes", nil},
		{"COPY", hnPath("depo", "small.txt"), "", map[string]string{"Destination": srv.URL + hnPath("depo", "copy.txt")}},
	} {
		if c.method == "COPY" {
			// The copy is the big file now: the storage takes the small one
			// as it is, and refuses a copy of the big one.
			require.NoError(t, os.WriteFile(filepath.Join(ha.storageRoot(t, st), "small.txt"), []byte("more than eight bytes"), 0o644))
		}
		status, msg := hnDo(t, srv, c.method, c.path, ha.adminEmail, ha.adminPass, c.body, c.hdr)
		assert.Equal(t, http.StatusRequestEntityTooLarge, status, "%s over the storage's limit: %s", c.method, msg)
		assert.Contains(t, msg, "larger than this storage takes", "%s: the answer does not say why", c.method)
		assert.NotContains(t, msg, "EntityTooLarge", "%s: the store's own words reached the client", c.method)
	}
	for _, name := range []string{"big.bin", "copy.txt"} {
		_, err := os.Stat(filepath.Join(ha.storageRoot(t, st), name))
		assert.True(t, os.IsNotExist(err), "%s landed on the storage: %v", name, err)
	}
}
