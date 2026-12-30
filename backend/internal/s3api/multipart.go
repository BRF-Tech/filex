package s3api

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/filesum"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/staging"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// Multipart uploads: how every client sends anything large.
//
// The parts land in filex's own staging area — the same one the browser's
// resumable upload uses — so there is one place on disk holding half-finished
// uploads, with one sweeper, one disk guard and one GC. ⚠ The two protocols
// disagree about part sizes (filex's own upload knows the total up front and
// cuts an even grid; S3 does not), which is why staging grew a variable-part
// mode rather than growing a second staging area.
//
// The upload id is the staging id, so a crashed server leaves exactly one kind
// of debris and the existing sweeper already knows how to clean it.

const (
	// minPartSize is S3's rule: every part except the last must be at least
	// 5 MiB. It is enforced at COMPLETE rather than at upload, exactly as S3
	// does — a client that uploads a small part and then abandons the upload
	// has done nothing wrong.
	minPartSize = 5 << 20
	// maxPartSize caps a single part. S3's own limit is 5 GiB.
	maxPartSize = 5 << 30
)

// InitiateMultipartUploadResult answers CreateMultipartUpload.
type InitiateMultipartUploadResult struct {
	XMLName  xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ InitiateMultipartUploadResult"`
	Bucket   string   `xml:"Bucket"`
	Key      string   `xml:"Key"`
	UploadID string   `xml:"UploadId"`
}

// CompleteMultipartUpload is the request body listing the parts to assemble.
type CompleteMultipartUpload struct {
	XMLName xml.Name        `xml:"CompleteMultipartUpload"`
	Parts   []CompletedPart `xml:"Part"`
}

// CompletedPart is one part the client believes it uploaded.
type CompletedPart struct {
	PartNumber int    `xml:"PartNumber"`
	ETag       string `xml:"ETag"`
}

// CompleteMultipartUploadResult answers a successful completion.
type CompleteMultipartUploadResult struct {
	XMLName  xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ CompleteMultipartUploadResult"`
	Location string   `xml:"Location"`
	Bucket   string   `xml:"Bucket"`
	Key      string   `xml:"Key"`
	ETag     string   `xml:"ETag"`
}

// ListPartsResult answers ListParts.
type ListPartsResult struct {
	XMLName     xml.Name    `xml:"http://s3.amazonaws.com/doc/2006-03-01/ ListPartsResult"`
	Bucket      string      `xml:"Bucket"`
	Key         string      `xml:"Key"`
	UploadID    string      `xml:"UploadId"`
	MaxParts    int         `xml:"MaxParts"`
	IsTruncated bool        `xml:"IsTruncated"`
	Parts       []PartEntry `xml:"Part"`
}

// PartEntry is one staged part, as ListParts reports it.
type PartEntry struct {
	PartNumber int    `xml:"PartNumber"`
	Size       int64  `xml:"Size"`
	ETag       string `xml:"ETag"`
}

// clientKey maps the storage key back to what a chrooted caller calls it;
// unconfined callers read the key unchanged.
func clientKey(p *protocolauth.Principal, key string) string {
	if c := chrootOf(p); c != nil {
		return chrootStrip(c, key)
	}
	return key
}

// uploadKey ties a staging id to the object it is destined for.
//
// It is written beside the parts, in the staging manifest, as well as kept in
// memory: an upload of hours goes on after a restart, with the type and the
// time its creation named (Handler.upload).
type uploadKey struct {
	StorageID int64
	Key       string
	UserID    int64
	// Mime is taken at initiation: the Content-Type belongs to
	// CreateMultipartUpload and CompleteMultipartUpload does not repeat it.
	Mime string
	// Mtime is the file's own time, which the client names at initiation too
	// (x-amz-meta-mtime); zero when it named none.
	Mtime time.Time
	// Began is when the upload was created (protocolsync.UploadBegan).
	Began time.Time
}

// upload is where the upload id is headed: from memory, or after a restart
// from what is staged. ⚠ What it says only names the upload; whether this
// caller may write there is asked of every request, as ever.
func (h *Handler) upload(id string) (uploadKey, bool) {
	if up, ok := h.uploads.get(id); ok {
		return up, true
	}
	if h.uploads.finished(id) || h.cfg.Staging == nil {
		return uploadKey{}, false
	}
	m, err := h.cfg.Staging.Manifest(id)
	if err != nil || !m.Variable || len(m.For) == 0 {
		return uploadKey{}, false
	}
	var up uploadKey
	if err := json.Unmarshal(m.For, &up); err != nil || up.Key == "" {
		return uploadKey{}, false
	}
	return up, true
}

