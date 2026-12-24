package s3api_test

// A failure of the server's own is answered as AWS S3 answers one: 500
// InternalError, AWS's words and a request id - never the error's text. The
// text used to go out word for word, and a driver's error names the
// storage's place on the server's disk and, for a key confined to a folder
// (chroot), the folder the key exists to hide (task #425). The text goes to
// the log, under the request id the client was given, so the id a client
// reports finds the line.
//
// Break: put err.Error() back as the message in list.go's lister.run branch
// (or the preserve answers' message in write.go / multipart.go) and the
// bodies name the storage root and the chroot folder.

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/s3api"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// diskSaysNo is the cause every faked server failure carries: it must reach
// the log and never the client.
var diskSaysNo = errors.New("the disk said no")

// listFailDriver is the local disk whose listings fail as a disk does: a
// *fs.PathError naming the folder on the server's disk.
type listFailDriver struct {
	*local.Driver
	root string
}

func (d listFailDriver) List(_ context.Context, dir string) ([]storage.Object, error) {
	return nil, &fs.PathError{Op: "open", Path: filepath.Join(d.root, filepath.FromSlash(dir)), Err: diskSaysNo}
}

// syncBuffer is a log sink the handler may write to from any goroutine.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// captureLog sends the default logger to a buffer for the test's length.
func captureLog(t *testing.T) *syncBuffer {
	t.Helper()
	sink := &syncBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(sink, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return sink
}

// s3Error is an S3 error body.
type s3Error struct {
	Code      string `xml:"Code"`
	Message   string `xml:"Message"`
	RequestID string `xml:"RequestId"`
}

func parseS3Error(t *testing.T, body []byte) s3Error {
	t.Helper()
	var e s3Error
	if err := xml.Unmarshal(body, &e); err != nil {
		t.Fatalf("the error body does not parse: %v: %q", err, body)
	}
	return e
}

// assertHidden checks an internal failure's answer: the code, no word of the
// cause, the server's disk or the chroot folder, and a request id that is
// the header's and the log line's.
func assertHidden(t *testing.T, rec *httptest.ResponseRecorder, log *syncBuffer, status int, code string, hidden ...string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d: %s", rec.Code, status, rec.Body.String())
	}
	e := parseS3Error(t, rec.Body.Bytes())
	if e.Code != code {
		t.Errorf("code = %q, want %q", e.Code, code)
	}
	body := rec.Body.String()
	for _, h := range append(hidden, diskSaysNo.Error()) {
		if h != "" && strings.Contains(body, h) {
			t.Errorf("the answer carries %q: %s", h, body)
		}
		// A Windows path goes out with either separator.
		if s := filepath.ToSlash(h); h != "" && strings.Contains(body, s) {
			t.Errorf("the answer carries %q: %s", s, body)
		}
	}
	id := rec.Header().Get("x-amz-request-id")
	if id == "" || e.RequestID != id {
		t.Fatalf("request id: header %q, body %q - want the same, not empty", id, e.RequestID)
	}
	found := false
	for _, line := range strings.Split(log.String(), "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil || rec["request_id"] != id {
			continue
		}
		if strings.Contains(line, diskSaysNo.Error()) {
			found = true
		}
	}
	if !found {
		t.Errorf("no log line carries request id %q and the cause; log:\n%s", id, log.String())
	}
}

// keyCase is one of the two keys every check is made with.
type keyCase struct {
	name   string
	chroot string // the folder a chrooted key is confined to; "" for none
}

var internalKeyCases = []keyCase{{"plain key", ""}, {"chrooted key", "apps/rating"}}

func (c keyCase) issue(t *testing.T, hz *harness, u *model.User) *protocolauth.IssuedKey {
	if c.chroot == "" {
		return hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	}
	return chrootedKey(t, hz, u, "main", c.chroot)
}

func TestListFailureNamesNoPath(t *testing.T) {
	for _, c := range internalKeyCases {
		t.Run(c.name, func(t *testing.T) {
			log := captureLog(t)
			var root string
			hz := newHarnessCfg(t, false, func(cfg *s3api.Config) {
				orig := cfg.Resolver
				cfg.Resolver = func(id int64) (storage.Driver, error) {
					d, err := orig(id)
					if err != nil {
						return nil, err
					}
					return listFailDriver{Driver: d.(*local.Driver), root: root}, nil
				}
			})
			u := hz.user(t, "s3@example.com", model.RoleUser)
			st := hz.storage(t, "main")
			root = hz.rootOf(t, st)
			if c.chroot != "" {
				if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(c.chroot)), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			key := c.issue(t, hz, u)

			rec := hz.do(t, key, http.MethodGet, "https://s3.filex.test/main?list-type=2&prefix=&delimiter=/")
			assertHidden(t, rec, log, http.StatusInternalServerError, "InternalError", root, c.chroot)
			if e := parseS3Error(t, rec.Body.Bytes()); e.Message != "We encountered an internal error. Please try again." {
				t.Errorf("message = %q, want AWS's own", e.Message)
			}
		})
	}
}

