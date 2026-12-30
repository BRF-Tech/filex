package handlers

// A file request's upload in parts (task #538).
//
// A file request took every file in ONE multipart request (handleDrop). Behind
// a proxy that caps a request body - Cloudflare's 100 MB, an nginx
// `client_max_body_size`, a Caddy `request_body max_size` - a larger file
// could never arrive: the proxy answered 413 before filex saw a byte. A
// signed-in upload never had the problem, because it goes through the staged
// protocol (upload_staged.go) in parts of FILEX_UPLOAD_CHUNK_SIZE. This file
// opens that same machinery to a file request, bound to the link:
//
//	POST   /api/public/d/{token}/upload/begin           — the files, held to the link's rules → an id per file
//	PUT    /api/public/d/{token}/upload/{id}            — one part, Content-Range as the staged protocol's
//	GET    /api/public/d/{token}/upload/{id}            — how much of a file has arrived (resume)
//	POST   /api/public/d/{token}/upload/{batch}/finish  — the submission: lands exactly as a multipart one
//	DELETE /api/public/d/{token}/upload/{batch}         — give up; the parts are removed
//
// ⚠⚠ No second set of rules. Begin holds the files to the link's rules with
// the very helpers the multipart upload asks (openDropLink, checkDropFiles,
// dropUploader, refusesE2E), before a single part is taken, and finish asks
// them again against what arrived and then hands the submission to the same
// deliverDrop: the same claim against the link's cap, the same submission
// folder, the same writes (Manager.IngestStagedFile is IngestFile for staged
// bytes), the same one notification and the same answer. A part is placed by
// the staged protocol's own chunk path (StagedUpload.placeChunk).
//
// ⚠ An anonymous upload has NO staged_uploads row until it is finished: it is
// held here, in memory, by the link that began it. So an upload id of a file
// request means nothing to /api/files/upload/{id} (no row), nothing to another
// link (another share), and a signed-in upload's id means nothing here. The
// ids are random UUIDs. A restart forgets the uploads still arriving; their
// parts are swept as orphans by the staging sweeper.
//
// Bounded, because anybody holding the link can open one:
//   - at most dropPartsPerClient uploads open per address, dropPartsPerLink
//     per link and dropPartsOpenMax in all;
//   - the files open on a link count against what its total cap leaves;
//   - the bytes declared by every open upload, and this one, must fit the
//     staging disk (staging.Area.EnsureFree) and the link creator's quota;
//   - an upload idle for dropPartsIdle (or the staging TTL when shorter) is
//     ended and its parts removed - by the sweeper (StagingTenant) and by the
//     next begin, whichever comes first.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/shortlink"
	"github.com/brf-tech/filex/backend/internal/staging"
)

const (
	// dropPartsIdle is how long an upload of a file request waits for its
	// next part before it is ended. A browser that lost the connection
	// resumes well within it; a closed tab never comes back for it.
	dropPartsIdle = time.Hour
	// dropPartsPerClient is how many uploads one address may have open at
	// once (an IPv6 address counts by its /64, shortlink.ClientKey). A page
	// opens one per submission; four leaves room for a second tab.
	dropPartsPerClient = 4
	// dropPartsPerLink is how many uploads one link may have open at once,
	// from every address together.
	dropPartsPerLink = 32
	// dropPartsOpenMax is how many uploads of every link together may be
	// open at once.
	dropPartsOpenMax = 512
	// dropBeginBodyMax caps begin's JSON: names and sizes, never bytes.
	dropBeginBodyMax = 1 << 20
)

// dropBatch is one submission of a file request arriving in parts.
type dropBatch struct {
	id      string
	shareID int64
	// owner is the link creator, whose quota the bytes count against.
	owner  int64
	client string
	// uploader is the visitor's name, already through dropUploader.
	uploader string
	note     string
	files    []dropPart
	bytes    int64
	touched  time.Time
	// finishing is set while finish writes the submission: no part is taken
	// and no second finish starts.
	finishing bool
}