// createMultipartUpload starts an upload and hands back its id.
func (h *Handler) createMultipartUpload(w http.ResponseWriter, r *http.Request, p *protocolauth.Principal, st *model.Storage, key string) {
	ctx := r.Context()
	if st.ReadOnly {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "this bucket is read-only")
		return
	}
	set, err := p.ACL(ctx, st)
	if err != nil {
		internalError(w, r, "permissions", err)
		return
	}
	if !h.writable(p, set, key, h.writeNeed(ctx, st, key)) {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "you do not have write access to this key")
		return
	}
	if h.cfg.Staging == nil || !h.cfg.Staging.Enabled() {
		WriteError(w, r, http.StatusNotImplemented, "NotImplemented", "multipart uploads need a staging directory")
		return
	}
	// Who may encrypt is asked here, when the upload is created — after the
	// staging area said it can take one — and not again at UploadPart or
	// Complete: under the approval policy it spends the approval
	// (refusesEncryption).
	if h.refusesEncryption(w, r, st, key) {
		return
	}

	id := uuid.NewString()
	up := uploadKey{StorageID: st.ID, Key: key, Mime: mimeFor(r, key), Began: time.Now()}
	if u := auth.UserFrom(ctx); u != nil {
		up.UserID = u.ID
	}
	up.Mtime, _ = parseAmzMtime(r.Header)
	what, err := json.Marshal(up)
	if err != nil {
		internalError(w, r, "staging", err)
		return
	}
	if _, err := h.cfg.Staging.CreateVariable(id, what); err != nil {
		internalError(w, r, "staging", err)
		return
	}
	h.uploads.put(id, up)

	WriteXML(w, r, http.StatusOK, InitiateMultipartUploadResult{
		Bucket: clientBucket(p, st.Name), Key: clientKey(p, key), UploadID: id,
	})
}

// uploadPart stores one part.
func (h *Handler) uploadPart(w http.ResponseWriter, r *http.Request, p *protocolauth.Principal, st *model.Storage, key, uploadID string, partNumber int) {
	ctx := r.Context()
	up, ok := h.upload(uploadID)
	if !ok || up.StorageID != st.ID || up.Key != key {
		// ⚠ NoSuchUpload, and it is a normal answer rather than an incident:
		// an id that has been swept lands here and the client's correct
		// response is to start over.
		WriteError(w, r, http.StatusNotFound, "NoSuchUpload", "the specified upload does not exist")
		return
	}
	set, err := p.ACL(ctx, st)
	if err != nil || !h.writable(p, set, key, h.writeNeed(ctx, st, key)) {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "you do not have write access to this key")
		return
	}
	// A part sent while the upload is being completed would change the
	// staging the completion is reading (task #425): refused as a second
	// completion is. Parts are not refused by each other - a client sends
	// them side by side - nor do they hold a completion back.
	if h.uploads.completing(uploadID) {
		writeOperationAborted(w, r)
		return
	}
	if partNumber < 1 || partNumber > staging.MaxParts {
		WriteError(w, r, http.StatusBadRequest, "InvalidArgument", "part number out of range")
		return
	}

	// The staging area's own disk guard, before the bytes rather than after.
	if r.ContentLength > 0 {
		if err := h.cfg.Staging.EnsureFree(r.ContentLength); err != nil {
			if !errors.Is(err, staging.ErrNoDiskSpace) {
				internalError(w, r, "staging", err) // its root would not open
				return
			}
			WriteError(w, r, http.StatusInsufficientStorage, "ServiceUnavailable", err.Error())
			return
		}
	}

	// ⚠⚠ Through the SAME body door as PutObject. A part can be aws-chunked
	// too — the current SDKs stream every part as
	// STREAMING-UNSIGNED-PAYLOAD-TRAILER when they attach a checksum — and
	// handing r.Body straight to the staging area writes the length prefixes
	// and chunk signatures INTO the part. The object then assembles from
	// corrupt pieces and nothing reports an error, which is the exact failure
	// chunked.go exists to prevent; this path had been missed (2026-08-16).
	body, _, cerr := h.requestBody(r)
	if cerr != nil {
		writeBodyError(w, r, cerr)
		return
	}
	sums := newChecksumSet(r.Header)
	content := sums.Wrap(body)
	// The object's first bytes: a readable file for an encrypted folder is
	// refused here, not after the last part. Completion asks again, of the
	// object it puts together.
	if partNumber == 1 {
		var head []byte
		head, content = plaindoor.Peek(content)
		if h.refusesPlaintext(w, r, h.door().Upload(ctx, st.ID, key, head)) {
			return
		}
	}

	m, err := h.cfg.Staging.WriteVariablePart(uploadID, partNumber, content, maxPartSize)
	if err == nil {
		// A chunked part is held to its declared decoded length, as a PUT is.
		err = bodyFinish(body)
	}
	if err != nil {
		if bodyMismatched(body) {
			writeBodyError(w, r, ErrDecodedLength)
			return
		}
		// The staging disk failing is the server's, and its words name the
		// staging area's place on the disk; anything else is the part the
		// client sent (too large, cut short).
		if isServerFault(err) {
			internalError(w, r, "staging", err)
			return
		}
		WriteError(w, r, http.StatusBadRequest, "InvalidArgument", err.Error())
		return
	}
	if err := sums.Verify(trailersOf(body)); err != nil {
		// The part stays staged and provably wrong; a retry overwrites it, and
		// a completion that used it would fail its own ETag check anyway.
		status, code := checksumErrorCode(err)
		WriteError(w, r, status, code, err.Error())
		return
	}
	part, _ := m.Part(partNumber)

	// The part's ETag is its md5, and the client will send it back at
	// completion — that round trip is where S3 puts the integrity check, so
	// answering with anything else breaks the check rather than the upload.
	w.Header().Set("ETag", `"`+part.MD5+`"`)
	w.Header().Set("x-amz-request-id", requestID(r))
	w.WriteHeader(http.StatusOK)
}

