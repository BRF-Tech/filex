package s3api_test

// Issue #159: a CompleteMultipartUpload whose write runs long keeps its
// connection alive (keepalive.go) - 200 and the XML declaration once the write
// has run KeepAlive.After, a space every KeepAlive.Every, then the result or
// an <Error> in the body. A write that ends sooner is answered as before.
//
// Break: call commitUpload inline instead of beside the keep-alive's wait
// (multipart.go) and the LongWrite tests see no byte before the write ends;
// return from wait on the request's cancellation instead of on done and
// ClientGoneStopsTheWrite sees the handler return with the write running.

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/s3api"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// waitCap bounds every wait below: a test that reaches it has failed, it is
// not a timing the product is measured against.
const waitCap = 30 * time.Second

// keepAlive sets the handler's keep-alive timings.
func keepAlive(after, every time.Duration) func(*s3api.Config) {
	return func(c *s3api.Config) { c.CompleteKeepAlive = s3api.KeepAlive{After: after, Every: every} }
}

// liveWriter is a ResponseWriter a test can read while the handler is still
// writing to it, and that says when the handler pushed bytes to the client.
type liveWriter struct {
	header  http.Header
	flushed chan struct{}

	mu     sync.Mutex
	status int
	body   bytes.Buffer
}

func newLiveWriter() *liveWriter {
	return &liveWriter{header: http.Header{}, flushed: make(chan struct{}, 4096)}
}

func (w *liveWriter) Header() http.Header { return w.header }

func (w *liveWriter) WriteHeader(code int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status == 0 {
		w.status = code
	}
}

func (w *liveWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(b)
}

// Flush counts one push to the client; it never blocks the handler.
func (w *liveWriter) Flush() {
	select {
	case w.flushed <- struct{}{}:
	default:
	}
}

func (w *liveWriter) snapshot() (int, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.status, w.body.String()
}

// waitFlushes waits until the handler has pushed to the client n times.
func (w *liveWriter) waitFlushes(t *testing.T, n int) {
	t.Helper()
	deadline := time.After(waitCap)
	for i := 0; i < n; i++ {
		select {
		case <-w.flushed:
		case <-deadline:
			t.Fatalf("the handler pushed %d of %d times to the client", i, n)
		}
	}
}

// serveLive runs the request through the handler in the background and
// answers a channel that closes when the handler has returned.
func serveLive(hz *harness, w http.ResponseWriter, r *http.Request) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		hz.h.ServeHTTP(w, r)
	}()
	return done
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(waitCap):
		t.Fatalf("%s did not happen", what)
	}
}

// release is a gate a held write waits at; opening it twice is harmless, so a
// test can open it in its body and again in its cleanup.
type release struct {
	once sync.Once
	ch   chan struct{}
}

func newRelease(t *testing.T) *release {
	r := &release{ch: make(chan struct{})}
	t.Cleanup(r.open)
	return r
}

func (r *release) open() { r.once.Do(func() { close(r.ch) }) }

