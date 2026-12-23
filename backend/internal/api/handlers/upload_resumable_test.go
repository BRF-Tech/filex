package handlers_test

// The resumable upload an operating system speaks (upload_resumable.go):
// draft-ietf-httpbis-resumable-upload over a real connection, as a phone's
// background uploader uses it.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

type resumableAnswer struct {
	status  int
	header  http.Header
	body    map[string]any
	interim http.Header // the 104's, nil without one
}

func (a resumableAnswer) offset(t *testing.T) int64 {
	t.Helper()
	n, err := strconv.ParseInt(a.header.Get("Upload-Offset"), 10, 64)
	require.NoError(t, err, "%d %v", a.status, a.header)
	return n
}

// ask sends one request of the protocol. err is the connection's.
func (f *stagedFixture) ask(t *testing.T, method, target string, body io.Reader, size int64, head ...string) (resumableAnswer, error) {
	t.Helper()
	var out resumableAnswer
	ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{
		Got1xxResponse: func(code int, h textproto.MIMEHeader) error {
			if code == 104 {
				out.interim = http.Header(h).Clone()
			}
			return nil
		},
	})
	req, err := http.NewRequestWithContext(ctx, method, f.srv.URL+target, body)
	require.NoError(t, err)
	if body != nil {
		req.ContentLength = size
	}
	for i := 0; i+1 < len(head); i += 2 {
		req.Header.Set(head[i], head[i+1])
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	out.status, out.header = resp.StatusCode, resp.Header
	raw, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(raw, &out.body)
	return out, nil
}

func (f *stagedFixture) must(t *testing.T, method, target string, body []byte, head ...string) resumableAnswer {
	t.Helper()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	a, err := f.ask(t, method, target, rd, int64(len(body)), head...)
	require.NoError(t, err)
	return a
}

func resumableAt(name string, more ...string) string {
	q := url.Values{"path": {"main://"}, "name": {name}}
	for i := 0; i+1 < len(more); i += 2 {
		q.Set(more[i], more[i+1])
	}
	return "/api/files/upload/resumable?" + q.Encode()
}