// completeMultipartUpload assembles the parts into the object.
func (h *Handler) completeMultipartUpload(w http.ResponseWriter, r *http.Request, p *protocolauth.Principal, st *model.Storage, key, uploadID string) {
	ctx := r.Context()
	up, ok := h.upload(uploadID)
	if !ok || up.StorageID != st.ID || up.Key != key {
		WriteError(w, r, http.StatusNotFound, "NoSuchUpload", "the specified upload does not exist")
		return
	}
	set, err := p.ACL(ctx, st)
	if err != nil || !h.writable(p, set, key, h.writeNeed(ctx, st, key)) {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "you do not have write access to this key")
		return
	}
	// ⚠ One completion of an upload at a time. Two that ran together both
	// assembled the same staged parts and wrote the object twice over each
	// other, and the first to finish removed the staging the other was
	// still reading (task #425). The second is refused while the first
	// runs, as S3 refuses an operation that conflicts with one in progress;
	// once the first has finished, the upload is gone and a completion
	// answers NoSuchUpload, as before. The claim is let go when this handler
	// returns, and the handler returns only after the write has stopped
	// (keepalive.go's wait), a client that hung up included.
	release, claimed := h.uploads.claimCompletion(uploadID)
	if !claimed {
		writeOperationAborted(w, r)
		return
	}
	defer release()

	var req CompleteMultipartUpload
	listing := http.MaxBytesReader(w, r.Body, 8<<20)
	if err := xml.NewDecoder(listing).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "MalformedXML", "the completion body could not be parsed")
		return
	}
	// Read to the end of the body: net/http notices a client that hangs up -
	// and cancels the request's context - only once the body is consumed, and
	// a completion whose write runs for minutes must notice one (keepalive.go).
	_, _ = io.Copy(io.Discard, listing)
	if len(req.Parts) == 0 {
		WriteError(w, r, http.StatusBadRequest, "InvalidRequest", "no parts listed")
		return
	}

	m, err := h.cfg.Staging.Manifest(uploadID)
	if err != nil {
		WriteError(w, r, http.StatusNotFound, "NoSuchUpload", "the specified upload does not exist")
		return
	}

	// ⚠ The client's list is checked against what is actually staged, part by
	// part. This is where S3 puts the integrity check for a multipart upload,
	// and skipping it would let a truncated part through — the upload would
	// "succeed" and the object would be quietly wrong.
	sort.Slice(req.Parts, func(i, j int) bool { return req.Parts[i].PartNumber < req.Parts[j].PartNumber })

	// ⚠ Two passes, and the order matters for the ERROR a client sees. A
	// missing or mismatched part is a different mistake from an undersized
	// one — "you listed a part that was never uploaded" tells a client to
	// look at its own bookkeeping, while EntityTooSmall tells it to re-chunk.
	// Checking sizes first would answer the second question to someone asking
	// the first.
	staged := make([]staging.Part, 0, len(req.Parts))
	for _, cp := range req.Parts {
		part, found := m.Part(cp.PartNumber)
		if !found {
			WriteError(w, r, http.StatusBadRequest, "InvalidPart", fmt.Sprintf("part %d was never uploaded", cp.PartNumber))
			return
		}
		if want := strings.Trim(cp.ETag, `"`); want != "" && !strings.EqualFold(want, part.MD5) {
			WriteError(w, r, http.StatusBadRequest, "InvalidPart", fmt.Sprintf("part %d does not match the uploaded bytes", cp.PartNumber))
			return
		}
		staged = append(staged, part)
	}
	// Every part but the last must reach the minimum. Enforced here rather than
	// at upload because S3 does it here — a client that uploads a small part
	// and then abandons the upload has done nothing wrong.
	for i := 0; i < len(staged)-1; i++ {
		if staged[i].Size < minPartSize {
			WriteError(w, r, http.StatusBadRequest, "EntityTooSmall",
				fmt.Sprintf("part %d is %d bytes; every part but the last must be at least %d", staged[i].N, staged[i].Size, minPartSize))
			return
		}
	}

	body, err := h.cfg.Staging.Open(uploadID)
	if err != nil {
		if isServerFault(err) {
			internalError(w, r, "staging", err)
			return
		}
		WriteError(w, r, http.StatusBadRequest, "InvalidPart", err.Error())
		return
	}
	defer body.Close()
	size := body.Size()

	if up.UserID != 0 && h.cfg.Quota != nil {
		if err := h.cfg.Quota.CheckFileOn(ctx, up.UserID, up.StorageID, size, size); err != nil {
			WriteError(w, r, http.StatusRequestEntityTooLarge, "EntityTooLarge", err.Error())
			return
		}
	}

	drv, err := h.cfg.Resolver(st.ID)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "InternalError", "storage unavailable")
		return
	}
	writer, ok := drv.(storage.Writer)
	if !ok {
		WriteError(w, r, http.StatusNotImplemented, "NotImplemented", "this storage does not support writes")
		return
	}

	// Into an encrypted folder only what is encrypted (internal/plaindoor).
	if h.refusesPlaintext(w, r, h.door().Whole(ctx, st.ID, key, body)) {
		return
	}

	etag := m.CompositeETag()
	result := CompleteMultipartUploadResult{
		Location: strings.TrimSuffix(h.publicURL(), "/") + "/" + escapeKeyPath(clientBucket(p, st.Name)) + "/" + escapeKeyPath(clientKey(p, key)),
		Bucket:   clientBucket(p, st.Name), Key: clientKey(p, key), ETag: quoteETag(etag),
	}

	// ⚠⚠ The write runs beside the answer, so a write that takes minutes can
	// keep the connection alive (keepalive.go, issue #159). Everything that
	// can refuse the request up to here has answered with its own status; the
	// keep-alive's wait returns only once commit has, so neither the staged
	// parts nor the request outlive the handler.
	mimeType := up.Mime
	if mimeType == "" {
		mimeType = mimeFor(r, key)
	}
	done := make(chan error, 1)
	go func() {
		done <- h.commitUpload(protocolsync.UploadBegan(ctx, up.Began), r, st, drv, writer, key, uploadID, body, size, mimeType, etag, up.Mtime)
	}()
	started, err := h.cfg.CompleteKeepAlive.wait(w, r, done)

	if err != nil {
		status, code, msg := completionAnswer(err)
		logStorageError(r, status, err)
		if started {
			// The 200 is out: the failure goes in its body, as S3's does.
			writeErrorBody(w, r, code, msg)
			return
		}
		WriteError(w, r, status, code, msg)
		return
	}
	if started {
		writeXMLBody(w, result)
		return
	}
	WriteXML(w, r, http.StatusOK, result)
}