// The version snapshot a write takes of what it replaces failed: 503, and
// the guard's words - which name the server's disk - stay in the log. The
// same for a PUT and for a multipart completion.
func TestPreserveFailureNamesNoPath(t *testing.T) {
	for _, c := range internalKeyCases {
		t.Run(c.name, func(t *testing.T) {
			log := captureLog(t)
			hz := newHarness(t, false)
			u := hz.user(t, "s3@example.com", model.RoleUser)
			st := hz.storage(t, "main")
			root := hz.rootOf(t, st)
			writehook.ConfigureOverwriteGuard(func(_ context.Context, _ int64, rel string) error {
				return &fs.PathError{Op: "open", Path: filepath.Join(root, ".versions", filepath.FromSlash(rel)), Err: diskSaysNo}
			})
			t.Cleanup(func() { writehook.ConfigureOverwriteGuard(nil) })
			key := c.issue(t, hz, u)

			put := hz.put(t, key, "https://s3.filex.test/main/docs/report.txt", []byte("bytes"))
			assertHidden(t, put, log, http.StatusServiceUnavailable, "ServiceUnavailable", root, c.chroot)

			const url = "https://s3.filex.test/main/big.bin"
			uploadID, etags, _ := stageTwoParts(t, hz, key, url)
			done := recorderFor(hz, completeRequest(t, hz, key, url, uploadID, etags))
			assertHidden(t, done, log, http.StatusServiceUnavailable, "ServiceUnavailable", root, c.chroot)
		})
	}
}

// A request id the client sent is the one its answer and the log carry, so
// a client's own trace id finds the server's line.
func TestClientRequestIDIsEchoed(t *testing.T) {
	log := captureLog(t)
	var root string
	hz := newHarnessCfg(t, false, func(cfg *s3api.Config) {
		orig := cfg.Resolver
		cfg.Resolver = func(id int64) (storage.Driver, error) {
			d, err := orig(id)
			if err != nil {
				return nil, err
			}
			return listFailDriver{Driver: d.(*local.Driver), root: root}, nil
		}
	})
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	root = hz.rootOf(t, st)
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})

	req := signed(t, key, http.MethodGet, "https://s3.filex.test/main?list-type=2", hz.at)
	req.Header.Set("X-Amz-Request-Id", "client-trace-42")
	rec := recorderFor(hz, req)
	assertHidden(t, rec, log, http.StatusInternalServerError, "InternalError", root)
	if got := rec.Header().Get("x-amz-request-id"); got != "client-trace-42" {
		t.Fatalf("x-amz-request-id = %q, want the client's own", got)
	}
}

// namingDriver lists one more entry, which the disk could not describe.
type namingDriver struct {
	*local.Driver
	kind storage.ObjectKind
}

func (d namingDriver) List(ctx context.Context, dir string) ([]storage.Object, error) {
	objs, err := d.Driver.List(ctx, dir)
	if strings.Trim(dir, "/") == "" {
		objs = append(objs, storage.Object{Path: "mnt", Name: "mnt", Kind: d.kind,
			Metadata: map[string]string{storage.MetaUnanswered: diskSaysNo.Error()}})
	}
	return objs, err
}

// A key whose size is not known is not listed as an empty object, and not left
// out either: a mirror believes both. A folder is only named with a delimiter,
// and is listed so.
func TestListAnEntryTheStorageCannotDescribe(t *testing.T) {
	log := captureLog(t)
	for kind, want := range map[storage.ObjectKind]int{storage.KindFile: http.StatusInternalServerError, storage.KindDirectory: http.StatusOK} {
		var root string
		hz := newHarnessCfg(t, false, func(cfg *s3api.Config) {
			orig := cfg.Resolver
			cfg.Resolver = func(id int64) (storage.Driver, error) {
				d, err := orig(id)
				if err != nil {
					return nil, err
				}
				return namingDriver{Driver: d.(*local.Driver), kind: kind}, nil
			}
		})
		u := hz.user(t, "s3@example.com", model.RoleUser)
		root = hz.rootOf(t, hz.storage(t, "main"))
		key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
		rec := hz.do(t, key, http.MethodGet, "https://s3.filex.test/main?list-type=2&prefix=&delimiter=/")
		if want != http.StatusOK {
			assertHidden(t, rec, log, want, "InternalError", root)
			continue
		}
		if rec.Code != want || !strings.Contains(rec.Body.String(), "<Prefix>mnt/</Prefix>") {
			t.Errorf("%s: %d %s", kind, rec.Code, rec.Body.String())
		}
	}
}