// dropPart is one file of a batch: its staging id, its name as it will be
// saved and its declared size.
type dropPart struct {
	id   string
	name string
	size int64
}

// dropUploads holds the open batches of every file request.
type dropUploads struct {
	mu      sync.Mutex
	batches map[string]*dropBatch
	parts   map[string]*dropBatch
}

func newDropUploads() *dropUploads {
	return &dropUploads{batches: map[string]*dropBatch{}, parts: map[string]*dropBatch{}}
}

// held is how many files the open batches of a link count on.
func (u *dropUploads) held(shareID int64) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	n := 0
	for _, b := range u.batches {
		if b.shareID == shareID {
			n += len(b.files)
		}
	}
	return n
}

// bytes is what the open batches declared: of one owner (owner > 0), or of
// every batch (owner 0).
func (u *dropUploads) bytes(owner int64) int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	var n int64
	for _, b := range u.batches {
		if owner == 0 || b.owner == owner {
			n += b.bytes
		}
	}
	return n
}

// admit opens b when it fits every cap on open uploads, and reports false
// when it does not.
func (u *dropUploads) admit(b *dropBatch) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.batches) >= dropPartsOpenMax {
		return false
	}
	perLink, perClient := 0, 0
	for _, o := range u.batches {
		if o.shareID == b.shareID {
			perLink++
		}
		if o.client == b.client {
			perClient++
		}
	}
	if perLink >= dropPartsPerLink || (b.client != "" && perClient >= dropPartsPerClient) {
		return false
	}
	u.batches[b.id] = b
	for _, f := range b.files {
		u.parts[f.id] = b
	}
	return true
}

// part is the open file id of the link shareID, and the batch it belongs to.
func (u *dropUploads) part(shareID int64, id string, now time.Time) (*dropBatch, dropPart, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	b, ok := u.parts[id]
	if !ok || b.shareID != shareID {
		return nil, dropPart{}, false
	}
	for _, f := range b.files {
		if f.id == id {
			b.touched = now
			return b, f, true
		}
	}
	return nil, dropPart{}, false
}

// takesParts reports whether b still takes parts: open, not being finished.
func (u *dropUploads) takesParts(b *dropBatch) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.batches[b.id] == b && !b.finishing
}

// take marks the batch id of the link shareID as being finished, so no part
// lands in it from here on and no second finish starts.
func (u *dropUploads) take(shareID int64, id string) (*dropBatch, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	b, ok := u.batches[id]
	if !ok || b.shareID != shareID || b.finishing {
		return nil, false
	}
	b.finishing = true
	return b, true
}

// reopen hands a taken batch back to its visitor: a finish that found a part
// missing, which the visitor can still send.
func (u *dropUploads) reopen(b *dropBatch, now time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	b.finishing = false
	b.touched = now
}

// forget ends b here. Its staging is the caller's to remove (or to have
// handed over).
func (u *dropUploads) forget(b *dropBatch) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.batches[b.id] == b {
		delete(u.batches, b.id)
	}
	for _, f := range b.files {
		if u.parts[f.id] == b {
			delete(u.parts, f.id)
		}
	}
}

// batch is the open batch id of the link shareID.
func (u *dropUploads) batch(shareID int64, id string) (*dropBatch, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	b, ok := u.batches[id]
	if !ok || b.shareID != shareID || b.finishing {
		return nil, false
	}
	return b, true
}

// expire ends every batch idle since before cutoff, and returns them.
func (u *dropUploads) expire(cutoff time.Time) []*dropBatch {
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []*dropBatch
	for id, b := range u.batches {
		if b.finishing || !b.touched.Before(cutoff) {
			continue
		}
		out = append(out, b)
		delete(u.batches, id)
		for _, f := range b.files {
			delete(u.parts, f.id)
		}
	}
	return out
}