// commitUpload is a completion's long half: the staged parts onto the storage
// as the object, and the bookkeeping after them. It runs beside the answer
// (completeMultipartUpload), so a panic in it is caught here and answered as
// an error - the router's recoverer guards the handler's goroutine, not this
// one.
func (h *Handler) commitUpload(ctx context.Context, r *http.Request, st *model.Storage, drv storage.Driver, writer storage.Writer, key, uploadID string, body io.Reader, size int64, mimeType, etag string, mtime time.Time) (err error) {
	defer func() {
		if v := recover(); v != nil {
			slog.Error("s3api: completion panicked", slog.String("path", r.URL.Path),
				slog.Any("panic", v), slog.String("stack", string(debug.Stack())))
			err = fmt.Errorf("s3api: the completion's write panicked: %v", v)
		}
	}()

	// The last moment at which the bytes this completion is about to replace
	// still exist -- see writehook/overwrite.go. Every S3 client above a size
	// threshold (aws-cli, rclone, restic, Cyberduck, s3fs) switches to
	// multipart, so this is the guard that actually covers a large upload;
	// write.go's single-part guard never runs for one. ⚠ Inside the long half:
	// preserving a large object it replaces is a copy of that object, and
	// as slow.
	done, err := writehook.Overwrite(ctx, st.ID, key)
	if err != nil {
		return &preserveError{err: err}
	}
	defer done()
	ctx, err = filesum.WriteWithMime(ctx, writer, key, body, size, mimeType)
	if err != nil {
		return err
	}

	sctx := context.WithoutCancel(ctx)
	h.sync().Write(sctx, st, key, size, mimeType)
	// As after a PUT: the client's time once the write is over (meta.go).
	h.setMtime(sctx, drv, st, key, mtime)
	if stat, serr := drv.Stat(sctx, key); serr == nil && etag != "" {
		// ⚠ The composite ETag is `md5(concat(part md5s))-N`, NOT the md5 of
		// the object. That is what S3 returns for a multipart upload and what
		// clients store, so reporting the whole-object digest here would make
		// every later comparison fail.
		h.etags.put(etagKey(st.ID, key, stat.Size, stat.Mtime), strings.Trim(etag, `"`))
	}

	h.uploads.drop(uploadID)
	if err := h.cfg.Staging.Remove(uploadID); err != nil {
		// The bytes are already on the driver; leftover staging is the
		// sweeper's problem, not the client's. But the upload is over: what
		// is left must not be taken for one a restart interrupted.
		h.uploads.finish(uploadID)
	}
	return nil
}

