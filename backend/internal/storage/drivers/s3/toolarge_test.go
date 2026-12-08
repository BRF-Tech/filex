package s3

// Issue #159: the backing store refused an object for its size
// (EntityTooLarge) and filex answered its client 500 InternalError, which the
// client took for a fault that may pass and retried without end. The driver
// now says storage.ErrTooLarge, the one size answer every door knows.
//
// Break: drop the sizeRefusal call from policy.operation (resilience.go) and
// every IsTooLarge assertion below fails - the error is the SDK's own.

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// sizeLimitedStore is an S3 store, in process (an http.RoundTripper, no socket), that
// refuses any upload body longer than limit - the way a store refuses a single
// PUT past its ceiling, or a part past its part limit.
type sizeLimitedStore struct {
	limit int64
	// bare413 answers the refusal as a gateway in front of a store does: 413
	// and no S3 error body.
	bare413 bool
	// denied answers every upload 403 AccessDenied instead: a refusal that
	// has nothing to do with size.
	denied bool

	mu      sync.Mutex
	aborted int
}

func (s *sizeLimitedStore) RoundTrip(r *http.Request) (*http.Response, error) {
	var n int64
	if r.Body != nil {
		n, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
	}
	q := r.URL.Query()
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case r.Method == http.MethodPost && q.Has("uploads"):
		return storeAnswer(r, http.StatusOK, `<InitiateMultipartUploadResult><Bucket>b</Bucket><Key>k</Key><UploadId>up-1</UploadId></InitiateMultipartUploadResult>`), nil
	case r.Method == http.MethodDelete && q.Get("uploadId") != "":
		s.aborted++
		return storeAnswer(r, http.StatusNoContent, ""), nil
	case r.Method == http.MethodPut && s.denied:
		return storeAnswer(r, http.StatusForbidden, `<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`), nil
	case r.Method == http.MethodPut && n > s.limit && s.bare413:
		return storeAnswer(r, http.StatusRequestEntityTooLarge, ""), nil
	case r.Method == http.MethodPut && n > s.limit:
		return storeAnswer(r, http.StatusBadRequest, `<?xml version="1.0" encoding="UTF-8"?>`+
			`<Error><Code>EntityTooLarge</Code><Message>Your proposed upload exceeds the maximum allowed size</Message></Error>`), nil
	case r.Method == http.MethodPut:
		resp := storeAnswer(r, http.StatusOK, "")
		resp.Header.Set("ETag", `"etag"`)
		return resp, nil
	case r.Method == http.MethodPost && q.Get("uploadId") != "":
		return storeAnswer(r, http.StatusOK, `<CompleteMultipartUploadResult><ETag>"whole"</ETag></CompleteMultipartUploadResult>`), nil
	}
	return storeAnswer(r, http.StatusNotImplemented, ""), nil
}

func storeAnswer(r *http.Request, status int, body string) *http.Response {
	h := http.Header{}
	if body != "" {
		h.Set("Content-Type", "application/xml")
	}
	return &http.Response{
		StatusCode:    status,
		Status:        http.StatusText(status),
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        h,
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       r,
	}
}

// sizeLimitedDriver is a driver over store with the middlewares Init installs
// (policy.apiOption), so the error a caller sees is the one production sees.
func sizeLimitedDriver(t *testing.T, store *sizeLimitedStore) *Driver {
	t.Helper()
	p := defaultPolicy()
	awsCfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("auto"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("fake", "fake", "")),
	)
	require.NoError(t, err)
	const endpoint = "http://s3.filex.invalid"
	d := &Driver{bucket: "b", region: "auto", endpoint: endpoint, pathStyle: true, policy: p}
	d.client = s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
		o.HTTPClient = &http.Client{Transport: store}
		o.Retryer = newRetryer(p)
		o.RetryMaxAttempts = 0
		o.APIOptions = append(o.APIOptions, p.apiOption(endpoint))
	})
	return d
}

func TestWrite_StoreSizeRefusalIsStorageTooLarge(t *testing.T) {
	d := sizeLimitedDriver(t, &sizeLimitedStore{limit: 1 << 20})

	body := bytes.Repeat([]byte("x"), 2<<20)
	err := d.Write(context.Background(), "big.bin", bytes.NewReader(body), int64(len(body)))
	require.Error(t, err)
	assert.True(t, storage.IsTooLarge(err), "the store's EntityTooLarge must read as storage.ErrTooLarge: %v", err)
	assert.Contains(t, err.Error(), "EntityTooLarge", "the store's own words stay in the error, for the log")
}

// A gateway in front of the store refuses with a bare 413 and no S3 body.
func TestWrite_Bare413IsStorageTooLarge(t *testing.T) {
	d := sizeLimitedDriver(t, &sizeLimitedStore{limit: 1 << 20, bare413: true})

	body := bytes.Repeat([]byte("x"), 2<<20)
	err := d.Write(context.Background(), "big.bin", bytes.NewReader(body), int64(len(body)))
	require.Error(t, err)
	assert.True(t, storage.IsTooLarge(err), "a 413 must read as storage.ErrTooLarge: %v", err)
}

// A part the store refuses for its size fails the write the same way, and the
// half-finished upload on the store is aborted.
func TestWrite_PartSizeRefusalIsStorageTooLargeAndAborts(t *testing.T) {
	store := &sizeLimitedStore{limit: 1 << 20}
	d := sizeLimitedDriver(t, store)
	d.maxSinglePutBytes = 4 << 20

	body := bytes.Repeat([]byte("p"), 12<<20)
	err := d.Write(context.Background(), "parts.bin", bytes.NewReader(body), int64(len(body)))
	require.Error(t, err)
	assert.True(t, storage.IsTooLarge(err), "a part refused for its size must read as storage.ErrTooLarge: %v", err)

	store.mu.Lock()
	defer store.mu.Unlock()
	assert.Equal(t, 1, store.aborted, "the store's half-finished upload is aborted")
}

// A refusal that has nothing to do with size stays what it was.
func TestWrite_OtherRefusalIsNotTooLarge(t *testing.T) {
	d := sizeLimitedDriver(t, &sizeLimitedStore{limit: 1 << 20, denied: true})

	err := d.Write(context.Background(), "small.bin", bytes.NewReader([]byte("x")), 1)
	require.Error(t, err)
	assert.False(t, storage.IsTooLarge(err), "AccessDenied is not a size limit: %v", err)
}