// holds reports whether id is a file of an open batch.
func (u *dropUploads) holds(id string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	_, ok := u.parts[id]
	return ok
}

// uploads is the drop's open chunked uploads, made on first use so a Drop
// built by hand (the tests) has them too.
func (h *Drop) uploads() *dropUploads {
	h.partsOnce.Do(func() { h.parts = newDropUploads() })
	return h.parts
}

// staged is the staged-upload machinery a chunked upload uses, or nil when
// this instance cannot stage (no staging directory, no ops queue).
func (h *Drop) staged() *StagedUpload {
	if h == nil || h.Manager == nil || !h.Manager.Staged.StagedReady() {
		return nil
	}
	return h.Manager.Staged
}

// ChunkSize is the part size a file request's page sends a large upload in,
// or 0 when this instance cannot take one in parts and the page sends every
// upload whole, as before. It is the instance's FILEX_UPLOAD_CHUNK_SIZE, the
// size a signed-in upload's parts have: one setting keeps every request
// under a proxy's body limit.
func (h *Drop) ChunkSize() int64 {
	s := h.staged()
	if s == nil {
		return 0
	}
	return s.StagedThreshold()
}

// partsIdle is how long an upload may wait for its next part: dropPartsIdle,
// or the staging TTL when that is shorter, so the sweeper never finds an
// orphan the link still waits on.
func (h *Drop) partsIdle() time.Duration {
	idle := dropPartsIdle
	if s := h.staged(); s != nil && s.TTL > 0 && s.TTL < idle {
		idle = s.TTL
	}
	return idle
}

// HoldsStaging is StagingTenant's: a file of an open upload.
func (h *Drop) HoldsStaging(id string) bool { return h.uploads().holds(id) }

// ExpireStaging is StagingTenant's: every upload idle for longer than
// partsIdle ends, and its parts are removed.
func (h *Drop) ExpireStaging(now time.Time) {
	for _, b := range h.uploads().expire(now.Add(-h.partsIdle())) {
		h.removeParts(b, nil)
		slog.Info("file request: unfinished upload expired",
			slog.Int64("share_id", b.shareID),
			slog.Int("files", len(b.files)),
			slog.Int64("declared_bytes", b.bytes))
	}
}

// removeParts removes the staging of every file of b, but those keep names:
// staging a write has taken over. Each is removed under its session lock, so
// a part still being placed finishes first.
func (h *Drop) removeParts(b *dropBatch, keep map[string]bool) {
	if h.Manager == nil || h.Manager.Staged == nil || h.Manager.Staged.Area == nil {
		return
	}
	s := h.Manager.Staged
	for _, f := range b.files {
		if keep[f.id] {
			continue
		}
		unlock := s.sessions.Lock(f.id)
		if err := s.Area.Remove(f.id); err != nil {
			slog.Warn("file request: remove unfinished parts", slog.String("id", f.id), slog.String("err", err.Error()))
		}
		unlock()
	}
}

// ─────────────── POST /api/public/d/{token}/upload/begin ───────────────

type dropBeginRequest struct {
	Files []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	} `json:"files"`
	UploaderName string `json:"uploader_name"`
	Note         string `json:"note"`
	PIN          string `json:"pin"`
}

// dropBeginFile is a file of begin's answer: where its parts go and how big
// each is. Nothing about the folder, its storage or its owner.
type dropBeginFile struct {
	ID        string `json:"id"`
	Size      int64  `json:"size"`
	ChunkSize int64  `json:"chunk_size"`
}