// heldUntil holds a write until gate opens (or its request is cancelled),
// then answers fail.
func heldUntil(gate *release, fail error) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		select {
		case <-gate.ch:
			return fail
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// A write that ends before KeepAlive.After is answered exactly as before:
// 200, the XML declaration and the result right after it, no white space.
func TestCompleteMultipartUpload_QuickWriteAnswersAsBefore(t *testing.T) {
	hz, serve := heldHarness(t, keepAlive(time.Hour, time.Hour))
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	const url = "https://s3.filex.test/main/big.bin"
	uploadID, etags, whole := stageTwoParts(t, hz, key, url)
	serve(st, nil)

	rec := recorderFor(hz, completeRequest(t, hz, key, url, uploadID, etags))
	if rec.Code != http.StatusOK {
		t.Fatalf("complete = %d: %s", rec.Code, rec.Body.String())
	}
	if want := xml.Header + "<CompleteMultipartUploadResult"; !strings.HasPrefix(rec.Body.String(), want) {
		t.Fatalf("body starts %q, want %q", head(rec.Body.String()), want)
	}
	assertCompleted(t, hz, st, rec.Body.String(), whole)
}

// A refusal that comes before KeepAlive.After keeps its own status: the
// keep-alive changes nothing for it.
func TestCompleteMultipartUpload_QuickRefusalKeepsItsStatus(t *testing.T) {
	hz, serve := heldHarness(t, keepAlive(time.Hour, time.Hour))
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	const url = "https://s3.filex.test/main/big.bin"
	uploadID, etags, _ := stageTwoParts(t, hz, key, url)
	serve(st, func(context.Context) error { return errors.New("the store broke") })

	rec := recorderFor(hz, completeRequest(t, hz, key, url, uploadID, etags))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("complete = %d, want 500: %s", rec.Code, rec.Body.String())
	}
	if code := errorCode(t, rec.Body.Bytes()); code != "InternalError" {
		t.Fatalf("code = %q, want InternalError: %s", code, rec.Body.String())
	}
}

// A write that runs past KeepAlive.After starts the answer and keeps the
// connection busy with spaces until it ends; then the result follows.
func TestCompleteMultipartUpload_LongWriteKeepsTheConnectionAlive(t *testing.T) {
	hz, serve := heldHarness(t, keepAlive(time.Millisecond, time.Millisecond))
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	const url = "https://s3.filex.test/main/big.bin"
	uploadID, etags, whole := stageTwoParts(t, hz, key, url)
	gate := newRelease(t)
	serve(st, heldUntil(gate, nil))

	w := newLiveWriter()
	done := serveLive(hz, w, completeRequest(t, hz, key, url, uploadID, etags))

	// The write is held, so everything the client has by now went out while
	// it ran: the declaration and at least two spaces.
	w.waitFlushes(t, 3)
	status, sofar := w.snapshot()
	if status != http.StatusOK {
		t.Fatalf("status while the write runs = %d, want 200", status)
	}
	if got := w.Header().Get("Content-Type"); got != "application/xml" {
		t.Errorf("Content-Type = %q, want application/xml", got)
	}
	spaces, ok := strings.CutPrefix(sofar, xml.Header)
	if !ok || len(spaces) < 2 || strings.Trim(spaces, " ") != "" {
		t.Fatalf("while the write runs the client must have the XML declaration and spaces only, got %q", sofar)
	}
	select {
	case <-done:
		t.Fatal("the handler returned while the write was still running")
	default:
	}

	gate.open()
	waitClosed(t, done, "the completion's answer")
	status, body := w.snapshot()
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	rest := strings.TrimLeft(strings.TrimPrefix(body, xml.Header), " ")
	if !strings.HasPrefix(rest, "<CompleteMultipartUploadResult") {
		t.Fatalf("after the spaces the body must be the result, got %q", head(rest))
	}
	assertCompleted(t, hz, st, body, whole)
}

// A write that fails after the answer started reports the failure the way S3
// does: an <Error> in the body of the 200, with the code the status would
// have carried.
func TestCompleteMultipartUpload_LongWriteFailureIsAnErrorInThe200(t *testing.T) {
	hz, serve := heldHarness(t, keepAlive(time.Millisecond, time.Millisecond))
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	const url = "https://s3.filex.test/main/big.bin"
	uploadID, etags, _ := stageTwoParts(t, hz, key, url)
	gate := newRelease(t)
	serve(st, heldUntil(gate, fmt.Errorf("%w: s3: api error EntityTooLarge", storage.ErrTooLarge)))

	w := newLiveWriter()
	done := serveLive(hz, w, completeRequest(t, hz, key, url, uploadID, etags))
	w.waitFlushes(t, 3)
	gate.open()
	waitClosed(t, done, "the completion's answer")

	status, body := w.snapshot()
	if status != http.StatusOK {
		t.Fatalf("status = %d, want the 200 the keep-alive already sent", status)
	}
	rest := strings.TrimLeft(strings.TrimPrefix(body, xml.Header), " ")
	if !strings.HasPrefix(rest, "<Error>") {
		t.Fatalf("after the spaces the body must be an <Error>, got %q", head(rest))
	}
	// SDKs parse the whole body; the declaration and the spaces before the
	// root element must not stop them.
	if code := errorCode(t, []byte(body)); code != "EntityTooLarge" {
		t.Fatalf("code = %q, want EntityTooLarge: %q", code, head(rest))
	}
	if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "big.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a failed completion published the object: %v", err)
	}
}

