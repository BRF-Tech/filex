package handlers

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/basepath"
	"github.com/brf-tech/filex/backend/internal/metrics"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/staging"
)

// ── resumable uploads an operating system speaks ────────────────────────
//
// "Resumable Uploads for HTTP" (draft-ietf-httpbis-resumable-upload) in front
// of the staged upload. filex's own protocol (upload_staged.go) cuts a file
// into chunks, which takes a running client; a phone's system uploader takes
// ONE request for the whole file, sends it while the app is not running, and
// after a dropped connection goes on by itself - when the server speaks this.
// Apple's URLSession and PhotoKit's background upload do.
//
//	OPTIONS /api/files/upload/resumable       - Upload-Limit: this address takes them
//	POST    /api/files/upload/resumable?path=<storage://folder>&name=<name>
//	                                    [&hash=sha256:<hex>][&expect=none]
//	HEAD    /api/files/upload/resumable/{id}  - Upload-Offset: where to go on
//	PATCH   /api/files/upload/resumable/{id}  - the rest, from Upload-Offset
//	DELETE  /api/files/upload/resumable/{id}  - give up
//
// Nothing here decides anything about files: the checks at the start are
// reserve's, the ones on each request authorize's, the end is commitRow, and
// the bytes lie in the same staging. An upload begun here is an ordinary
// staged upload to the sweeper, the quota and GET /api/files/upload/{id}.
//
// The draft changed names on the way (Upload-Incomplete before interop
// version 4, its opposite Upload-Complete since) and a client speaks the one
// version it was built with, so an answer is in the caller's own words.

const (
	// ResumableInterop is the interop version published in the capabilities:
	// what Apple's systems speak since iOS 18.1. Versions 3 to 11 and a client
	// that names none (the finished protocol names none) are all answered.
	ResumableInterop = "6"

	minResumableInterop = 3
	maxResumableInterop = 11

	// resumableChunk is the part size underneath. No client sees it.
	resumableChunk = 4 << 20

	// statusUploadResumption is "104 Upload Resumption Supported".
	statusUploadResumption = 104

	hdrInterop    = "Upload-Draft-Interop-Version"
	hdrComplete   = "Upload-Complete"
	hdrIncomplete = "Upload-Incomplete"
	hdrOffset     = "Upload-Offset"
	hdrLength     = "Upload-Length"
	hdrLimit      = "Upload-Limit"

	resumableRoute = "/api/files/upload/resumable"
)

// resumableIdle is how long a request may bring no byte before it is let go:
// a phone that lost its network says nothing, and its next request must not
// find this one still holding the upload.
var resumableIdle = 2 * time.Minute

// resumableTakeover is how long a new request waits for the one it replaces.
const resumableTakeover = 10 * time.Second

// resumableRecheck is how often a request that keeps sending is asked again
// whether it still may (stillAllowed), at the edge of a part.
var resumableRecheck atomic.Int64

func init() { resumableRecheck.Store(int64(time.Minute)) }

// resumableCall is what a request says in the draft's headers.
type resumableCall struct {
	interop int  // 0: none named
	speaks  bool // a version answered here, or none with the finished header
	last    bool // this request's body ends the file
	offset  int64
	length  int64 // the whole file, -1 unknown
}

func readResumable(r *http.Request) (c resumableCall, err error) {
	c = resumableCall{offset: -1, length: -1, last: true}
	complete := strings.TrimSpace(r.Header.Get(hdrComplete))
	incomplete := strings.TrimSpace(r.Header.Get(hdrIncomplete))
	if v := strings.TrimSpace(r.Header.Get(hdrInterop)); v != "" {
		if c.interop, err = strconv.Atoi(v); err != nil {
			return c, errors.New(hdrInterop + " must be a number")
		}
		c.speaks = c.interop >= minResumableInterop && c.interop <= maxResumableInterop
	} else {
		c.speaks = complete != ""
	}
	switch {
	case complete == "?0" || (complete == "" && incomplete == "?1"):
		c.last = false
	case (complete != "" && complete != "?1") || (incomplete != "" && incomplete != "?0" && incomplete != "?1"):
		return c, errors.New(hdrComplete + " must be ?0 or ?1")
	}
	for name, into := range map[string]*int64{hdrOffset: &c.offset, hdrLength: &c.length} {
		v := strings.TrimSpace(r.Header.Get(name))
		if v == "" {
			continue
		}
		n, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil || n < 0 {
			return c, errors.New(name + " must be a whole number")
		}
		*into = n
	}
	return c, nil
}