// ChunkBegin opens an upload in parts. Every rule of the link is asked here,
// before one part is taken, by the multipart upload's own helpers; the bot
// check's pass and the per-address rate count once for the whole submission,
// as a multipart upload's do.
func (h *Drop) ChunkBegin(w http.ResponseWriter, r *http.Request) {
	tok := pathParam(r, "token")
	s := h.staged()
	if s == nil {
		h.refuse(w, r, http.StatusServiceUnavailable, map[string]any{"error": "storage_unavailable"})
		return
	}
	if !h.limiter.allow(clientIP(r)) {
		h.refuse(w, r, http.StatusTooManyRequests, map[string]any{"error": "rate_limited"})
		return
	}
	if !h.Captcha.GateDropUpload(w, r, tok) {
		return
	}
	var req dropBeginRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, dropBeginBodyMax)).Decode(&req); err != nil {
		h.refuse(w, r, http.StatusBadRequest, map[string]any{"error": "bad_request"})
		return
	}
	r, l, ok := h.openDropLink(w, r, tok, req.PIN, true)
	if !ok {
		return
	}
	now := time.Now()
	h.ExpireStaging(now)

	raws := make([]string, len(req.Files))
	sizes := make([]int64, len(req.Files))
	var total, largest int64
	for i, f := range req.Files {
		if f.Size < 0 {
			h.refuse(w, r, http.StatusBadRequest, map[string]any{"error": "bad_request"})
			return
		}
		raws[i], sizes[i] = f.Name, f.Size
		total += f.Size
		if f.Size > largest {
			largest = f.Size
		}
	}
	u := h.uploads()
	names, ok := h.checkDropFiles(w, r, l, raws, sizes, u.held(l.sh.ID))
	if !ok {
		return
	}
	uploader, ok := h.dropUploader(w, r, req.UploaderName)
	if !ok {
		return
	}
	// Who may encrypt, judged now against the folder the submission would
	// land in, and again at finish against the one it does.
	if _, subRel := h.submissionFolder(r.Context(), l, uploader); h.refusesE2E(w, r, l.sh, l.st, subRel, names) {
		return
	}
	// The link creator's ceiling for everything the link's open uploads will
	// write, this one included. Asked again for each file as it is written.
	owner := quotastore.OwnerFrom(r.Context())
	if owner > 0 {
		if err := h.Manager.checkQuota(r.Context(), l.st.ID, largest, total+u.bytes(owner)); err != nil {
			h.failWrite(w, r, err, "begin", l.st, l.node.Path, len(names))
			return
		}
	}
	// The staging disk, for every open upload's declared bytes and these.
	if err := s.Area.EnsureFree(total + u.bytes(0)); err != nil {
		slog.Warn("file request: staging disk too full for an upload in parts",
			slog.Int64("share_id", l.sh.ID), slog.Int64("declared_bytes", total))
		h.refuse(w, r, http.StatusServiceUnavailable, map[string]any{"error": "storage_unavailable"})
		return
	}

	b := &dropBatch{
		id: uuid.NewString(), shareID: l.sh.ID, owner: owner,
		client: shortlink.ClientKey(clientIP(r)), uploader: uploader, note: req.Note,
		bytes: total, touched: now,
	}
	answer := make([]dropBeginFile, len(names))
	for i := range names {
		chunk, err := s.effectiveChunk(0, sizes[i])
		if err != nil {
			h.refuse(w, r, http.StatusRequestEntityTooLarge, map[string]any{"error": "file_too_large", "max_file_size_mb": l.ds.MaxFileSizeMB})
			return
		}
		b.files = append(b.files, dropPart{id: uuid.NewString(), name: names[i], size: sizes[i]})
		answer[i] = dropBeginFile{ID: b.files[i].id, Size: sizes[i], ChunkSize: chunk}
	}
	if !u.admit(b) {
		h.refuse(w, r, http.StatusTooManyRequests, map[string]any{"error": "rate_limited"})
		return
	}
	for i, f := range b.files {
		if _, err := s.Area.Create(f.id, f.size, answer[i].ChunkSize, ""); err != nil {
			u.forget(b)
			h.removeParts(b, nil)
			h.failWrite(w, r, err, "begin", l.st, l.node.Path, len(names))
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"batch":      b.id,
		"files":      answer,
		"expires_at": now.Add(h.partsIdle()),
	})
}

