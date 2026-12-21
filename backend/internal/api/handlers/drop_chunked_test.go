package handlers_test

// A file request's upload in parts (handlers/drop_chunked.go, task #538): the
// page sends a drop larger than one part through the staged protocol's parts,
// bound to the link, so a proxy that caps a request body no longer stops it.
//
// Everything here goes through the whole router and a real staging area, a
// real ops worker and a local driver (stagedFixture): the assertions are on
// what a visitor is answered and on what lands, never on calls.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/captcha"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// ── a proxy that caps a request body ────────────────────────────────────────

// bodyCapProxy stands in for a reverse proxy in front of filex that caps a
// request body: Cloudflare's 100 MB, an nginx `client_max_body_size`, a Caddy
// `request_body max_size`. A body over the limit is answered 413 by the proxy
// and filex never sees it - what GitHub #196 measured. It remembers the
// largest body it let through.
type bodyCapProxy struct {
	srv     *httptest.Server
	limit   int64
	largest atomic.Int64
}

func newBodyCapProxy(t *testing.T, target string, limit int64) *bodyCapProxy {
	t.Helper()
	u, err := url.Parse(target)
	require.NoError(t, err)
	rp := httputil.NewSingleHostReverseProxy(u)
	p := &bodyCapProxy{limit: limit}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if int64(len(body)) > limit {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_, _ = io.WriteString(w, "<html><body><h1>413 Request Entity Too Large</h1></body></html>")
			return
		}
		for {
			seen := p.largest.Load()
			if int64(len(body)) <= seen || p.largest.CompareAndSwap(seen, int64(len(body))) {
				break
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(p.srv.Close)
	return p
}

// ── a visitor of a file request ─────────────────────────────────────────────

type partsFile struct {
	name string
	data []byte
}

// dropVisitor is somebody holding a file request's link: no account, a
// browser's cookie jar (the PIN's unlock cookie lives there).
type dropVisitor struct {
	t    *testing.T
	base string
	tok  string
	c    *http.Client
	// pass, when set, is sent as the bot check's pass on the next upload.
	pass string
}

func newDropVisitor(t *testing.T, base, tok string) *dropVisitor {
	t.Helper()
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	return &dropVisitor{t: t, base: base, tok: tok, c: &http.Client{Jar: jar}}
}

func (v *dropVisitor) do(method, p string, body io.Reader, hdr map[string]string) (int, map[string]any, string) {
	v.t.Helper()
	req, err := http.NewRequest(method, v.base+"/api/public/d/"+v.tok+p, body)
	require.NoError(v.t, err)
	req.Header.Set("Accept-Language", "en")
	for k, val := range hdr {
		req.Header.Set(k, val)
	}
	resp, err := v.c.Do(req)
	require.NoError(v.t, err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out, string(raw)
}

func (v *dropVisitor) jsonDo(method, p string, body any) (int, map[string]any, string) {
	v.t.Helper()
	var rd io.Reader
	hdr := map[string]string{}
	if body != nil {
		b, err := json.Marshal(body)
		require.NoError(v.t, err)
		rd = bytes.NewReader(b)
		hdr["Content-Type"] = "application/json"
	}
	if v.pass != "" {
		hdr[captcha.PassHeader] = v.pass
		v.pass = ""
	}
	return v.do(method, p, rd, hdr)
}

// state is the link's state as the page reads it first.
func (v *dropVisitor) state() map[string]any {
	v.t.Helper()
	status, out, raw := v.do(http.MethodGet, "", nil, nil)
	require.Equal(v.t, http.StatusOK, status, raw)
	return out
}

// chunkSize is the part size the link's state says it takes a large drop in
// (`limits.chunk_size`), 0 when it says none.
func (v *dropVisitor) chunkSize() int64 {
	v.t.Helper()
	limits, _ := v.state()["limits"].(map[string]any)
	n, _ := limits["chunk_size"].(float64)
	return int64(n)
}

// whole sends the drop as the page sent every drop before 0.73.1: one
// multipart request.
func (v *dropVisitor) whole(files []partsFile, fields map[string]string) (int, map[string]any) {
	v.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, val := range fields {
		require.NoError(v.t, mw.WriteField(k, val))
	}
	for _, f := range files {
		part, err := mw.CreateFormFile("file", f.name)
		require.NoError(v.t, err)
		_, _ = part.Write(f.data)
		require.NoError(v.t, mw.WriteField("name[]", f.name))
	}
	require.NoError(v.t, mw.Close())
	hdr := map[string]string{"Content-Type": mw.FormDataContentType()}
	if v.pass != "" {
		hdr[captcha.PassHeader] = v.pass
		v.pass = ""
	}
	status, out, _ := v.do(http.MethodPost, "/upload", &body, hdr)
	return status, out
}

// begin opens a drop in parts for files (their names and sizes only).
func (v *dropVisitor) begin(files []partsFile, extra map[string]any) (int, map[string]any) {
	v.t.Helper()
	list := make([]map[string]any, len(files))
	for i, f := range files {
		list[i] = map[string]any{"name": f.name, "size": len(f.data)}
	}
	body := map[string]any{"files": list}
	for k, val := range extra {
		body[k] = val
	}
	status, out, _ := v.jsonDo(http.MethodPost, "/upload/begin", body)
	return status, out
}

// beganFiles is begin's answer's files: id and part size each.
func beganFiles(t *testing.T, out map[string]any) []map[string]any {
	t.Helper()
	raw, _ := out["files"].([]any)
	files := make([]map[string]any, len(raw))
	for i, f := range raw {
		files[i], _ = f.(map[string]any)
	}
	return files
}

// put sends data as the part of a file starting at start.
func (v *dropVisitor) put(id string, start int64, data []byte, total int64) (int, map[string]any) {
	v.t.Helper()
	hdr := map[string]string{
		"Content-Type":  "application/octet-stream",
		"Content-Range": fmt.Sprintf("bytes %d-%d/%d", start, start+int64(len(data))-1, total),
	}
	status, out, _ := v.do(http.MethodPut, "/upload/"+id, bytes.NewReader(data), hdr)
	return status, out
}

func (v *dropVisitor) partStatus(id string) (int, map[string]any) {
	v.t.Helper()
	status, out, _ := v.do(http.MethodGet, "/upload/"+id, nil, nil)
	return status, out
}

func (v *dropVisitor) finish(batch string) (int, map[string]any) {
	v.t.Helper()
	status, out, _ := v.jsonDo(http.MethodPost, "/upload/"+batch+"/finish", nil)
	return status, out
}

// sendParts sends every part of file from offset `from`, at the part size
// begin handed out.
func (v *dropVisitor) sendParts(began map[string]any, f partsFile, from int64) {
	v.t.Helper()
	id, _ := began["id"].(string)
	chunk := int64(began["chunk_size"].(float64))
	total := int64(len(f.data))
	for off := from; off < total; off += chunk {
		end := off + chunk
		if end > total {
			end = total
		}
		status, out := v.put(id, off, f.data[off:end], total)
		require.Equal(v.t, http.StatusOK, status, "%v", out)
	}
}

// inParts sends the drop as the page sends one larger than a part since
// 0.73.1: begin, every part of every file, finish.
func (v *dropVisitor) inParts(files []partsFile, extra map[string]any) (int, map[string]any) {
	v.t.Helper()
	status, out := v.begin(files, extra)
	if status != http.StatusOK {
		return status, out
	}
	began := beganFiles(v.t, out)
	require.Len(v.t, began, len(files))
	for i, f := range files {
		v.sendParts(began[i], f, 0)
	}
	batch, _ := out["batch"].(string)
	return v.finish(batch)
}

// createDropLinkWith mints a file request on path with the create call's
// own options (pin, max_uploads, drop_settings, …).
func (f *stagedFixture) createDropLinkWith(t *testing.T, path string, opts map[string]any) string {
	t.Helper()
	body := map[string]any{"path": path, "kind": "drop"}
	for k, v := range opts {
		body[k] = v
	}
	b, _ := json.Marshal(body)
	resp, err := f.client.Post(f.srv.URL+"/api/files/share", "application/json", bytes.NewReader(b))
	require.NoError(t, err)
	defer resp.Body.Close()
	var out map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	require.Equal(t, http.StatusOK, resp.StatusCode, "%v", out)
	if sh, ok := out["share"].(map[string]any); ok {
		if tok, ok := sh["token"].(string); ok && tok != "" {
			return tok
		}
	}
	tok, _ := out["token"].(string)
	require.NotEmpty(t, tok, "no drop token in %v", out)
	return tok
}

// stagingDirs is every staging directory on disk: what an upload left behind.
func (f *stagedFixture) stagingDirs(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.dataDir, "uploads"))
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

// ── GitHub #196 ─────────────────────────────────────────────────────────────

// A drop larger than the proxy in front takes arrives: the page learns the
// part size from the link, sends the file in parts no larger than it, and the
// file lands with the bytes sent. Sent whole, as before 0.73.1, the proxy
// refuses it with 413 and filex never sees it.
func TestDropInParts_ADropLargerThanTheProxyTakesArrives(t *testing.T) {
	f := newSurfaceFixture(t)
	require.Equal(t, http.StatusOK, f.newFolder(t, "main://", "inbox"))
	tok := f.createDropLink(t, "main://inbox")
	// The proxy takes three parts' worth; the file is ten parts and a bit.
	proxy := newBodyCapProxy(t, f.srv.URL, 3*stagedSurfaceThreshold)
	v := newDropVisitor(t, proxy.srv.URL, tok)
	big := partsFile{"video.mp4", randomBytes(10*stagedSurfaceThreshold + 123)}

	status, _ := v.whole([]partsFile{big}, map[string]string{"uploader_name": "ada"})
	require.Equal(t, http.StatusRequestEntityTooLarge, status, "sent whole, the proxy refuses the body: what GitHub #196 saw")

	chunk := v.chunkSize()
	require.Positive(t, chunk, "the link must say the part size it takes a large drop in")
	require.LessOrEqual(t, chunk, proxy.limit, "a part must fit the proxy")

	status, out := v.inParts([]partsFile{big}, map[string]any{"uploader_name": "ada"})
	require.Equal(t, http.StatusOK, status, "%v", out)
	assert.Equal(t, true, out["ok"])
	assert.EqualValues(t, 1, out["count"])
	sub, _ := out["folder"].(string)
	require.True(t, strings.HasSuffix(sub, "_ada"), sub)

	rel := "inbox/" + sub + "/video.mp4"
	waitForStored(t, f, rel, len(big.data))
	onDisk, err := os.ReadFile(filepath.Join(f.rootDir, filepath.FromSlash(rel)))
	require.NoError(t, err)
	assert.Equal(t, sha256Hex(big.data), sha256Hex(onDisk), "the bytes that landed are the bytes sent")
	assert.LessOrEqual(t, proxy.largest.Load(), proxy.limit)
	assert.Eventually(t, func() bool { return len(f.stagingDirs(t)) == 0 }, 10*time.Second, 50*time.Millisecond,
		"nothing of the upload is left in staging once it landed")
}

// ── the same result as a whole drop ─────────────────────────────────────────

// dropSink records the notifications, passing them on to the real service.
type dropSink struct {
	notify.Service
	mu     sync.Mutex
	events []notify.Event
}

func (s *dropSink) Send(ctx context.Context, e notify.Event) (int64, error) {
	s.mu.Lock()
	s.events = append(s.events, e)
	s.mu.Unlock()
	return s.Service.Send(ctx, e)
}

func (s *dropSink) received() []notify.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []notify.Event
	for _, e := range s.events {
		if e.Event == notify.EventDropReceived {
			out = append(out, e)
		}
	}
	return out
}

// landedRow is what a submission's file is in the catalogue, without what
// differs between two submissions by nature (ids, times, the folder).
type landedRow struct {
	Name, Mime string
	Size       int64
	Owner      int64
	External   bool
}

// A drop in parts lands exactly as the same drop sent whole: the answer, the
// submission folder, the files' names, bytes and catalogue rows (owner, the
// "arrived from outside" mark), the link's count, the activity log and ONE
// notification for the submission.
func TestDropInParts_LandsAsTheSameDropSentWhole(t *testing.T) {
	sqlDB, _ := dbtest.NewTestDB(t)
	rec := activity.New(sqlDB, "sqlite")
	t.Cleanup(activity.SetDefault(rec))
	t.Cleanup(rec.Close)
	var sink *dropSink
	f := newStagedFixtureWith(t, func(d *api.Deps) {
		d.Cfg.Upload.ChunkSize = stagedSurfaceThreshold
		real := notify.New(d.Store, notify.Config{RetryBackoffs: []time.Duration{}})
		t.Cleanup(real.Stop)
		sink = &dropSink{Service: real}
		d.Notify = sink
	})
	t.Cleanup(func() { writehook.Configure(nil, nil) })
	require.Equal(t, http.StatusOK, f.newFolder(t, "main://", "inbox"))
	tok := f.createDropLinkWith(t, "main://inbox", map[string]any{"max_uploads": 10})
	v := newDropVisitor(t, f.srv.URL, tok)
	files := []partsFile{
		{"report.pdf", append([]byte("%PDF-1.4\n"), randomBytes(5*stagedSurfaceThreshold)...)},
		{"note.txt", []byte("hello from the visitor")},
		{"empty.txt", nil},
	}
	fields := map[string]string{"uploader_name": "ada", "note": "two files and an empty one"}

	sw, whole := v.whole(files, fields)
	require.Equal(t, http.StatusOK, sw, "%v", whole)
	sp, parts := v.inParts(files, map[string]any{"uploader_name": "ada", "note": "two files and an empty one"})
	require.Equal(t, http.StatusOK, sp, "%v", parts)

	assert.Equal(t, whole["ok"], parts["ok"])
	assert.Equal(t, whole["count"], parts["count"])
	assert.ElementsMatch(t, keysOf(whole), keysOf(parts), "the same answer")
	subW, _ := whole["folder"].(string)
	subP, _ := parts["folder"].(string)
	require.NotEqual(t, subW, subP, "each submission has its own folder")
	for _, sub := range []string{subW, subP} {
		assert.Regexp(t, `^\d{4}-\d{2}-\d{2}_\d{6}_ada(-[0-9a-f]{6})?$`, sub)
	}

	// Every file and the note, with the bytes sent.
	for _, sub := range []string{subW, subP} {
		for _, fl := range files {
			waitForStored(t, f, "inbox/"+sub+"/"+fl.name, len(fl.data))
		}
		note, err := os.ReadFile(filepath.Join(f.rootDir, "inbox", sub, "NOT.txt"))
		require.NoError(t, err, "the note lands beside the files")
		assert.Contains(t, string(note), "two files and an empty one")
	}

	// The catalogue says the same of both, once every transfer is done.
	rows := func(sub string) []landedRow {
		var out []landedRow
		for _, fl := range files {
			n := f.nodeAt(t, "/inbox/"+sub+"/"+fl.name)
			require.NotNil(t, n, fl.name)
			out = append(out, landedRow{Name: n.Name, Mime: n.Mime, Size: n.Size, Owner: derefID(n.OwnerID), External: n.ExternalUpload})
		}
		return out
	}
	assert.Eventually(t, func() bool {
		for _, sub := range []string{subW, subP} {
			for _, fl := range files {
				n := f.nodeAt(t, "/inbox/"+sub+"/"+fl.name)
				if n == nil || n.TransferState == model.TransferStateStaged {
					return false
				}
			}
		}
		return true
	}, 15*time.Second, 50*time.Millisecond, "every transfer finishes")
	assert.Equal(t, rows(subW), rows(subP))
	for _, r := range rows(subP) {
		assert.Equal(t, f.userID, r.Owner, "the link's creator owns what was handed in")
		assert.True(t, r.External, "and the row says it arrived from outside")
	}

	// The link counted three files per submission.
	sh, err := f.store.GetShareByToken(context.Background(), tok)
	require.NoError(t, err)
	assert.Equal(t, 6, sh.UploadCount)

	// One notification per submission, saying the same.
	assert.Eventually(t, func() bool { return len(sink.received()) == 2 }, 5*time.Second, 20*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	got := sink.received()
	require.Len(t, got, 2, "one notification per submission, never one per file or per part")
	for _, e := range got {
		assert.EqualValues(t, 3, e.Meta["count"])
		assert.Equal(t, "ada", e.Meta["uploader"])
	}

	// The activity log has the same rows for both submissions.
	activityOf := func(sub string) []string {
		rec.Flush()
		list, _, err := rec.List(context.Background(), activity.Query{Limit: 500})
		require.NoError(t, err)
		var out []string
		for _, e := range list {
			if strings.HasPrefix(e.Path, "/inbox/"+sub+"/") {
				out = append(out, e.Action+" "+e.Protocol+" "+strings.TrimPrefix(e.Path, "/inbox/"+sub+"/"))
			}
		}
		sort.Strings(out)
		return out
	}
	assert.Eventually(t, func() bool { return len(activityOf(subP)) == len(activityOf(subW)) && len(activityOf(subW)) > 0 },
		10*time.Second, 50*time.Millisecond, "whole %v, in parts %v", activityOf(subW), activityOf(subP))
	assert.Equal(t, activityOf(subW), activityOf(subP))
}

func derefID(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// ── one set of rules, asked before a part is taken ──────────────────────────

// Every rule of the link refuses a drop in parts at begin - before one part
// is taken - with the very status and code it refuses the same drop sent
// whole with. Nothing is left in staging by a refused begin.
func TestDropInParts_TheLinkSRulesRefuseAtBeginAsTheyRefuseAWholeDrop(t *testing.T) {
	small := func(name string) partsFile { return partsFile{name, []byte("x")} }
	cases := []struct {
		name   string
		opts   map[string]any
		setup  func(t *testing.T, f *stagedFixture, tok string)
		files  []partsFile
		fields map[string]string
		status int
		code   string
	}{
		{name: "an unknown link", files: []partsFile{small("a.txt")}, status: 404, code: "not_found",
			setup: func(t *testing.T, f *stagedFixture, tok string) {
				sh, err := f.store.GetShareByToken(context.Background(), tok)
				require.NoError(t, err)
				require.NoError(t, f.store.DeleteShare(context.Background(), sh.ID))
			}},
		{name: "a revoked link", files: []partsFile{small("a.txt")}, status: 410, code: "expired",
			setup: func(t *testing.T, f *stagedFixture, tok string) {
				sh, err := f.store.GetShareByToken(context.Background(), tok)
				require.NoError(t, err)
				require.NoError(t, f.store.RevokeShare(context.Background(), sh.ID))
			}},
		{name: "a wrong PIN", opts: map[string]any{"pin": "4321"}, fields: map[string]string{"pin": "1111"},
			files: []partsFile{small("a.txt")}, status: 401, code: "bad_pin"},
		{name: "no PIN", opts: map[string]any{"pin": "4321"}, files: []partsFile{small("a.txt")}, status: 401, code: "bad_pin"},
		{name: "too many files", opts: map[string]any{"drop_settings": map[string]any{"max_files": 1}},
			files: []partsFile{small("a.txt"), small("b.txt")}, status: 422, code: "too_many_files"},
		{name: "a file over the link's size", opts: map[string]any{"drop_settings": map[string]any{"max_file_size_mb": 1}},
			files: []partsFile{{"big.bin", randomBytes(1<<20 + 1)}}, status: 413, code: "file_too_large"},
		{name: "a type the link does not take", opts: map[string]any{"drop_settings": map[string]any{"allowed_ext": []string{"pdf"}}},
			files: []partsFile{small("a.exe")}, status: 415, code: "ext_not_allowed"},
		{name: "a name no door may create", files: []partsFile{small("..")}, status: 400, code: "bad_name"},
		{name: "an uploader name too long", fields: map[string]string{"uploader_name": strings.Repeat("ş", 41)},
			files: []partsFile{small("a.txt")}, status: 400, code: "name_too_long"},
		{name: "more files than the link has left", opts: map[string]any{"max_uploads": 1},
			files: []partsFile{small("a.txt"), small("b.txt")}, status: 422, code: "exceeds_remaining"},
		{name: "a link with none left", opts: map[string]any{"max_uploads": 1}, files: []partsFile{small("b.txt")}, status: 410, code: "expired",
			setup: func(t *testing.T, f *stagedFixture, tok string) {
				status, out := newDropVisitor(t, f.srv.URL, tok).whole([]partsFile{small("a.txt")}, nil)
				require.Equal(t, http.StatusOK, status, "%v", out)
			}},
		{name: "a storage that takes no writes", files: []partsFile{small("a.txt")}, status: 403, code: "read_only",
			setup: func(t *testing.T, f *stagedFixture, tok string) {
				st, err := f.store.GetStorage(context.Background(), f.storage.ID)
				require.NoError(t, err)
				st.ReadOnly = true
				require.NoError(t, f.store.UpdateStorage(context.Background(), st))
			}},
		{name: "the creator's quota", files: []partsFile{{"big.bin", randomBytes(64 << 10)}}, status: 507, code: "quota_exceeded",
			setup: func(t *testing.T, f *stagedFixture, tok string) {
				require.NoError(t, f.deps.Quota.SetQuota(context.Background(), f.userID, 1024))
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newSurfaceFixture(t)
			require.Equal(t, http.StatusOK, f.newFolder(t, "main://", "inbox"))
			tok := f.createDropLinkWith(t, "main://inbox", tc.opts)
			if tc.setup != nil {
				tc.setup(t, f, tok)
			}
			extra := map[string]any{}
			for k, val := range tc.fields {
				extra[k] = val
			}

			sw, whole := newDropVisitor(t, f.srv.URL, tok).whole(tc.files, tc.fields)
			sp, parts := newDropVisitor(t, f.srv.URL, tok).begin(tc.files, extra)
			assert.Equal(t, tc.status, sw, "whole: %v", whole)
			assert.Equal(t, tc.code, whole["error"], "whole: %v", whole)
			assert.Equal(t, sw, sp, "in parts: %v", parts)
			assert.Equal(t, whole["error"], parts["error"])
			assert.Equal(t, whole["message"], parts["message"], "the same sentence")
			assert.NotEmpty(t, parts["message"])
			assert.Empty(t, f.stagingDirs(t), "a refused begin keeps nothing")
		})
	}
}

// The bot check's pass is asked at begin and spent there, once for the whole
// drop, as a whole drop spends it; the parts and finish need none.
func TestDropInParts_TheBotCheckPassIsSpentAtBegin(t *testing.T) {
	provider := &fakeSiteverify{status: 200, body: `{"success":true}`}
	f := newStagedFixtureWith(t, func(d *api.Deps) {
		d.Cfg.Upload.ChunkSize = stagedSurfaceThreshold
		d.Captcha = newTestCaptcha(d.Store, provider, []string{captcha.FormFileRequest})
	})
	require.Equal(t, http.StatusOK, f.newFolder(t, "main://", "inbox"))
	tok := f.createDropLink(t, "main://inbox")
	other := f.createDropLink(t, "main://inbox")
	v := newDropVisitor(t, f.srv.URL, tok)
	files := []partsFile{{"scan.bin", randomBytes(3*stagedSurfaceThreshold + 5)}}

	status, out := v.begin(files, nil)
	require.Equal(t, http.StatusUnprocessableEntity, status, "%v", out)
	assert.Equal(t, "captcha_required", out["error"])
	assert.Equal(t, "missing_pass", out["captcha"])

	// Each pass from a token of its own: a provider's token is good once.
	solved := 0
	passFor := func(token string) string {
		solved++
		w := newDropVisitor(t, f.srv.URL, token)
		status, out, raw := w.jsonDo(http.MethodPost, "/captcha", map[string]string{"captcha_token": fmt.Sprintf("0.good_token-%d", solved)})
		require.Equal(t, http.StatusOK, status, raw)
		pass, _ := out["pass"].(string)
		require.NotEmpty(t, pass)
		return pass
	}
	v.pass = passFor(other)
	status, out = v.begin(files, nil)
	require.Equal(t, http.StatusUnprocessableEntity, status, "another link's pass: %v", out)
	assert.Equal(t, "bad_pass", out["captcha"])

	pass := passFor(tok)
	v.pass = pass
	status, out = v.inParts(files, nil)
	require.Equal(t, http.StatusOK, status, "%v", out)

	v.pass = pass
	status, out = v.begin(files, nil)
	require.Equal(t, http.StatusUnprocessableEntity, status, "spent: %v", out)
	assert.Equal(t, "bad_pass", out["captcha"])
}

// A PIN answered on the link's page (its unlock cookie) or sent to begin
// opens the drop; the parts and finish do not ask it again.
func TestDropInParts_APINLinkOpensWithItsPIN(t *testing.T) {
	f := newSurfaceFixture(t)
	require.Equal(t, http.StatusOK, f.newFolder(t, "main://", "inbox"))
	tok := f.createDropLinkWith(t, "main://inbox", map[string]any{"pin": "4321"})
	files := []partsFile{{"a.bin", randomBytes(2*stagedSurfaceThreshold + 1)}}

	byBody := newDropVisitor(t, f.srv.URL, tok)
	status, out := byBody.inParts(files, map[string]any{"pin": "4321"})
	require.Equal(t, http.StatusOK, status, "%v", out)

	byCookie := newDropVisitor(t, f.srv.URL, tok)
	status, pin, raw := byCookie.jsonDo(http.MethodPost, "/pin", map[string]string{"pin": "4321"})
	require.Equal(t, http.StatusOK, status, raw)
	_ = pin
	status, out = byCookie.inParts(files, nil)
	require.Equal(t, http.StatusOK, status, "%v", out)
}

// ── bound to its link, bounded ──────────────────────────────────────────────

// An upload's id works with the link that opened it and nowhere else: not
// with another file request, not on the signed-in upload protocol; and a
// signed-in upload's id means nothing to a file request.
func TestDropInParts_AnUploadIDWorksOnlyWithItsLink(t *testing.T) {
	f := newSurfaceFixture(t)
	require.Equal(t, http.StatusOK, f.newFolder(t, "main://", "inbox"))
	tok := f.createDropLink(t, "main://inbox")
	otherTok := f.createDropLink(t, "main://inbox")
	v := newDropVisitor(t, f.srv.URL, tok)
	other := newDropVisitor(t, f.srv.URL, otherTok)
	file := partsFile{"a.bin", randomBytes(2*stagedSurfaceThreshold + 1)}

	status, out := v.begin([]partsFile{file}, nil)
	require.Equal(t, http.StatusOK, status, "%v", out)
	id, _ := beganFiles(t, out)[0]["id"].(string)
	batch, _ := out["batch"].(string)
	require.NotEmpty(t, id)
	require.NotEqual(t, id, batch)
	assert.Regexp(t, `^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`, id, "an id nobody can guess")

	status, _ = other.put(id, 0, file.data[:stagedSurfaceThreshold], int64(len(file.data)))
	assert.Equal(t, http.StatusNotFound, status, "another link")
	status, _ = other.partStatus(id)
	assert.Equal(t, http.StatusNotFound, status)
	status, _ = other.finish(batch)
	assert.Equal(t, http.StatusNotFound, status)
	status, _, _ = other.do(http.MethodDelete, "/upload/"+batch, nil, nil)
	assert.Equal(t, http.StatusNotFound, status)

	// The signed-in protocol has no row for it.
	status, _ = f.status(t, id)
	assert.Equal(t, http.StatusNotFound, status, "a file request's upload is not a signed-in one")
	status, _ = f.putChunk(t, id, 0, stagedSurfaceThreshold, int64(len(file.data)), file.data[:stagedSurfaceThreshold])
	assert.Equal(t, http.StatusNotFound, status)

	// And a signed-in upload's id is not the file request's.
	status, mine := f.begin(t, map[string]any{"path": "main://inbox", "name": "mine.bin", "size": 10})
	require.Equal(t, http.StatusOK, status, "%v", mine)
	mineID, _ := mine["id"].(string)
	status, _ = v.put(mineID, 0, []byte("0123456789"), 10)
	assert.Equal(t, http.StatusNotFound, status, "a signed-in upload through a file request")
	status, _ = v.partStatus(mineID)
	assert.Equal(t, http.StatusNotFound, status)

	// Its own link still takes it.
	v.sendParts(beganFiles(t, out)[0], file, 0)
	status, out = v.finish(batch)
	require.Equal(t, http.StatusOK, status, "%v", out)
	status, _ = v.finish(batch)
	assert.Equal(t, http.StatusNotFound, status, "a finished upload is gone")
}

// The answers of a drop in parts say nothing about the folder behind the
// link beyond what a whole drop's say: no path, no storage, no owner.
func TestDropInParts_TheAnswersSayNothingOfTheFolder(t *testing.T) {
	f := newSurfaceFixture(t)
	require.Equal(t, http.StatusOK, f.newFolder(t, "main://", "private-inbox"))
	tok := f.createDropLink(t, "main://private-inbox")
	v := newDropVisitor(t, f.srv.URL, tok)
	file := partsFile{"a.bin", randomBytes(2*stagedSurfaceThreshold + 1)}

	var raws []string
	collect := func(method, p string, body io.Reader, hdr map[string]string) (int, map[string]any) {
		status, out, raw := v.do(method, p, body, hdr)
		raws = append(raws, raw)
		return status, out
	}
	b, _ := json.Marshal(map[string]any{"files": []map[string]any{{"name": file.name, "size": len(file.data)}}})
	status, began := collect(http.MethodPost, "/upload/begin", bytes.NewReader(b), map[string]string{"Content-Type": "application/json"})
	require.Equal(t, http.StatusOK, status)
	assert.ElementsMatch(t, []string{"batch", "files", "expires_at"}, keysOf(began))
	first := beganFiles(t, began)[0]
	assert.ElementsMatch(t, []string{"id", "size", "chunk_size"}, keysOf(first))
	id, _ := first["id"].(string)
	chunk := int64(first["chunk_size"].(float64))
	total := int64(len(file.data))
	for off := int64(0); off < total; off += chunk {
		end := min(off+chunk, total)
		status, part := collect(http.MethodPut, "/upload/"+id, bytes.NewReader(file.data[off:end]), map[string]string{
			"Content-Range": fmt.Sprintf("bytes %d-%d/%d", off, end-1, total),
		})
		require.Equal(t, http.StatusOK, status)
		assert.ElementsMatch(t, []string{"id", "offset", "received", "total_size", "expires_at"}, keysOf(part))
	}
	status, _ = collect(http.MethodGet, "/upload/"+id, nil, nil)
	require.Equal(t, http.StatusOK, status)
	status, _ = collect(http.MethodGet, "/upload/no-such-upload-id", nil, nil)
	require.Equal(t, http.StatusNotFound, status)
	batch, _ := began["batch"].(string)
	status, done := collect(http.MethodPost, "/upload/"+batch+"/finish", nil, nil)
	require.Equal(t, http.StatusOK, status)
	assert.ElementsMatch(t, []string{"ok", "count", "folder"}, keysOf(done))

	for _, raw := range raws {
		for _, secret := range []string{"private-inbox", f.rootDir, filepath.ToSlash(f.rootDir), f.dataDir, f.adminEml, `"main"`, "main://", "storage"} {
			assert.NotContains(t, raw, secret, "an answer of a drop in parts: %s", raw)
		}
	}
}

// Open uploads are bounded: per address, and by what the link's total cap
// has left - an upload still arriving counts against it.
func TestDropInParts_OpenUploadsAreBounded(t *testing.T) {
	f := newSurfaceFixture(t)
	require.Equal(t, http.StatusOK, f.newFolder(t, "main://", "inbox"))
	file := []partsFile{{"a.bin", randomBytes(2*stagedSurfaceThreshold + 1)}}

	t.Run("per address", func(t *testing.T) {
		tok := f.createDropLink(t, "main://inbox")
		v := newDropVisitor(t, f.srv.URL, tok)
		for i := 0; i < 4; i++ {
			status, out := v.begin(file, nil)
			require.Equal(t, http.StatusOK, status, "upload %d: %v", i+1, out)
		}
		status, out := v.begin(file, nil)
		assert.Equal(t, http.StatusTooManyRequests, status, "%v", out)
		assert.Equal(t, "rate_limited", out["error"])
		assert.NotEmpty(t, out["message"])
		assert.Len(t, f.stagingDirs(t), 4, "the refused one keeps nothing")
		// A second tab is the same address.
		status, _ = newDropVisitor(t, f.srv.URL, tok).begin(file, nil)
		require.Equal(t, http.StatusTooManyRequests, status)
	})

	t.Run("by the link's cap", func(t *testing.T) {
		g := newSurfaceFixture(t)
		require.Equal(t, http.StatusOK, g.newFolder(t, "main://", "inbox"))
		tok := g.createDropLinkWith(t, "main://inbox", map[string]any{"max_uploads": 2})
		v := newDropVisitor(t, g.srv.URL, tok)
		status, out := v.begin([]partsFile{file[0], {"b.bin", []byte("b")}}, nil)
		require.Equal(t, http.StatusOK, status, "%v", out)
		status, refused := v.begin(file, nil)
		assert.Equal(t, http.StatusGone, status, "the cap's last places are taken by the upload still arriving: %v", refused)
		assert.Equal(t, "expired", refused["error"])
		// Given up, its places come back.
		batch, _ := out["batch"].(string)
		status, _, _ = v.do(http.MethodDelete, "/upload/"+batch, nil, nil)
		require.Equal(t, http.StatusNoContent, status)
		assert.Empty(t, g.stagingDirs(t), "giving up removes the parts at once")
		status, out = v.begin(file, nil)
		require.Equal(t, http.StatusOK, status, "%v", out)
	})
}

// A part that did not arrive whole is not kept; the page reads where the file
// stands and sends from there, and the file lands whole. A finish with a part
// missing is handed back, not landed half.
func TestDropInParts_ADroppedPartResumes(t *testing.T) {
	f := newSurfaceFixture(t)
	require.Equal(t, http.StatusOK, f.newFolder(t, "main://", "inbox"))
	tok := f.createDropLink(t, "main://inbox")
	v := newDropVisitor(t, f.srv.URL, tok)
	file := partsFile{"movie.mkv", randomBytes(5*stagedSurfaceThreshold + 77)}
	total := int64(len(file.data))

	status, out := v.begin([]partsFile{file}, nil)
	require.Equal(t, http.StatusOK, status, "%v", out)
	began := beganFiles(t, out)[0]
	id, _ := began["id"].(string)
	batch, _ := out["batch"].(string)
	chunk := int64(began["chunk_size"].(float64))

	status, part := v.put(id, 0, file.data[:chunk], total)
	require.Equal(t, http.StatusOK, status, "%v", part)
	assert.EqualValues(t, chunk, part["offset"])

	// The second part's connection drops half-way: the header promised a
	// whole part, the body stopped short.
	req, err := http.NewRequest(http.MethodPut, f.srv.URL+"/api/public/d/"+tok+"/upload/"+id,
		io.MultiReader(bytes.NewReader(file.data[chunk:chunk+chunk/2]), failingReader{}))
	require.NoError(t, err)
	req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", chunk, 2*chunk-1, total))
	req.ContentLength = chunk
	if resp, err := v.c.Do(req); err == nil {
		resp.Body.Close()
		assert.NotEqual(t, http.StatusOK, resp.StatusCode)
	}

	// Finishing now is handed back, the missing file named.
	status, out = v.finish(batch)
	require.Equal(t, http.StatusConflict, status, "%v", out)
	assert.Equal(t, "incomplete", out["error"])
	assert.Equal(t, id, out["id"])

	status, st := v.partStatus(id)
	require.Equal(t, http.StatusOK, status)
	assert.EqualValues(t, chunk, st["offset"], "the half part is not kept")
	v.sendParts(began, file, int64(st["offset"].(float64)))

	status, out = v.finish(batch)
	require.Equal(t, http.StatusOK, status, "%v", out)
	sub, _ := out["folder"].(string)
	rel := "inbox/" + sub + "/movie.mkv"
	waitForStored(t, f, rel, len(file.data))
	onDisk, err := os.ReadFile(filepath.Join(f.rootDir, filepath.FromSlash(rel)))
	require.NoError(t, err)
	assert.Equal(t, sha256Hex(file.data), sha256Hex(onDisk))
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

// A file sent in parts larger than it said at begin is refused part by part:
// the size begin was held to is the size that lands.
func TestDropInParts_NoMoreBytesThanBeginWasHeldTo(t *testing.T) {
	f := newSurfaceFixture(t)
	require.Equal(t, http.StatusOK, f.newFolder(t, "main://", "inbox"))
	tok := f.createDropLinkWith(t, "main://inbox", map[string]any{"drop_settings": map[string]any{"max_file_size_mb": 1}})
	v := newDropVisitor(t, f.srv.URL, tok)
	said := partsFile{"a.bin", randomBytes(2 * stagedSurfaceThreshold)}

	status, out := v.begin([]partsFile{said}, nil)
	require.Equal(t, http.StatusOK, status, "%v", out)
	id, _ := beganFiles(t, out)[0]["id"].(string)
	// A part past the end it declared, and a total that is not its own.
	status, _ = v.put(id, 2*stagedSurfaceThreshold, randomBytes(stagedSurfaceThreshold), 3*stagedSurfaceThreshold)
	assert.Equal(t, http.StatusBadRequest, status)
	status, _ = v.put(id, 0, randomBytes(stagedSurfaceThreshold), 2<<20)
	assert.Equal(t, http.StatusBadRequest, status)
	status, st := v.partStatus(id)
	require.Equal(t, http.StatusOK, status)
	assert.EqualValues(t, 0, st["received"])
}