func declaredSHA(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

// droppedAfter is a body whose connection dies after n bytes.
type droppedAfter struct {
	r io.Reader
	n int64
}

var errDropped = errors.New("the network went away")

func (d *droppedAfter) Read(p []byte) (int, error) {
	if d.n <= 0 {
		// A closed connection takes along what the server has not read yet.
		time.Sleep(500 * time.Millisecond)
		return 0, errDropped
	}
	if int64(len(p)) > d.n {
		p = p[:d.n]
	}
	n, err := d.r.Read(p)
	d.n -= int64(n)
	return n, err
}

func (f *stagedFixture) stored(t *testing.T, a resumableAnswer, name string, want []byte) {
	t.Helper()
	require.Equal(t, http.StatusCreated, a.status, "%v", a.body)
	require.Equal(t, "ok", f.waitForOp(t, num(a.body["op_id"])))
	got, err := os.ReadFile(filepath.Join(f.rootDir, name))
	require.NoError(t, err)
	require.True(t, bytes.Equal(want, got), "the stored file is not the one sent")
	require.Empty(t, stagingDirsOnDisk(t, f.dataDir))
}

func TestResumable_AWholeFileInOneRequest(t *testing.T) {
	f := newStagedFixture(t)
	o := f.must(t, http.MethodOptions, "/api/files/upload/resumable", nil)
	require.Equal(t, http.StatusOK, o.status)
	require.Regexp(t, `^max-size=\d+$`, o.header.Get("Upload-Limit"))
	c := f.must(t, http.MethodGet, "/api/files/capabilities", nil)
	require.Equal(t, "6", c.body["resumable_upload"])

	body := randomBytes(5<<20 + 77)
	for i, v := range []struct{ interop, sends, says, value string }{
		{"6", "Upload-Complete", "Upload-Complete", "?1"},
		{"5", "Upload-Complete", "Upload-Complete", "?1"},
		{"3", "Upload-Incomplete", "Upload-Incomplete", "?0"},
		{"", "Upload-Complete", "Upload-Complete", "?1"},
	} {
		name := "IMG_" + strconv.Itoa(i) + ".heic"
		head := []string{v.sends, v.value}
		if v.interop != "" {
			head = append(head, "Upload-Draft-Interop-Version", v.interop)
		}
		a := f.must(t, http.MethodPost, resumableAt(name, "hash", declaredSHA(body), "expect", "none"), body, head...)
		require.NotNil(t, a.interim, "interop %q was not told it can resume", v.interop)
		require.Equal(t, a.header.Get("Location"), a.interim.Get("Location"))
		require.True(t, strings.HasPrefix(a.interim.Get("Location"), "/api/files/upload/resumable/"))
		require.Equal(t, v.interop, a.interim.Get("Upload-Draft-Interop-Version"))
		require.Equal(t, v.value, a.header.Get(v.says))
		require.EqualValues(t, len(body), a.offset(t))
		f.stored(t, a, name, body)
	}
}

// A client of a version nobody here speaks, or of none, sends a file and gets
// it stored; it is only not told it may resume.
func TestResumable_AnUnknownVersionIsAPlainUpload(t *testing.T) {
	f := newStagedFixture(t)
	a := f.must(t, http.MethodPost, resumableAt("a.bin"), []byte("hello"), "Upload-Draft-Interop-Version", "99", "Upload-Complete", "?1")
	require.Nil(t, a.interim)
	f.stored(t, a, "a.bin", []byte("hello"))
	a = f.must(t, http.MethodPost, resumableAt("b.bin"), []byte("hello"))
	require.Nil(t, a.interim)
	f.stored(t, a, "b.bin", []byte("hello"))
}

func TestResumable_GoesOnFromTheByteItStoppedAt(t *testing.T) {
	f := newStagedFixture(t)
	body := randomBytes(9<<20 + 13)
	v6 := []string{"Upload-Draft-Interop-Version", "6"}
	a, err := f.ask(t, http.MethodPost, resumableAt("VID.mov", "hash", declaredSHA(body), "expect", "none"),
		&droppedAfter{r: bytes.NewReader(body), n: 6 << 20}, int64(len(body)), append(v6, "Upload-Complete", "?1")...)
	require.ErrorIs(t, err, errDropped)
	require.NotNil(t, a.interim)
	loc := a.interim.Get("Location")

	h := f.must(t, http.MethodHead, loc, nil, v6...)
	require.Equal(t, http.StatusNoContent, h.status)
	require.Equal(t, "?0", h.header.Get("Upload-Complete"))
	require.Equal(t, "no-store", h.header.Get("Cache-Control"))
	require.Equal(t, strconv.Itoa(len(body)), h.header.Get("Upload-Length"))
	at := h.offset(t)
	require.Greater(t, at, int64(4<<20), "bytes past the last whole part were thrown away")
	require.LessOrEqual(t, at, int64(6<<20))

	// Dropped once more, then from a wrong place, then to the end.
	_, err = f.ask(t, http.MethodPatch, loc, &droppedAfter{r: bytes.NewReader(body[at:]), n: 1 << 20}, int64(len(body))-at,
		append(v6, "Upload-Complete", "?1", "Upload-Offset", strconv.FormatInt(at, 10), "Content-Type", "application/partial-upload")...)
	require.ErrorIs(t, err, errDropped)
	next := f.must(t, http.MethodHead, loc, nil, v6...).offset(t)
	require.GreaterOrEqual(t, next, at, "the offset went back")
	wrong := f.must(t, http.MethodPatch, loc, body[1:], append(v6, "Upload-Complete", "?1", "Upload-Offset", "1")...)
	require.Equal(t, http.StatusConflict, wrong.status)
	require.Equal(t, next, wrong.offset(t))
	require.EqualValues(t, next, wrong.body["expected-offset"])
	a = f.must(t, http.MethodPatch, loc, body[next:], append(v6, "Upload-Complete", "?1", "Upload-Offset", strconv.FormatInt(next, 10))...)
	require.Equal(t, "?1", a.header.Get("Upload-Complete"))
	f.stored(t, a, "VID.mov", body)
}

// The phone's network changed: its next request arrives while the server
// still waits for the old connection's bytes.
func TestResumable_ANewRequestTakesOverFromADeadConnection(t *testing.T) {
	f := newStagedFixture(t)
	body := randomBytes(3 << 20)
	pr, pw := io.Pipe()
	defer pw.Close()
	loc := make(chan string, 1)
	ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{
		Got1xxResponse: func(code int, h textproto.MIMEHeader) error {
			if code == 104 {
				loc <- h.Get("Location")
			}
			return nil
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.srv.URL+resumableAt("hung.bin"), pr)
	require.NoError(t, err)
	req.ContentLength = int64(len(body))
	req.Header.Set("Upload-Draft-Interop-Version", "6")
	req.Header.Set("Upload-Complete", "?1")
	go func() {
		if resp, err := f.client.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()
	_, err = pw.Write(body[:1<<20])
	require.NoError(t, err)
	at := <-loc

	begun := time.Now()
	h := f.must(t, http.MethodHead, at, nil, "Upload-Draft-Interop-Version", "6")
	require.Less(t, time.Since(begun), 5*time.Second)
	off := h.offset(t)
	a := f.must(t, http.MethodPatch, at, body[off:], "Upload-Draft-Interop-Version", "6", "Upload-Complete", "?1",
		"Upload-Offset", strconv.FormatInt(off, 10))
	f.stored(t, a, "hung.bin", body)
}

// hangUpStore ends the client's connection once all its bytes are in, and goes
// on when the server has noticed.
type hangUpStore struct {
	db.Store
	hangUp  func()
	request context.Context // the one that brings the last bytes
	noticed atomic.Bool
}

func (s *hangUpStore) GetStagedUpload(ctx context.Context, id string) (*model.StagedUpload, error) {
	if s.hangUp != nil && s.request == nil {
		s.request = ctx
	}
	return s.Store.GetStagedUpload(ctx, id)
}

func (s *hangUpStore) UpdateStagedUploadProgress(ctx context.Context, id string, received int64) error {
	if s.hangUp != nil {
		s.hangUp()
		select {
		case <-s.request.Done():
			s.noticed.Store(true)
		case <-time.After(10 * time.Second):
		}
	}
	return s.Store.UpdateStagedUploadProgress(ctx, id, received)
}

// A phone that loses its network, or is locked, right after its last byte has
// sent the whole file: nothing comes back to finish it, so it is kept.
func TestResumable_AClientGoneAfterItsLastByteSentTheFile(t *testing.T) {
	st := &hangUpStore{}
	f := newStagedFixtureWith(t, func(d *api.Deps) {
		st.Store = d.Store
		d.Store = st
	})
	body := randomBytes(300 << 10)
	a := f.must(t, http.MethodPost, resumableAt("gone.jpg"), body[:1000],
		"Upload-Complete", "?0", "Upload-Length", strconv.Itoa(len(body)))
	require.Equal(t, http.StatusCreated, a.status, "%v", a.body)

	ctx, hangUp := context.WithCancel(context.Background())
	defer hangUp()
	st.hangUp = hangUp
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, f.srv.URL+a.header.Get("Location"), bytes.NewReader(body[1000:]))
	require.NoError(t, err)
	req.Header.Set("Upload-Complete", "?1")
	req.Header.Set("Upload-Offset", "1000")
	_, err = f.client.Do(req)
	require.ErrorIs(t, err, context.Canceled, "the client was still there")

	require.Eventually(t, func() bool {
		got, err := os.ReadFile(filepath.Join(f.rootDir, "gone.jpg"))
		return err == nil && bytes.Equal(body, got)
	}, 15*time.Second, 50*time.Millisecond, "the whole file arrived and was not kept")
	require.True(t, st.noticed.Load(), "the server never saw the connection close: this proves nothing")
}

func TestResumable_AFileInSeveralRequestsOfAnySize(t *testing.T) {
	f := newStagedFixture(t)
	body := randomBytes(5<<20 + 1)
	a := f.must(t, http.MethodPost, resumableAt("cut.bin"), body[:100], "Upload-Draft-Interop-Version", "3",
		"Upload-Incomplete", "?1", "Upload-Length", strconv.Itoa(len(body)))
	require.Equal(t, http.StatusCreated, a.status, "%v", a.body)
	require.Equal(t, "?1", a.header.Get("Upload-Incomplete"))
	require.EqualValues(t, 100, a.offset(t))
	loc := a.header.Get("Location")
	a = f.must(t, http.MethodPatch, loc, body[100:5<<20], "Upload-Draft-Interop-Version", "3", "Upload-Incomplete", "?1", "Upload-Offset", "100")
	require.Equal(t, http.StatusCreated, a.status, "%v", a.body)
	require.EqualValues(t, 5<<20, a.offset(t))
	over := f.must(t, http.MethodPatch, loc, body[:9], "Upload-Draft-Interop-Version", "3", "Upload-Offset", strconv.Itoa(5<<20))
	require.Equal(t, http.StatusBadRequest, over.status)
	a = f.must(t, http.MethodPatch, loc, body[5<<20:], "Upload-Draft-Interop-Version", "3", "Upload-Offset", strconv.Itoa(5<<20))
	require.Equal(t, "?0", a.header.Get("Upload-Incomplete"))
	f.stored(t, a, "cut.bin", body)
}

func TestResumable_AnEmptyFile(t *testing.T) {
	f := newStagedFixture(t)
	a := f.must(t, http.MethodPost, resumableAt("empty.txt"), []byte{}, "Upload-Complete", "?1", "Upload-Length", "0")
	f.stored(t, a, "empty.txt", []byte{})
}

func TestResumable_RefusalsKeepNothing(t *testing.T) {
	f := newStagedFixture(t)
	body := []byte("the photo")
	first := f.must(t, http.MethodPost, resumableAt("a.jpg", "expect", "none"), body, "Upload-Complete", "?1")
	f.stored(t, first, "a.jpg", body)

	// The name is taken: told before a byte is sent, so a file is never replaced.
	a := f.must(t, http.MethodPost, resumableAt("a.jpg", "expect", "none"), []byte("another"), "Upload-Complete", "?1")
	require.Equal(t, http.StatusPreconditionFailed, a.status)
	require.Equal(t, "PRECONDITION_FAILED", a.body["code"])
	require.Nil(t, a.interim)
	// Taken while the bytes were arriving: the commit asks again.
	a = f.must(t, http.MethodPost, resumableAt("late.jpg", "expect", "none"), body[:4], "Upload-Complete", "?0", "Upload-Length", "9")
	require.Equal(t, http.StatusCreated, a.status, "%v", a.body)
	mid := f.must(t, http.MethodPost, resumableAt("late.jpg"), []byte("came first"), "Upload-Complete", "?1")
	require.Equal(t, http.StatusCreated, mid.status)
	require.Equal(t, "ok", f.waitForOp(t, num(mid.body["op_id"])))
	a = f.must(t, http.MethodPatch, a.header.Get("Location"), body[4:], "Upload-Complete", "?1", "Upload-Offset", "4")
	require.Equal(t, http.StatusPreconditionFailed, a.status)
	got, err := os.ReadFile(filepath.Join(f.rootDir, "late.jpg"))
	require.NoError(t, err)
	require.Equal(t, "came first", string(got))

	a = f.must(t, http.MethodPost, resumableAt("bad.jpg", "hash", declaredSHA([]byte("other"))), body, "Upload-Complete", "?1")
	require.Equal(t, http.StatusUnprocessableEntity, a.status)
	a = f.must(t, http.MethodPost, resumableAt("x.jpg"), body, "Upload-Complete", "?0")
	require.Equal(t, http.StatusLengthRequired, a.status, "no length of the whole file")
	a = f.must(t, http.MethodPost, resumableAt("x.jpg"), body, "Upload-Complete", "?1", "Upload-Length", "3")
	require.Equal(t, http.StatusBadRequest, a.status)
	require.Empty(t, stagingDirsOnDisk(t, f.dataDir), "a refused upload stayed in staging")
}

func TestResumable_Cancel(t *testing.T) {
	f := newStagedFixture(t)
	a := f.must(t, http.MethodPost, resumableAt("x.bin"), []byte("abc"), "Upload-Complete", "?0", "Upload-Length", "9")
	loc := a.header.Get("Location")
	require.Equal(t, http.StatusNoContent, f.must(t, http.MethodDelete, loc, nil).status)
	require.Equal(t, http.StatusNotFound, f.must(t, http.MethodHead, loc, nil).status)
	require.Equal(t, http.StatusNotFound, f.must(t, http.MethodPatch, loc, []byte("d"), "Upload-Offset", "3").status)
	require.Empty(t, stagingDirsOnDisk(t, f.dataDir))
}

// Another person's upload is one that does not exist, and a key held to a
// folder neither starts nor drives one outside it. A body that is a JSON
// object is a file here, not a request.
func TestResumable_WhoseUploadItIs(t *testing.T) {
	f := newMTFix(t, true)
	a, _ := phoneAppKey(t, f, f.UserA, "read,write")
	b, _ := phoneAppKey(t, f, f.UserB, "read,write")
	folder, _ := phoneAppKey(t, f, f.UserA, "read,write,root:"+f.StA.Name+"://blog")
	readOnly, _ := phoneAppKey(t, f, f.UserA, "read")
	ask := func(key, method, target, body string, head ...string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, f.URL+target, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("X-Filex-Token", key)
		req.Header.Set("Upload-Draft-Interop-Version", "6")
		for i := 0; i+1 < len(head); i += 2 {
			req.Header.Set(head[i], head[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp
	}
	at := func(dir string) string {
		return "/api/files/upload/resumable?name=x.json&path=" + url.QueryEscape(f.StA.Name+"://"+dir)
	}
	const file = `{"path":"elsewhere"}`
	resp := ask(a, http.MethodPost, at(""), file[:5], "Upload-Complete", "?0", "Upload-Length", strconv.Itoa(len(file)))
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	loc := resp.Header.Get("Location")
	for name, c := range map[string]struct {
		key  string
		want int
	}{"another person": {b, 404}, "a folder's key": {folder, 403}, "a key that does not write": {readOnly, 403}} {
		require.Equal(t, c.want, ask(c.key, http.MethodHead, loc, "").StatusCode, name)
		require.Equal(t, c.want, ask(c.key, http.MethodPatch, loc, file[5:], "Upload-Offset", "5").StatusCode, name)
		require.Equal(t, c.want, ask(c.key, http.MethodDelete, loc, "").StatusCode, name)
	}
	require.Equal(t, http.StatusForbidden, ask(folder, http.MethodPost, at("elsewhere"), file, "Upload-Complete", "?1").StatusCode)
	require.Equal(t, http.StatusForbidden, ask(readOnly, http.MethodPost, at(""), file, "Upload-Complete", "?1").StatusCode)
	id := strings.TrimPrefix(loc, "/api/files/upload/resumable/")
	row, err := f.Store.GetStagedUpload(context.Background(), id)
	require.NoError(t, err)
	require.Equal(t, model.StagedUploadStaging, row.State)
}
