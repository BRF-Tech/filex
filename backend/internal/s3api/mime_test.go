package s3api_test

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/s3api"
	"github.com/brf-tech/filex/backend/internal/storage"
)

type mimeCapture struct {
	mu  sync.Mutex
	got []string
}

func (c *mimeCapture) add(mime string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = append(c.got, mime)
}

func (c *mimeCapture) snapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.got...)
}

// recordingDriver carries the write paths through to the harness's local
// driver while recording the content type FileX hands the writer.
type recordingDriver struct {
	storage.Driver
	cap *mimeCapture
}

func (d *recordingDriver) Write(ctx context.Context, path string, r io.Reader, size int64) error {
	w, ok := d.Driver.(storage.Writer)
	if !ok {
		return storage.ErrUnsupported
	}
	return w.Write(ctx, path, r, size)
}

func (d *recordingDriver) WriteWithMime(ctx context.Context, path string, r io.Reader, size int64, mime string) error {
	d.cap.add(mime)
	w, ok := d.Driver.(storage.Writer)
	if !ok {
		return storage.ErrUnsupported
	}
	return storage.WriteWithMime(ctx, w, path, r, size, mime)
}

func signedHeaders(t *testing.T, key *protocolauth.IssuedKey, method, url string, body []byte, headers map[string]string, at time.Time) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.ContentLength = int64(len(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	hash := sha256Hex(body)
	req.Header.Set("X-Amz-Content-Sha256", hash)
	s := v4.NewSigner(func(o *v4.SignerOptions) { o.DisableURIPathEscaping = true })
	creds := aws.Credentials{AccessKeyID: key.Key.AccessKeyID, SecretAccessKey: key.Secret}
	if err := s.SignHTTP(context.Background(), creds, req, hash, "s3", "us-east-1", at); err != nil {
		t.Fatalf("sign: %v", err)
	}
	srv := httptest.NewRequest(method, req.URL.String(), bytes.NewReader(body))
	srv.Host = req.URL.Host
	srv.ContentLength = int64(len(body))
	for k, vs := range req.Header {
		for _, v := range vs {
			srv.Header.Add(k, v)
		}
	}
	return srv
}

// The content type a client declares must reach the backing writer on both
// upload shapes, and a multipart upload must use the type from Create, not
// the one Complete happens to leave off.
func TestWritePassesContentTypeToDriver(t *testing.T) {
	cap := &mimeCapture{}
	hz := newHarnessCfg(t, false, func(cfg *s3api.Config) {
		base := cfg.Resolver
		cfg.Resolver = func(id int64) (storage.Driver, error) {
			drv, err := base(id)
			if err != nil {
				return nil, err
			}
			return &recordingDriver{Driver: drv, cap: cap}, nil
		}
	})
	u := hz.user(t, "s3@example.com", model.RoleUser)
	hz.storage(t, "main")
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})

	putURL := "https://s3.filex.test/main/lesson.bin"
	rec := recorderFor(hz, signedHeaders(t, key, http.MethodPut, putURL,
		[]byte("lesson"), map[string]string{"Content-Type": "text/html; charset=utf-8"}, hz.at))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d: %s", rec.Code, rec.Body.String())
	}

	mpURL := "https://s3.filex.test/main/video.bin"
	create := recorderFor(hz, signedHeaders(t, key, http.MethodPost, mpURL+"?uploads",
		nil, map[string]string{"Content-Type": "video/mp4"}, hz.at))
	if create.Code != http.StatusOK {
		t.Fatalf("CreateMultipartUpload = %d: %s", create.Code, create.Body.String())
	}
	var initiated struct {
		UploadID string `xml:"UploadId"`
	}
	if err := xml.Unmarshal(create.Body.Bytes(), &initiated); err != nil || initiated.UploadID == "" {
		t.Fatalf("parse upload id: %v", err)
	}
	part := uploadPart(t, hz, key, mpURL, initiated.UploadID, 1, []byte("video bytes"))
	if part.Code != http.StatusOK {
		t.Fatalf("UploadPart = %d: %s", part.Code, part.Body.String())
	}
	done := complete(t, hz, key, mpURL, initiated.UploadID, map[int]string{1: part.Header().Get("ETag")})
	if done.Code != http.StatusOK {
		t.Fatalf("CompleteMultipartUpload = %d: %s", done.Code, done.Body.String())
	}

	got := cap.snapshot()
	if len(got) != 2 || got[0] != "text/html; charset=utf-8" || got[1] != "video/mp4" {
		t.Fatalf("content types passed to writer = %q, want [text/html; charset=utf-8 video/mp4]", got)
	}
}

// A file-backed storage cannot keep a MIME metadata of its own. The type the
// writer declared lives in the catalogue row and must still answer a read
// rather than the bytes sniff (here plain text under a .bin key).
func TestPutToFileBackedStorageKeepsDeclaredContentType(t *testing.T) {
	hz := newHarness(t, false)
	u := hz.user(t, "s3@example.com", model.RoleUser)
	hz.storage(t, "main")
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	url := "https://s3.filex.test/main/lesson.bin"
	body := []byte("plain lesson bytes")
	declared := "text/html; charset=utf-8"

	put := recorderFor(hz, signedHeaders(t, key, http.MethodPut, url, body,
		map[string]string{"Content-Type": declared}, hz.at))
	if put.Code != http.StatusOK {
		t.Fatalf("PUT = %d: %s", put.Code, put.Body.String())
	}
	got := hz.do(t, key, http.MethodGet, url)
	if got.Code != http.StatusOK || got.Body.String() != string(body) {
		t.Fatalf("GET = %d %q", got.Code, got.Body.String())
	}
	if ct := got.Header().Get("Content-Type"); ct != declared {
		t.Fatalf("GET Content-Type = %q, want the declared %q", ct, declared)
	}
}