// say puts the upload's state on the answer, in the words of the caller's
// version.
func (c resumableCall) say(w http.ResponseWriter, offset int64, complete bool) {
	h := w.Header()
	h.Set(hdrOffset, strconv.FormatInt(offset, 10))
	if c.interop != 0 && c.interop < 4 {
		h.Set(hdrIncomplete, sfBool(!complete))
	} else {
		h.Set(hdrComplete, sfBool(complete))
	}
	if c.interop != 0 && c.speaks {
		h.Set(hdrInterop, strconv.Itoa(c.interop))
	}
}

func sfBool(b bool) string {
	if b {
		return "?1"
	}
	return "?0"
}

func resumableLimit() string {
	return "max-size=" + strconv.FormatInt(int64(staging.MaxParts)*maxStagingChunk, 10)
}

// ResumableOptions answers whether resumable uploads are taken here.
func (h *StagedUpload) ResumableOptions(w http.ResponseWriter, _ *http.Request) {
	if !h.enabled(w) {
		return
	}
	w.Header().Set("Allow", "OPTIONS, POST")
	w.Header().Set(hdrLimit, resumableLimit())
	w.WriteHeader(http.StatusOK)
}

// ResumableCreate starts an upload and takes as much of it as arrives.
func (h *StagedUpload) ResumableCreate(w http.ResponseWriter, r *http.Request) {
	if !h.enabled(w) {
		return
	}
	call, err := readResumable(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	size := call.length
	if call.last && r.ContentLength >= 0 {
		if size >= 0 && size != r.ContentLength {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Upload-Length is not the length of the body"})
			return
		}
		size = r.ContentLength
	}
	if size < 0 {
		// Quota, the disk guard and the parts are all counted from the size.
		writeJSON(w, http.StatusLengthRequired, map[string]string{"error": "Upload-Length or Content-Length required"})
		return
	}
	q := r.URL.Query()
	row, ok := h.reserve(w, r, beginRequest{
		Path: q.Get("path"), Name: q.Get("name"), Size: size, Mime: r.Header.Get("Content-Type"),
		Hash: q.Get("hash"), ChunkSize: resumableChunk, expect: q.Get("expect"),
	})
	if !ok {
		return
	}
	stop, ok := h.transfers.claim(r.Context(), row.ID, w, r)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "upload is busy"})
		return
	}
	defer stop()

	loc := basepath.Path(r.Context(), resumableRoute+"/"+row.ID)
	if e := q.Get("expect"); e != "" {
		// The commit takes it where filex's own protocol gives it.
		loc += "?expect=" + url.QueryEscape(e)
	}
	if call.speaks {
		// From here the client may go on by itself. The interim answer goes
		// to the connection's own writer: what wraps it here takes the first
		// WriteHeader for the answer.
		hd := w.Header()
		hd.Set("Location", loc)
		hd.Set(hdrLimit, resumableLimit())
		if call.interop != 0 {
			hd.Set(hdrInterop, strconv.Itoa(call.interop))
		}
		connWriter(w).WriteHeader(statusUploadResumption)
	}
	w.Header().Set("Location", loc)
	h.receive(w, r, row, call)
}