// A client that hangs up while the write runs cancels the request: the write
// stops, the handler returns only after it has, nothing is published, and the
// staged parts are still there to be completed again.
func TestCompleteMultipartUpload_ClientGoneStopsTheWrite(t *testing.T) {
	hz, serve := heldHarness(t, keepAlive(time.Millisecond, time.Millisecond))
	u := hz.user(t, "s3@example.com", model.RoleUser)
	st := hz.storage(t, "main")
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	const url = "https://s3.filex.test/main/big.bin"
	uploadID, etags, whole := stageTwoParts(t, hz, key, url)

	var mu sync.Mutex
	calls := 0
	writeStarted := make(chan struct{})
	writeEnded := make(chan struct{})
	serve(st, func(ctx context.Context) error {
		mu.Lock()
		calls++
		first := calls == 1
		mu.Unlock()
		if !first {
			return nil // the second completion writes to the disk
		}
		close(writeStarted)
		defer close(writeEnded)
		<-ctx.Done()
		return ctx.Err()
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := newLiveWriter()
	done := serveLive(hz, w, completeRequest(t, hz, key, url, uploadID, etags).WithContext(ctx))
	waitClosed(t, writeStarted, "the storage write's start")
	w.waitFlushes(t, 2)

	cancel() // the client is gone
	waitClosed(t, done, "the handler's return after the client left")
	select {
	case <-writeEnded:
	default:
		t.Fatal("the handler returned with the storage write still running")
	}
	if _, err := os.Stat(filepath.Join(hz.rootOf(t, st), "big.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an abandoned completion published the object: %v", err)
	}

	// The upload is intact: the client completes it again.
	rec := recorderFor(hz, completeRequest(t, hz, key, url, uploadID, etags))
	if rec.Code != http.StatusOK {
		t.Fatalf("second complete = %d: %s", rec.Code, rec.Body.String())
	}
	assertCompleted(t, hz, st, rec.Body.String(), whole)
}

// assertCompleted checks a completion's body names the composite ETag, the
// object on the disk is the parts' bytes, and no staged upload is left.
func assertCompleted(t *testing.T, hz *harness, st *model.Storage, body string, whole []byte) {
	t.Helper()
	var res struct {
		Key  string `xml:"Key"`
		ETag string `xml:"ETag"`
	}
	if err := xml.Unmarshal([]byte(body), &res); err != nil {
		t.Fatalf("the body does not parse as XML: %v: %q", err, head(body))
	}
	if res.Key != "big.bin" || !strings.HasSuffix(strings.Trim(res.ETag, `"`), "-2") {
		t.Errorf("result = %+v, want key big.bin and a composite ETag ending in -2", res)
	}
	got, err := os.ReadFile(filepath.Join(hz.rootOf(t, st), "big.bin"))
	if err != nil {
		t.Fatalf("the object is not on the storage: %v", err)
	}
	if !bytes.Equal(got, whole) {
		t.Errorf("the object is %d bytes, want the parts' %d", len(got), len(whole))
	}
	if n := hz.stagingDirs(t); n != 0 {
		t.Errorf("%d staged uploads left behind", n)
	}
}

// head is the start of a body, for a failure message.
func head(s string) string {
	if len(s) > 120 {
		return s[:120] + "..."
	}
	return s
}