// ─────────────── PUT /api/public/d/{token}/upload/{id} ───────────────

// ChunkPut takes one part of a file of an open upload. The link is asked
// again (still a file request, still open, its folder and storage still
// there); its PIN is not, the upload's id proves begin asked it.
func (h *Drop) ChunkPut(w http.ResponseWriter, r *http.Request) {
	s := h.staged()
	if s == nil {
		h.refuse(w, r, http.StatusServiceUnavailable, map[string]any{"error": "storage_unavailable"})
		return
	}
	r, l, ok := h.openDropLink(w, r, pathParam(r, "token"), "", false)
	if !ok {
		return
	}
	u := h.uploads()
	b, f, ok := u.part(l.sh.ID, pathParam(r, "id"), time.Now())
	if !ok {
		h.refuse(w, r, http.StatusNotFound, map[string]any{"error": "not_found"})
		return
	}
	m, done := s.placeChunk(w, r, f.id, func(w http.ResponseWriter) bool {
		// Ended, or being finished, while this part was arriving.
		if !u.takesParts(b) {
			h.refuse(w, r, http.StatusNotFound, map[string]any{"error": "not_found"})
			return false
		}
		return true
	}, h.partRefused)
	if done {
		return
	}
	h.writePartState(w, f, m)
}

// ─────────────── GET /api/public/d/{token}/upload/{id} ───────────────

// ChunkStatus says how much of a file of an open upload has arrived: where a
// page that lost a part's answer resumes.
func (h *Drop) ChunkStatus(w http.ResponseWriter, r *http.Request) {
	s := h.staged()
	if s == nil {
		h.refuse(w, r, http.StatusServiceUnavailable, map[string]any{"error": "storage_unavailable"})
		return
	}
	r, l, ok := h.openDropLink(w, r, pathParam(r, "token"), "", false)
	if !ok {
		return
	}
	_, f, ok := h.uploads().part(l.sh.ID, pathParam(r, "id"), time.Now())
	if !ok {
		h.refuse(w, r, http.StatusNotFound, map[string]any{"error": "not_found"})
		return
	}
	m, err := s.Area.Manifest(f.id)
	if err != nil {
		h.partRefused(w, r, err)
		return
	}
	h.writePartState(w, f, m)
}

// writePartState answers where a file stands: its offset (the first byte not
// yet held, where the next part starts), what arrived in all, and its size.
func (h *Drop) writePartState(w http.ResponseWriter, f dropPart, m *staging.Manifest) {
	var offset, received int64
	if m != nil {
		offset, received = m.Offset(), m.Received()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": f.id, "offset": offset, "received": received, "total_size": f.size,
		"expires_at": time.Now().Add(h.partsIdle()),
	})
}

// partRefused answers a part the staging did not take, with the codes the
// file request's page knows: a part that did not arrive whole is sent again
// (`code: SHORT_CHUNK`, as the staged protocol says it), a full disk is the
// storage's, and nothing the staging says about itself reaches the visitor.
func (h *Drop) partRefused(w http.ResponseWriter, r *http.Request, err error) {
	if h.refuseChecksum(w, r, http.StatusBadRequest, err) {
		return
	}
	switch {
	case errors.Is(err, staging.ErrNotFound), errors.Is(err, staging.ErrBadID):
		h.refuse(w, r, http.StatusNotFound, map[string]any{"error": "not_found"})
	case errors.Is(err, staging.ErrBadPart):
		h.refuse(w, r, http.StatusBadRequest, map[string]any{"error": "bad_request"})
	case errors.Is(err, staging.ErrShortPart), errors.Is(err, io.ErrUnexpectedEOF):
		// A body that ended early - the shape a visitor's dropped connection
		// takes - is a part that did not arrive whole, not an outage to page
		// on: the page asks where the file stands and sends the part again.
		h.refuse(w, r, http.StatusBadRequest, map[string]any{"error": "short_chunk", "code": "SHORT_CHUNK"})
	default:
		h.failWrite(w, r, err, "part", nil, "", 0)
	}
}