// ResumableOffset says where the client goes on.
func (h *StagedUpload) ResumableOffset(w http.ResponseWriter, r *http.Request) {
	call, _ := readResumable(r)
	// Whose upload it is comes before ending anybody's transfer to it.
	if _, ok := h.authorize(w, r); !ok {
		return
	}
	// The request that was sending is over, as far as its client knows.
	h.transfers.end(r.Context(), chi.URLParam(r, "id"))
	row, ok := h.authorize(w, r)
	if !ok {
		return
	}
	offset, complete := row.TotalSize, true
	if row.State != model.StagedUploadCommitting {
		complete = false
		at, err := h.Area.ResumeAt(row.ID)
		if err != nil {
			h.writeStagingErr(w, r, err)
			return
		}
		offset = at
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(hdrLength, strconv.FormatInt(row.TotalSize, 10))
	w.Header().Set(hdrLimit, resumableLimit())
	call.say(w, offset, complete)
	w.WriteHeader(http.StatusNoContent)
}

// ResumableAppend takes the rest of an upload, from where it stopped.
func (h *StagedUpload) ResumableAppend(w http.ResponseWriter, r *http.Request) {
	call, err := readResumable(r)
	if err == nil && call.offset < 0 {
		err = errors.New(hdrOffset + " required")
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if _, ok := h.authorize(w, r); !ok {
		return
	}
	stop, ok := h.transfers.claim(r.Context(), chi.URLParam(r, "id"), w, r)
	if !ok {
		w.Header().Set("Retry-After", "2")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "upload is busy"})
		return
	}
	defer stop()
	// Read again: the transfer this one replaced may have finished the file.
	row, ok := h.authorize(w, r)
	if !ok {
		return
	}
	if row.State == model.StagedUploadCommitting {
		call.say(w, row.TotalSize, true)
		writeProblem(w, http.StatusBadRequest, "completed-upload", "the upload is already complete", nil)
		return
	}
	at, err := h.Area.ResumeAt(row.ID)
	if err != nil {
		h.writeStagingErr(w, r, err)
		return
	}
	if call.offset != at {
		call.say(w, at, false)
		writeProblem(w, http.StatusConflict, "mismatching-upload-offset", "the offset from the request does not match the upload's",
			map[string]any{"expected-offset": at, "provided-offset": call.offset})
		return
	}
	if (call.length >= 0 && call.length != row.TotalSize) ||
		(r.ContentLength >= 0 && (at+r.ContentLength > row.TotalSize || (call.last && at+r.ContentLength != row.TotalSize))) {
		call.say(w, at, false)
		writeProblem(w, http.StatusBadRequest, "inconsistent-upload-length", "the length of the upload is not the one it began with", nil)
		return
	}
	h.receive(w, r, row, call)
}

// ResumableCancel drops the upload.
func (h *StagedUpload) ResumableCancel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, ok := h.authorize(w, r); !ok {
		return
	}
	h.transfers.end(r.Context(), id)
	defer h.sessions.Lock(id)()
	row, ok := h.authorize(w, r)
	if !ok {
		return
	}
	if h.abortRow(w, r, row) {
		w.WriteHeader(http.StatusNoContent)
	}
}

// receive takes the request's body into the upload and, when it ends the
// file, commits it. The caller holds the upload's transfer.
func (h *StagedUpload) receive(w http.ResponseWriter, r *http.Request, row *model.StagedUpload, call resumableCall) {
	err := h.stageBody(w, r, row)
	if errors.Is(err, errRefusedMidway) {
		return
	}
	// Past this the client may be gone; what arrived is kept either way.
	at, aerr := h.Area.ResumeAt(row.ID)
	if aerr != nil {
		h.writeStagingErr(w, r, aerr)
		return
	}
	bg := context.WithoutCancel(r.Context())
	if perr := h.Store.UpdateStagedUploadProgress(bg, row.ID, at); perr != nil {
		slog.Warn("resumable upload: progress write", slog.String("id", row.ID), slog.String("err", perr.Error()))
	}
	switch {
	case errors.Is(err, staging.ErrBodyBroke):
		// Nobody reads this when the connection dropped. A client that is
		// still there (a proxy broke it) goes on after a 5xx, never after a 4xx.
		call.say(w, at, false)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "the body did not arrive whole"})
		return
	case errors.Is(err, errUploadClosed):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "upload not found"})
		return
	case err != nil:
		h.writeStagingErr(w, r, err)
		return
	}
	var more [1]byte
	n, _ := io.ReadFull(r.Body, more[:])
	if n > 0 || (call.last && at != row.TotalSize) {
		call.say(w, at, false)
		writeProblem(w, http.StatusBadRequest, "inconsistent-upload-length", "the length of the upload is not the one it began with", nil)
		return
	}
	if !call.last {
		call.say(w, at, false)
		w.WriteHeader(http.StatusCreated)
		return
	}

	defer h.sessions.Lock(row.ID)()
	// Whoever sent the whole file may be gone by now: a client that hung up
	// after its last byte still has it stored.
	r, row, ok := h.stillAllowed(w, r, row.ID)
	if !ok {
		return
	}
	rec := &statusRecorder{ResponseWriter: w}
	answer, ok := h.commitRow(rec, r, row)
	if !ok {
		// Bytes that are not the file, or a file that got there first: sending
		// them again changes nothing, so nothing is kept to resume.
		if rec.status == http.StatusUnprocessableEntity || rec.status == http.StatusPreconditionFailed {
			h.discard(bg, row)
		}
		return
	}
	call.say(w, at, true)
	writeJSON(w, http.StatusCreated, answer)
}

