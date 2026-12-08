package s3api_test

// Issue #159: a storage that refuses an object for its size
// (storage.IsTooLarge: the backing store's EntityTooLarge) is answered 400
// EntityTooLarge. It was a 500 InternalError, which a client retries:
// ClickHouse re-sent a multi-gigabyte object to a completion that could never
// succeed.
//
// Break: drop the IsTooLarge case from storageAnswer (names.go) and both
// tests answer 500 InternalError.

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/s3api"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
)

// heldDriver is the local driver with a say in each Write: hold runs first
// and its error, if any, is the write's; nil hands the write to the disk.
type heldDriver struct {
	*local.Driver
	hold func(ctx context.Context) error
}

func (d *heldDriver) Write(ctx context.Context, p string, r io.Reader, size int64) error {
	if d.hold != nil {
		if err := d.hold(ctx); err != nil {
			return err
		}
	}
	return d.Driver.Write(ctx, p, r, size)
}

// heldHarness is the gateway harness, with tweak's say in its Config, and a
// way to serve one storage through a heldDriver.
func heldHarness(t *testing.T, tweak func(*s3api.Config)) (*harness, func(st *model.Storage, hold func(ctx context.Context) error)) {
	t.Helper()
	var mu sync.Mutex
	held := map[int64]storage.Driver{}
	hz := newHarnessCfg(t, false, func(cfg *s3api.Config) {
		if tweak != nil {
			tweak(cfg)
		}
		orig := cfg.Resolver
		cfg.Resolver = func(id int64) (storage.Driver, error) {
			mu.Lock()
			d, ok := held[id]
			mu.Unlock()
			if ok {
				return d, nil
			}
			return orig(id)
		}
	})
	serve := func(st *model.Storage, hold func(ctx context.Context) error) {
		var cfg map[string]any
		if err := json.Unmarshal(st.ConfigJSON, &cfg); err != nil {
			t.Fatalf("storage config: %v", err)
		}
		base := &local.Driver{}
		if err := base.Init(context.Background(), cfg); err != nil {
			t.Fatalf("local driver: %v", err)
		}
		mu.Lock()
		held[st.ID] = &heldDriver{Driver: base, hold: hold}
		mu.Unlock()
	}
	return hz, serve
}

// stageTwoParts uploads an object in the shape every client produces - a
// first part at the 5 MiB minimum, a short last one - and answers the upload
// id, the parts' ETags and the whole object.
func stageTwoParts(t *testing.T, hz *harness, key *protocolauth.IssuedKey, url string) (string, map[int]string, []byte) {
	t.Helper()
	uploadID := initiate(t, hz, key, url)
	first := bytes.Repeat([]byte("a"), 5<<20)
	last := []byte("the short last part")
	etags := map[int]string{}
	for n, body := range map[int][]byte{1: first, 2: last} {
		rec := uploadPart(t, hz, key, url, uploadID, n, body)
		if rec.Code != http.StatusOK {
			t.Fatalf("part %d = %d: %s", n, rec.Code, rec.Body.String())
		}
		sum := md5.Sum(body)
		etags[n] = `"` + hex.EncodeToString(sum[:]) + `"`
	}
	return uploadID, etags, append(append([]byte(nil), first...), last...)
}

// completeRequest is the signed CompleteMultipartUpload for the parts.
func completeRequest(t *testing.T, hz *harness, key *protocolauth.IssuedKey, url, uploadID string, etags map[int]string) *http.Request {
	t.Helper()
	var b strings.Builder
	b.WriteString("<CompleteMultipartUpload>")
	for n := 1; n <= len(etags); n++ {
		fmt.Fprintf(&b, "<Part><PartNumber>%d</PartNumber><ETag>%s</ETag></Part>", n, etags[n])
	}
	b.WriteString("</CompleteMultipartUpload>")
	return signedBody(t, key, http.MethodPost, url+"?uploadId="+uploadID, []byte(b.String()), hz.at)
}

func TestPutObject_StorageSizeLimitIs400EntityTooLarge(t *testing.T) {
	hz, serve := heldHarness(t, nil)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	serve(st, func(context.Context) error {
		return fmt.Errorf("%w: s3: api error EntityTooLarge: Your proposed upload exceeds the maximum allowed size", storage.ErrTooLarge)
	})

	rec := hz.put(t, key, "https://s3.filex.test/main/big.bin", []byte("pretend this is past the store's limit"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec.Body.Bytes()); code != "EntityTooLarge" {
		t.Fatalf("code = %q, want EntityTooLarge: %s", code, rec.Body.String())
	}
}

func TestCompleteMultipartUpload_StorageSizeLimitIs400EntityTooLarge(t *testing.T) {
	hz, serve := heldHarness(t, nil)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	const url = "https://s3.filex.test/main/big.bin"
	uploadID, etags, _ := stageTwoParts(t, hz, key, url)
	serve(st, func(context.Context) error {
		return fmt.Errorf("%w: s3: api error EntityTooLarge", storage.ErrTooLarge)
	})

	rec := recorderFor(hz, completeRequest(t, hz, key, url, uploadID, etags))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("complete = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec.Body.Bytes()); code != "EntityTooLarge" {
		t.Fatalf("code = %q, want EntityTooLarge: %s", code, rec.Body.String())
	}
}