// preserveError is a completion the overwrite guard refused: the object it
// would replace could not be kept (writehook.BeforeOverwrite). Its text is
// for the log; the client reads preserveMessage.
type preserveError struct{ err error }

func (e *preserveError) Error() string {
	return "could not preserve the existing object: " + e.err.Error()
}
func (e *preserveError) Unwrap() error { return e.err }

// completionAnswer is the status, code and message a failed completion is
// answered with - the same whether the status line is still to be written or
// the keep-alive has already sent a 200 and the code goes in the body.
func completionAnswer(err error) (int, string, string) {
	var pe *preserveError
	if errors.As(err, &pe) {
		return http.StatusServiceUnavailable, "ServiceUnavailable", preserveMessage
	}
	return storageAnswer(err)
}

// abortMultipartUpload discards the staged parts.
func (h *Handler) abortMultipartUpload(w http.ResponseWriter, r *http.Request, p *protocolauth.Principal, st *model.Storage, key, uploadID string) {
	up, ok := h.upload(uploadID)
	if !ok || up.StorageID != st.ID || up.Key != key {
		// ⚠ Aborting an upload that is already gone is a SUCCESS. Clients
		// abort in a defer; answering 404 turns cleanup into a error path.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	set, err := p.ACL(r.Context(), st)
	if err != nil || !h.writable(p, set, key, "") {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "you do not have write access to this key")
		return
	}
	// ⚠ Not while the upload is being completed: the abort removed the
	// staging the completion was reading, and the object came out short or
	// not at all (task #425). Refused as a second completion is; once the
	// completion has finished, the upload is gone and an abort is the 204
	// above. The abort holds its own claim while it removes, so a completion
	// cannot start under it either.
	release, claimed := h.uploads.claimAbort(uploadID)
	if !claimed {
		writeOperationAborted(w, r)
		return
	}
	defer release()
	h.uploads.drop(uploadID)
	if err := h.cfg.Staging.Remove(uploadID); err != nil {
		h.uploads.finish(uploadID)
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeOperationAborted refuses a request that conflicts with an operation
// running on the same upload: S3's 409 OperationAborted, in S3's words.
func writeOperationAborted(w http.ResponseWriter, r *http.Request) {
	WriteError(w, r, http.StatusConflict, "OperationAborted",
		"A conflicting conditional operation is currently in progress against this resource. Try again.")
}

// listParts reports what is staged, so a client can resume.
func (h *Handler) listParts(w http.ResponseWriter, r *http.Request, p *protocolauth.Principal, st *model.Storage, key, uploadID string) {
	up, ok := h.upload(uploadID)
	if !ok || up.StorageID != st.ID || up.Key != key {
		WriteError(w, r, http.StatusNotFound, "NoSuchUpload", "the specified upload does not exist")
		return
	}
	set, err := p.ACL(r.Context(), st)
	if err != nil || !h.writable(p, set, key, "") {
		WriteError(w, r, http.StatusForbidden, "AccessDenied", "you do not have write access to this key")
		return
	}
	m, err := h.cfg.Staging.Manifest(uploadID)
	if err != nil {
		WriteError(w, r, http.StatusNotFound, "NoSuchUpload", "the specified upload does not exist")
		return
	}
	out := ListPartsResult{Bucket: clientBucket(p, st.Name), Key: clientKey(p, key), UploadID: uploadID, MaxParts: staging.MaxParts, Parts: []PartEntry{}}
	parts := append([]staging.Part(nil), m.Parts...)
	sort.Slice(parts, func(i, j int) bool { return parts[i].N < parts[j].N })
	for _, pt := range parts {
		out.Parts = append(out.Parts, PartEntry{PartNumber: pt.N, Size: pt.Size, ETag: `"` + pt.MD5 + `"`})
	}
	WriteXML(w, r, http.StatusOK, out)
}

// partNumberFrom reads the part-number query parameter.
func partNumberFrom(r *http.Request) (int, error) {
	v := r.URL.Query().Get("partNumber")
	if v == "" {
		return 0, errors.New("missing partNumber")
	}
	return strconv.Atoi(v)
}

// ─────────────────────── the upload registry ───────────────────────

// uploadRegistry remembers where each in-flight multipart upload is headed,
// and which of them a completion or an abort is running for.
type uploadRegistry struct {
	mu      sync.Mutex
	m       map[string]uploadKey
	inCompl map[string]struct{}
	inAbort map[string]int
	// over holds the uploads that ended with their staging left behind.
	over map[string]struct{}
}

// finish says that id is over although its staging could not be removed.
func (u *uploadRegistry) finish(id string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.over == nil {
		u.over = map[string]struct{}{}
	}
	u.over[id] = struct{}{}
}

func (u *uploadRegistry) finished(id string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	_, over := u.over[id]
	return over
}

// claimCompletion marks id's completion as running and reports whether it
// was free to: not while another completion or an abort of it runs.
// release, safe to call more than once, frees it again; a refused claim
// has nothing to release.
func (u *uploadRegistry) claimCompletion(id string) (release func(), claimed bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if _, busy := u.inCompl[id]; busy || u.inAbort[id] > 0 {
		return func() {}, false
	}
	if u.inCompl == nil {
		u.inCompl = map[string]struct{}{}
	}
	u.inCompl[id] = struct{}{}
	return u.releaser(func() { delete(u.inCompl, id) }), true
}

// claimAbort marks an abort of id as running and reports whether it was
// free to: not while a completion of it runs. Aborts do not refuse each
// other - removing an upload twice removes it once - so they are counted.
func (u *uploadRegistry) claimAbort(id string) (release func(), claimed bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if _, busy := u.inCompl[id]; busy {
		return func() {}, false
	}
	if u.inAbort == nil {
		u.inAbort = map[string]int{}
	}
	u.inAbort[id]++
	return u.releaser(func() {
		if u.inAbort[id]--; u.inAbort[id] <= 0 {
			delete(u.inAbort, id)
		}
	}), true
}

// completing reports whether a completion of id is running.
func (u *uploadRegistry) completing(id string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	_, busy := u.inCompl[id]
	return busy
}

// releaser is a claim's release: free runs once, under the lock, however
// often release is called.
func (u *uploadRegistry) releaser(free func()) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			u.mu.Lock()
			defer u.mu.Unlock()
			free()
		})
	}
}

func (u *uploadRegistry) put(id string, k uploadKey) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.m == nil {
		u.m = map[string]uploadKey{}
	}
	u.m[id] = k
}

func (u *uploadRegistry) get(id string) (uploadKey, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	k, ok := u.m[id]
	return k, ok
}

func (u *uploadRegistry) drop(id string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.m, id)
}

// publicURL is the address a completed upload's Location is built on.
func (h *Handler) publicURL() string {
	if h.cfg.PublicURLFunc != nil {
		return h.cfg.PublicURLFunc()
	}
	return h.cfg.PublicURL
}