// stillAllowed judges the request again, by the gates it passed when it began:
// it may have been sending for hours. The answer is the request with the
// account, the key, the tenant and the confinement as they are now, on a
// context that outlives the client, and the upload as authorizeID gives it.
// false: refused, and answered.
func (h *StagedUpload) stillAllowed(w http.ResponseWriter, r *http.Request, id string) (*http.Request, *model.StagedUpload, bool) {
	ask := r.Clone(context.WithoutCancel(r.Context()))
	ask.Body = http.NoBody
	var now context.Context
	h.readmit(http.HandlerFunc(func(_ http.ResponseWriter, passed *http.Request) {
		now = passed.Context()
	})).ServeHTTP(w, ask)
	if now == nil {
		return nil, nil, false
	}
	r = r.WithContext(now)
	row, ok := h.authorizeID(w, r, id)
	return r, row, ok
}

// discard removes an upload nobody comes back for.
func (h *StagedUpload) discard(ctx context.Context, row *model.StagedUpload) {
	if err := h.Store.DeleteStagedUpload(ctx, row.ID); err != nil {
		slog.Warn("resumable upload: discard", slog.String("id", row.ID), slog.String("err", err.Error()))
		return
	}
	if err := h.Area.Remove(row.ID); err != nil {
		slog.Warn("resumable upload: remove staging", slog.String("id", row.ID), slog.String("err", err.Error()))
	}
	metrics.StagedAborted.Inc()
	metrics.StagedInFlight.Dec()
	metrics.StagedBytes.Sub(float64(row.ReceivedBytes))
}

// errUploadClosed: the upload was committed or dropped meanwhile.
var errUploadClosed = errors.New("resumable upload: no longer open")

// errRefusedMidway: the request may not go on, and has its answer.
var errRefusedMidway = errors.New("resumable upload: refused while it was being sent")

// stageBody writes the body into the upload's staging until it ends or the
// file is whole. A body that ended early but properly is no error.
func (h *StagedUpload) stageBody(w http.ResponseWriter, r *http.Request, row *model.StagedUpload) error {
	asked := time.Now()
	for {
		m, err := h.Area.Manifest(row.ID)
		if err != nil {
			return err
		}
		if m.Offset() >= m.TotalSize {
			return nil
		}
		part, err := h.Area.StageNext(row.ID, r.Body)
		if errors.Is(err, staging.ErrShortPart) && !errors.Is(err, staging.ErrBodyBroke) {
			return nil
		}
		if err != nil {
			return err
		}
		if time.Since(asked) >= time.Duration(resumableRecheck.Load()) {
			if _, _, ok := h.stillAllowed(w, r, row.ID); !ok {
				part.Discard()
				return errRefusedMidway
			}
			asked = time.Now()
		}
		if err := h.placeNext(r.Context(), row.ID, part); err != nil {
			return err
		}
	}
}