// ─────────────── POST /api/public/d/{token}/upload/{batch}/finish ───────────────

// ChunkFinish lands a submission whose parts have all arrived, exactly as a
// multipart one lands: the link's rules asked again against what arrived,
// then deliverDrop. A part still missing hands the upload back (409
// `incomplete`, the file's id) so the page can send it; any other refusal
// ends the upload and removes its parts.
func (h *Drop) ChunkFinish(w http.ResponseWriter, r *http.Request) {
	s := h.staged()
	if s == nil {
		h.refuse(w, r, http.StatusServiceUnavailable, map[string]any{"error": "storage_unavailable"})
		return
	}
	// Past here the work is the server's own, as in handleDrop: a proxy that
	// stops waiting must not cut a submission in half.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), dropWriteCeiling)
	defer cancel()
	r = r.WithContext(ctx)
	r, l, ok := h.openDropLink(w, r, pathParam(r, "token"), "", false)
	if !ok {
		return
	}
	u := h.uploads()
	b, ok := u.take(l.sh.ID, pathParam(r, "id"))
	if !ok {
		h.refuse(w, r, http.StatusNotFound, map[string]any{"error": "not_found"})
		return
	}
	// A part still being placed lands before the parts are counted: each
	// session lock is taken once, after which none takes another part.
	for _, f := range b.files {
		s.sessions.Lock(f.id)()
	}
	for _, f := range b.files {
		m, err := s.Area.Manifest(f.id)
		if err != nil || !m.Complete() || m.TotalSize != f.size {
			u.reopen(b, time.Now())
			h.refuse(w, r, http.StatusConflict, map[string]any{"error": "incomplete", "id": f.id})
			return
		}
	}

	written := map[string]bool{}
	defer func() {
		u.forget(b)
		// What no write took over: refused before its turn, or never reached.
		h.removeParts(b, written)
	}()
	raws := make([]string, len(b.files))
	sizes := make([]int64, len(b.files))
	for i, f := range b.files {
		raws[i], sizes[i] = f.name, f.size
	}
	names, ok := h.checkDropFiles(w, r, l, raws, sizes, u.held(l.sh.ID)-len(b.files))
	if !ok {
		return
	}
	sub, subRel := h.submissionFolder(r.Context(), l, b.uploader)
	if h.refusesE2E(w, r, l.sh, l.st, subRel, names) {
		return
	}
	h.deliverDrop(w, r, l, sub, subRel, b.uploader, b.note, len(names),
		func(ctx context.Context, i int) (*model.Node, error) {
			// IngestStagedFile consumes the staging whatever happens.
			written[b.files[i].id] = true
			return h.Manager.IngestStagedFile(ctx, l.st, subRel, names[i], b.files[i].id, b.files[i].size)
		})
}

// ─────────────── DELETE /api/public/d/{token}/upload/{batch} ───────────────

// ChunkAbort ends an open upload the visitor gave up on and removes its parts
// at once, rather than when it would have expired. Asked of a link that has
// since closed too: it only ever removes.
func (h *Drop) ChunkAbort(w http.ResponseWriter, r *http.Request) {
	sh, err := linkAt(r.Context(), h.Store, pathParam(r, "token"), model.DoorUpload)
	if err != nil {
		h.refuse(w, r, http.StatusNotFound, map[string]any{"error": "not_found"})
		return
	}
	u := h.uploads()
	b, ok := u.take(sh.ID, pathParam(r, "id"))
	if !ok {
		h.refuse(w, r, http.StatusNotFound, map[string]any{"error": "not_found"})
		return
	}
	u.forget(b)
	h.removeParts(b, nil)
	w.WriteHeader(http.StatusNoContent)
}