func (h *StagedUpload) placeNext(ctx context.Context, id string, part *staging.PendingPart) error {
	defer part.Discard()
	defer h.sessions.Lock(id)()
	cur, err := h.Store.GetStagedUpload(context.WithoutCancel(ctx), id)
	if err != nil || cur == nil || (cur.State != model.StagedUploadStaging && cur.State != model.StagedUploadFailed) {
		return errUploadClosed
	}
	before, err := h.Area.Manifest(id)
	if err != nil {
		return err
	}
	after, err := h.Area.PlacePart(part)
	if err != nil {
		return err
	}
	metrics.StagedBytes.Add(float64(after.Received() - before.Received()))
	metrics.StagedBytesStaged.Add(float64(after.Received() - before.Received()))
	// Written part by part: the sweeper and the listings read it.
	if err := h.Store.UpdateStagedUploadProgress(context.WithoutCancel(ctx), id, after.Offset()); err != nil {
		slog.Warn("resumable upload: progress write", slog.String("id", id), slog.String("err", err.Error()))
	}
	return nil
}

// connWriter is the connection's own writer under everything that wraps it.
func connWriter(w http.ResponseWriter) http.ResponseWriter {
	for {
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return w
		}
		w = u.Unwrap()
	}
}

// writeProblem answers one of the draft's problems (RFC 9457).
func writeProblem(w http.ResponseWriter, status int, kind, title string, more map[string]any) {
	body := map[string]any{"type": "https://iana.org/assignments/http-problem-types#" + kind, "title": title, "error": title}
	for k, v := range more {
		body[k] = v
	}
	writeJSON(w, status, body)
}

// resumableTransfers knows which request is sending bytes to which upload. A
// phone whose network changed asks again long before the server learns that the
// old connection is dead, so the newest request wins and the older one is let
// go; what it brought so far is kept.
type resumableTransfers struct {
	mu   sync.Mutex
	live map[string]*resumableTransfer
}

type resumableTransfer struct {
	mu    sync.Mutex
	ended bool
	conn  *http.ResponseController
	done  chan struct{}
}

func (t *resumableTransfer) end() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ended = true
	_ = t.conn.SetReadDeadline(time.Now())
}

// arrive gives the connection its next stretch of silence.
func (t *resumableTransfer) arrive() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.ended {
		_ = t.conn.SetReadDeadline(time.Now().Add(resumableIdle))
	}
}

// claim makes this request the one that sends to id. ok=false: the one before
// it did not end in time. stop must be called when the request is done.
func (ts *resumableTransfers) claim(ctx context.Context, id string, w http.ResponseWriter, r *http.Request) (stop func(), ok bool) {
	t := &resumableTransfer{conn: http.NewResponseController(w), done: make(chan struct{})}
	for {
		if !ts.end(ctx, id) {
			return nil, false
		}
		ts.mu.Lock()
		if ts.live == nil {
			ts.live = map[string]*resumableTransfer{}
		}
		if ts.live[id] == nil {
			ts.live[id] = t
			ts.mu.Unlock()
			break
		}
		ts.mu.Unlock()
	}
	r.Body = &arrivingBody{ReadCloser: r.Body, t: t}
	return func() {
		ts.mu.Lock()
		delete(ts.live, id)
		ts.mu.Unlock()
		t.mu.Lock()
		if !t.ended {
			t.ended = true
			_ = t.conn.SetReadDeadline(time.Time{})
		}
		t.mu.Unlock()
		close(t.done)
	}, true
}

// end lets go of the request sending to id, if there is one, and waits for it.
func (ts *resumableTransfers) end(ctx context.Context, id string) bool {
	ts.mu.Lock()
	t := ts.live[id]
	ts.mu.Unlock()
	if t == nil {
		return true
	}
	t.end()
	late := time.NewTimer(resumableTakeover)
	defer late.Stop()
	select {
	case <-t.done:
		return true
	case <-ctx.Done():
	case <-late.C:
	}
	return false
}

// sending reports whether a request is bringing bytes to id now.
func (ts *resumableTransfers) sending(id string) bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.live[id] != nil
}

// arrivingBody holds the body to resumableIdle.
type arrivingBody struct {
	io.ReadCloser
	t *resumableTransfer
}

func (b *arrivingBody) Read(p []byte) (int, error) {
	b.t.arrive()
	return b.ReadCloser.Read(p)
}
