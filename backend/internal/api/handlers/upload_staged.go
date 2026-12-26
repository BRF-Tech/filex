package handlers

// Staged uploads — the driver-agnostic, resumable write path.
//
//	POST   /api/files/upload/begin      {path,name,size,mime,hash?,chunk_size?}
//	                                    → {id, chunk_size, offset}
//	PUT    /api/files/upload/{id}       Content-Range: bytes A-B/total → {offset}
//	GET    /api/files/upload/{id}       → {offset, state, error?}
//	POST   /api/files/upload/{id}/commit→ {op_id, node_id}
//	DELETE /api/files/upload/{id}       → abort + delete staging
//
// filex takes the bytes into its own staging area first (internal/staging),
// acknowledges them, and transfers them to the storage driver afterwards
// through internal/ops. That is what makes it work on EVERY driver: the old
// chunked path (upload.go) needs storage.MultipartUploader, which only the S3
// driver implements, and on that path the browser PUTs its parts straight to S3
// so filex never sees the bytes at all.
//
// The legacy `?action=upload` multipart path (manager_mutate.go vfUpload) is
// untouched and stays the small-file fast path.
//
// ⚠ Nothing here calls r.ParseMultipartForm — the chunk body IS the request
// body. That keeps this surface out of the /tmp/multipart-* leak that filled
// 29 GB on fm.example.com in two hours (v0.13.4). Our own temp files get the
// equivalent discipline in internal/staging plus the sweeper below.

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/keylock"
	"github.com/brf-tech/filex/backend/internal/metrics"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/realtime"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/staging"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/throughput"
	"github.com/brf-tech/filex/backend/internal/writegate"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// minStagingChunk is the smallest part size a client may ask for. The real
// protection against a pathological manifest is staging.MaxParts; this floor
// just keeps the per-part bookkeeping from dwarfing the data.
const minStagingChunk = 4096

// maxStagingChunk caps a single PUT body, so one request cannot be asked to
// buffer an unbounded amount of work before the offset can advance.
const maxStagingChunk = 256 << 20

// StagedUpload is the HTTP surface of the staged upload protocol plus the
// transfer worker that ops calls back into.
type StagedUpload struct {
	// A retry of a part must not change the bytes during digest verification.
	sessions     keylock.Map
	reservations keylock.Map
	// The resumable uploads a request is sending bytes to now
	// (upload_resumable.go).
	transfers resumableTransfers
	// readmit is the chain of gates in front of the upload routes (AttachReadmit).
	readmit func(http.Handler) http.Handler
	Store   db.Store
	Manager *Manager
	Area    *staging.Area
	Ops     *ops.Service
	Quota   *quota.Service
	ACL     *acl.Resolver

	// ChunkSize is the default part size handed to clients that do not ask.
	ChunkSize int64
	// TTL is how long an idle staging directory survives the sweeper.
	TTL time.Duration

	// copyAsVersion keeps a copy of what is at key as a version of node
	// (versioning CopyAsVersion). nil: this instance keeps no versions of what
	// a write replaces.
	copyAsVersion writehook.KeepAsVersionFunc

	// tenants are the other holders of staging directories this handler did
	// not open and has no row for: a file request's chunked upload
	// (drop_chunked.go). The sweeper asks them before it takes a directory
	// it would call an orphan, and lets them end their own idle uploads.
	tenantsMu sync.Mutex
	tenants   []StagingTenant
}

// StagingTenant holds staging directories with no staged_uploads row behind
// them: uploads still arriving, which become rows (or are removed) when they
// end.
type StagingTenant interface {
	// HoldsStaging reports whether id is a directory the tenant still uses.
	HoldsStaging(id string) bool
	// ExpireStaging ends, and removes the staging of, every upload of the
	// tenant idle for longer than it allows.
	ExpireStaging(now time.Time)
}

// AttachTenant registers another holder of staging directories (see
// StagingTenant). Nil-safe on both sides.
func (h *StagedUpload) AttachTenant(t StagingTenant) {
	if h == nil || t == nil {
		return
	}
	h.tenantsMu.Lock()
	defer h.tenantsMu.Unlock()
	h.tenants = append(h.tenants, t)
}

// AttachVersions wires the keeper of content written while an upload waited
// for its transfer (keepWrittenSince).
func (h *StagedUpload) AttachVersions(keep writehook.KeepAsVersionFunc) { h.copyAsVersion = keep }

func (h *StagedUpload) stagingTenants() []StagingTenant {
	h.tenantsMu.Lock()
	defer h.tenantsMu.Unlock()
	return append([]StagingTenant(nil), h.tenants...)
}

// NewStagedUpload constructs the handler. mgr carries the post-write hooks
// (search index, thumbnails, parent lookup, realtime) so the committed bytes go
// through exactly the same door as a plain upload rather than a parallel one.
func NewStagedUpload(store db.Store, mgr *Manager, area *staging.Area, opsSvc *ops.Service, q *quota.Service, chunkSize int64, ttl time.Duration) *StagedUpload {
	if chunkSize <= 0 {
		chunkSize = 8 << 20
	}
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	return &StagedUpload{Store: store, Manager: mgr, Area: area, Ops: opsSvc, Quota: q, ChunkSize: chunkSize, TTL: ttl}
}

// AttachACL wires the RBAC resolver. Begin gates on the destination directory
// through the manager's resolveAdapterDir; every later call re-checks the
// stored key, because an upload id is not a capability.
func (h *StagedUpload) AttachACL(r *acl.Resolver) { h.ACL = r }

// AttachReadmit wires the gates a request passed on its way here, judging it
// by what the database says now (auth.Readmit first). stillAllowed asks them.
func (h *StagedUpload) AttachReadmit(gates func(http.Handler) http.Handler) { h.readmit = gates }

// ── begin ───────────────────────────────────────────────────────────────────

type beginRequest struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Filename  string `json:"filename,omitempty"` // alias, matches upload.go
	Size      int64  `json:"size"`
	Mime      string `json:"mime,omitempty"`
	Hash      string `json:"hash,omitempty"` // "sha256:<hex>" or "md5:<hex>"
	ChunkSize int64  `json:"chunk_size,omitempty"`

	// expect is the resumable protocol's precondition (upload_expect.go):
	// this one takes it at commit, in the query.
	expect string
}

// Begin reserves a staging directory for a new upload.
func (h *StagedUpload) Begin(w http.ResponseWriter, r *http.Request) {
	if !h.enabled(w) {
		return
	}
	var req beginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	if req.Name == "" {
		req.Name = req.Filename
	}
	row, ok := h.reserve(w, r, req)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":         row.ID,
		"chunk_size": row.ChunkSize,
		"chunkSize":  row.ChunkSize, // camelCase alias — see docs/UPLOADS.md
		"offset":     int64(0),
		"total_size": req.Size,
		"state":      row.State,
		"expires_at": row.ExpiresAt,
	})
}

// reserve checks everything a new upload is held to and opens its staging
// directory and its row. It is the one door of both protocols that stage a
// person's upload: Begin, and the resumable upload an operating system speaks
// (upload_resumable.go). A refusal is answered here, and ok is false.
func (h *StagedUpload) reserve(w http.ResponseWriter, r *http.Request, req beginRequest) (row *model.StagedUpload, ok bool) {
	// resolveAdapterDir is the shared first half of every mutation: adapter
	// split, `..` rejection, tenant-scoped storage lookup and the ≥editor ACL
	// check on the destination directory. Reused rather than re-implemented on
	// purpose — a second copy of path sanitisation is a second place to get it
	// wrong.
	st, destRel, _, ok := h.Manager.resolveAdapterDir(w, r, req.Path, "")
	if !ok {
		return nil, false
	}
	if st.ReadOnly {
		writeReadOnly(w, r, http.StatusForbidden)
		return nil, false
	}
	name, nameErr := checkUploadName(req.Name)
	if nameErr != nil {
		// A file that already has a name refused for a control character is
		// written to as it is (keepsExistingName); only a NEW one is refused.
		base := path.Base(req.Name)
		exists := func() bool {
			drv, err := h.Manager.StorageResolver(st.ID)
			if err != nil {
				return false
			}
			_, serr := drv.Stat(r.Context(), path.Join(destRel, base))
			return serr == nil
		}
		if !keepsExistingName(nameErr, exists) {
			writeNameRefusal(w, r, nameErr)
			return nil, false
		}
		name = base
	}
	if req.Size < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad size"})
		return nil, false
	}
	if req.Hash != "" {
		if _, _, err := parseDeclaredHash(req.Hash); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return nil, false
		}
	}
	fullRel := path.Join(destRel, name)
	if gate(w, r, h.ACL, st.ID, writegate.Writes(fullRel)) {
		return nil, false
	}

	chunk, err := h.effectiveChunk(req.ChunkSize, req.Size)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return nil, false
	}

	drv, err := h.Manager.StorageResolver(st.ID)
	if err != nil {
		writeInternal(w, r, "no driver", err)
		return nil, false
	}
	if _, isWriter := drv.(storage.Writer); !isWriter {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "driver does not support write"})
		return nil, false
	}
	// Early, cheap conflict feedback: refuse now rather than after the user has
	// pushed 4 GB into a name that is already a folder. Re-checked at commit,
	// which is the authoritative moment.
	if err := storage.EnsureFileTarget(r.Context(), drv, fullRel); err != nil {
		writeDriverErr(w, r, "", err)
		return nil, false
	}
	// resolveAdapterDir asked only for the folder's level: adding a file is
	// files.create, replacing one that is there is files.modify.
	stagedNeed := perm.FilesCreate
	_, serr := drv.Stat(r.Context(), fullRel)
	// A name longer than the storage holds is refused HERE, before the
	// client pushes the bytes: a local disk answers the Stat itself with
	// ENAMETOOLONG. It used to be found at commit, after the whole transfer
	// (task #238).
	if storage.IsNameTooLong(serr) {
		writeNameRefusal(w, r, serr)
		return nil, false
	}
	if serr == nil {
		stagedNeed = perm.FilesModify
	}
	if !h.Manager.require(w, r, st, fullRel, stagedNeed, "insufficient permission") {
		return nil, false
	}
	// Asked again at commit, which is the moment that counts; asked here so a
	// client whose file is already there does not send it first.
	if !uploadExpectHolds(r.Context(), h.Store, h.Manager.StorageResolver, st.ID, fullRel, req.expect) {
		writePreconditionFailed(w)
		return nil, false
	}
	// A new key file or `.fxe` is a new encryption (e2e_policy_gate.go) —
	// asked at begin, like the permission, and not again at commit. Whether
	// the upload creates it is the rule's own look (a FILE there), not
	// stagedNeed's: a folder made between the kind guard's look and
	// stagedNeed's is not the file, and gone again before the commit it lets
	// the file land.
	if refuseE2EWrite(w, r, h.Manager.E2EPolicy, drv, st, fullRel) {
		return nil, false
	}

	userID := currentUserID(r.Context())
	// Serialize check through reservation within a tenant. Do not retain the
	// lock while the client uploads the body.
	if h.Quota != nil && userID > 0 {
		unlock, err := h.lockReservation(r.Context(), userID)
		if err != nil {
			writeInternal(w, r, "quota", err)
			return nil, false
		}
		defer unlock()
	}
	// Quota is RESERVED here, not at commit: a staged upload that never commits
	// would otherwise be invisible to the ceiling and a user could stage past
	// it. The reservation is derived from the open rows themselves, so it is
	// released by the row leaving the open set (commit, abort or sweep) and can
	// never drift from what it describes.
	if h.Quota != nil && userID > 0 && req.Size > 0 {
		if qerr := h.Quota.CheckFileOn(r.Context(), userID, st.ID, req.Size, req.Size); qerr != nil {
			if errors.Is(qerr, quota.ErrQuotaExceeded) {
				metrics.GuardRefusals.WithLabelValues(metrics.GuardQuota).Inc()
				slog.Info("staged upload refused: quota",
					slog.Int64("user", userID),
					slog.Int64("size", req.Size))
				writeQuotaExceeded(w, r, qerr)
				return nil, false
			}
			writeInternal(w, r, "Begin", qerr)
			return nil, false
		}
	}
	// Disk guard: the whole object passes through staging, so accepting an
	// upload the staging filesystem cannot hold just moves the failure to the
	// worst possible moment (and takes the rest of the instance with it).
	//
	// The message is deliberately specific — "need N bytes free for an M byte
	// upload, have K" — because the operator reading it has to decide whether
	// to free space or to move FILEX_UPLOAD_STAGING_DIR, and "insufficient
	// storage" answers neither question.
	if err := h.Area.EnsureFree(req.Size); err != nil {
		metrics.GuardRefusals.WithLabelValues(metrics.GuardDisk).Inc()
		slog.Warn("staged upload refused: staging disk",
			slog.String("path", fullRel),
			slog.Int64("size", req.Size),
			slog.String("err", err.Error()))
		if !errors.Is(err, staging.ErrNoDiskSpace) {
			// Not a full disk: the staging area itself failed (its root
			// would not open), and its words name the server's disk.
			writeInternal(w, r, "staged upload: staging disk", err)
			return nil, false
		}
		writeJSON(w, http.StatusInsufficientStorage, map[string]string{
			"error": err.Error(),
			"code":  "NO_DISK_SPACE",
		})
		return nil, false
	}

	id := uuid.NewString()
	if _, err := h.Area.Create(id, req.Size, chunk, req.Hash); err != nil {
		writeInternal(w, r, "Begin", err)
		return nil, false
	}
	row = &model.StagedUpload{
		ID:         id,
		StorageID:  st.ID,
		StorageKey: fullRel,
		UserID:     userID,
		TotalSize:  req.Size,
		ChunkSize:  chunk,
		Mime:       req.Mime,
		Hash:       req.Hash,
		State:      model.StagedUploadStaging,
		ExpiresAt:  time.Now().Add(h.TTL),
	}
	if err := h.Store.CreateStagedUpload(r.Context(), row); err != nil {
		_ = h.Area.Remove(id)
		writeInternal(w, r, "persist staged upload", err)
		return nil, false
	}
	metrics.StagedBegun.Inc()
	metrics.StagedInFlight.Inc()
	slog.Info("staged upload begin",
		slog.String("id", id),
		slog.Int64("storage", st.ID),
		slog.String("path", fullRel),
		slog.Int64("size", req.Size),
		slog.Int64("chunk", chunk))

	return row, true
}

// ── put (one chunk) ─────────────────────────────────────────────────────────

// Put stores one chunk. The chunk's position comes from Content-Range, and the
// part number is derived from it against the grid `begin` handed out — so parts
// may arrive out of order and a retried chunk simply overwrites itself.
//
// The body is read with no lock held: a chunk on a slow link takes minutes,
// and a client that gives up and sends it again, or commits, must not queue
// behind the abandoned request until the server's read times out. The
// session lock covers only placing the part, after the upload's state is
// read again: a commit or an abort that ran meanwhile wins, and the part is
// dropped. A part that continues the order the parts came in is hashed on
// its way to disk (staging.StagePart), so the commit knows the file's digest
// without reading it again.
func (h *StagedUpload) Put(w http.ResponseWriter, r *http.Request) {
	row, ok := h.authorize(w, r)
	if !ok {
		return
	}
	if row.State != model.StagedUploadStaging {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "upload is " + row.State + "; no more chunks accepted",
		})
		return
	}
	m, done := h.placeChunk(w, r, row.ID, func(w http.ResponseWriter) bool {
		cur, err := h.Store.GetStagedUpload(r.Context(), row.ID)
		if err != nil || cur == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "upload not found"})
			return false
		}
		if cur.State != model.StagedUploadStaging {
			writeJSON(w, http.StatusConflict, map[string]string{
				"error": "upload is " + cur.State + "; no more chunks accepted",
			})
			return false
		}
		return true
	}, h.writeStagingErr)
	if done {
		return
	}
	if m == nil {
		// A zero-byte file has no parts; it is complete the moment it begins.
		// A client that sends the empty body anyway gets an honest "nothing to
		// do" rather than "there is no part 1".
		writeJSON(w, http.StatusOK, map[string]any{
			"id": row.ID, "offset": int64(0), "received": int64(0),
			"total_size": int64(0), "state": row.State,
		})
		return
	}
	// Persist progress with a context the client cannot cancel: it has just
	// finished sending and may well hang up on the response, and losing the
	// offset write would make the next resume re-send a chunk we hold.
	bg := context.WithoutCancel(r.Context())
	if err := h.Store.UpdateStagedUploadProgress(bg, row.ID, m.Offset()); err != nil {
		slog.Warn("staged upload: progress write", slog.String("id", row.ID), slog.String("err", err.Error()))
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":         row.ID,
		"offset":     m.Offset(),
		"received":   m.Received(),
		"total_size": m.TotalSize,
		"state":      row.State,
		// When the sweeper takes this staging if nothing more arrives: it
		// sweeps FILEX_UPLOAD_STAGING_TTL after the LAST write, and this was
		// one. A browser keeps its resume bookmark exactly that long
		// (packages/core lib/uploadResume) instead of a TTL of its own.
		"expires_at": h.idleDeadline(time.Now()),
	})
}

// placeChunk takes one chunk of upload id into its staging: the body's place
// from Content-Range on the grid `begin` handed out, read with no lock held,
// then placed under the session lock once stillOpen (asked under that lock)
// says the upload still takes chunks. It is the one chunk path of both doors
// that stage: the signed-in protocol (Put) and a file request's chunked
// upload (drop_chunked.go), so neither can take a part the other would refuse.
//
// It returns the manifest after the part landed, or nil with done=false for an
// upload of no bytes (nothing to place). done=true means an answer was written:
// stillOpen's own, or refused's for a staging failure, or a 400/413 for a
// range that does not fit the grid.
func (h *StagedUpload) placeChunk(
	w http.ResponseWriter,
	r *http.Request,
	id string,
	stillOpen func(w http.ResponseWriter) bool,
	refused func(w http.ResponseWriter, r *http.Request, err error),
) (*staging.Manifest, bool) {
	m, err := h.Area.Manifest(id)
	if err != nil {
		refused(w, r, err)
		return nil, true
	}
	if m.TotalSize == 0 {
		return nil, false
	}

	start, length, err := parseChunkRange(r.Header.Get("Content-Range"), m)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return nil, true
	}
	if length > maxStagingChunk {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "chunk too large"})
		return nil, true
	}
	if start%m.ChunkSize != 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": fmt.Sprintf("chunk must start on a %d byte boundary, got %d", m.ChunkSize, start),
		})
		return nil, true
	}
	partNo := int(start/m.ChunkSize) + 1
	// A part we already hold means the client is re-sending — a resumed
	// upload, or a chunk whose response never arrived. Counted separately
	// from failures: a rising retry line with a flat failure line is a flaky
	// link, not a broken server, and the two get very different responses.
	_, resent := m.Part(partNo)

	pending, err := h.Area.StagePart(id, partNo, r.Body, length, true)
	if err != nil {
		refused(w, r, err)
		return nil, true
	}
	defer pending.Discard()
	unlock := h.sessions.Lock(id)
	defer unlock()
	if !stillOpen(w) {
		return nil, true
	}
	m, err = h.Area.PlacePart(pending)
	if err != nil {
		refused(w, r, err)
		return nil, true
	}
	if resent {
		metrics.StagedChunkRetries.Inc()
	} else {
		metrics.StagedBytes.Add(float64(length))
	}
	metrics.StagedBytesStaged.Add(float64(length))
	return m, false
}

// idleDeadline is when a staging last written at `at` is swept if nothing
// more arrives (the sweeper's rule: idle longer than TTL).
func (h *StagedUpload) idleDeadline(at time.Time) time.Time {
	return at.Add(h.TTL).UTC()
}

// ── status ──────────────────────────────────────────────────────────────────

// Status is the resume oracle: a client that lost its state asks here and
// continues from `offset`.
func (h *StagedUpload) Status(w http.ResponseWriter, r *http.Request) {
	row, ok := h.authorize(w, r)
	if !ok {
		return
	}
	resp := map[string]any{
		"id":         row.ID,
		"offset":     row.ReceivedBytes,
		"received":   row.ReceivedBytes,
		"total_size": row.TotalSize,
		"chunk_size": row.ChunkSize,
		"chunkSize":  row.ChunkSize,
		"state":      row.State,
		"path":       row.StorageKey,
		// The sweep time, as on a chunk's answer (idleDeadline).
		"expires_at": h.idleDeadline(row.UpdatedAt),
	}
	if row.Error != "" {
		// A failure kept with a code (stagedFailure, task #429) is said in the
		// reader's language; a row an older server wrote is its plain text.
		code, params, detail := apierr.Decode(row.Error)
		resp["error"] = detail
		if code != "" {
			if said := apierr.Text(srvtext.Reader(r.Context()), code, params); said != "" {
				resp["error"] = said
			}
			resp["error_code"] = code
			if len(params) > 0 {
				resp["error_params"] = params
			}
		}
	}
	if row.NodeID != nil {
		resp["node_id"] = *row.NodeID
		resp["nodeId"] = *row.NodeID
	}
	if row.OpID != nil {
		resp["op_id"] = *row.OpID
		resp["opId"] = *row.OpID
	}
	// The manifest is the authority for the offset — the DB column is a mirror
	// kept for cheap listing. Prefer it when it is readable.
	if m, err := h.Area.Manifest(row.ID); err == nil {
		resp["offset"] = m.Offset()
		resp["received"] = m.Received()
		resp["chunk_size"] = m.ChunkSize
		resp["chunkSize"] = m.ChunkSize
		parts := make([]map[string]any, 0, len(m.Parts))
		for _, p := range m.Parts {
			parts = append(parts, map[string]any{"n": p.N, "size": p.Size, "md5": p.MD5})
		}
		resp["parts"] = parts
		resp["complete"] = m.Complete()
	}
	writeJSON(w, http.StatusOK, resp)
}

// ── commit ──────────────────────────────────────────────────────────────────

// Commit verifies the staged bytes, publishes the node immediately as `staged`
// and hands the actual transfer to a background op.
func (h *StagedUpload) Commit(w http.ResponseWriter, r *http.Request) {
	defer h.sessions.Lock(chi.URLParam(r, "id"))()
	row, ok := h.authorize(w, r)
	if !ok {
		return
	}
	if answer, ok := h.commitRow(w, r, row); ok {
		writeJSON(w, http.StatusAccepted, answer)
	}
}

// commitRow is the commit of an upload the caller authorized, with the
// session's lock held: the answer to give, or ok=false with the refusal
// written. The request's query carries `expect` and `e2e_convert`.
func (h *StagedUpload) commitRow(w http.ResponseWriter, r *http.Request, row *model.StagedUpload) (answer map[string]any, ok bool) {
	switch row.State {
	case model.StagedUploadStaging, model.StagedUploadFailed:
		// `failed` is committable on purpose: the staging directory is kept on
		// a failed transfer precisely so it can be retried without re-sending.
	default:
		writeJSON(w, http.StatusConflict, map[string]string{"error": "upload is already " + row.State})
		return nil, false
	}
	m, err := h.Area.Manifest(row.ID)
	if err != nil {
		h.writeStagingErr(w, r, err)
		return nil, false
	}
	// Size is verified before anything is accepted: Complete() means every part
	// of the declared grid is present AND the sizes add up to the declared
	// total, so a short or over-long upload cannot reach the driver.
	if !m.Complete() {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":      "upload incomplete",
			"offset":     m.Offset(),
			"total_size": m.TotalSize,
		})
		return nil, false
	}
	if m.TotalSize != row.TotalSize {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "declared size changed"})
		return nil, false
	}
	digest, err := h.commitDigest(r.Context(), row, m)
	if err != nil {
		var refused *hashRefusal
		if errors.As(err, &refused) {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": refused.Error()})
			return nil, false
		}
		writeInternal(w, r, "staged commit: hash", err, slog.String("id", row.ID))
		return nil, false
	}

	if h.Ops == nil {
		// Checked before anything is mutated: half-committing an upload that
		// can never be transferred would leave the row stuck in `committing`,
		// where neither a retry nor an abort can reach it.
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "ops queue unavailable"})
		return nil, false
	}
	st, err := h.Store.GetStorage(r.Context(), row.StorageID)
	if err != nil || st == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "storage not found"})
		return nil, false
	}
	if st.ReadOnly {
		writeReadOnly(w, r, http.StatusForbidden)
		return nil, false
	}
	drv, err := h.Manager.StorageResolver(row.StorageID)
	if err != nil {
		writeInternal(w, r, "no driver", err)
		return nil, false
	}
	if err := storage.EnsureFileTarget(r.Context(), drv, row.StorageKey); err != nil {
		writeDriverErr(w, r, "", err)
		return nil, false
	}
	// Not at begin, where there are no bytes to look at. Refused here, the
	// session and its bytes stay as after any refused commit.
	if refuseUpload(w, r, h.uploadRefusal(r.Context(), st, row)) {
		return nil, false
	}

	// The last moment at which the bytes we are about to replace still exist,
	// and the ONLY place on this path that gets to say so.
	//
	// ⚠⚠ It has to be HERE and not in transfer(), where the driver write
	// actually happens, for two independent reasons:
	//
	//  1. publishStagedNode below flips this node to transfer_state="staged",
	//     and from then on filebody.Resolver answers with the STAGED (incoming)
	//     bytes rather than the live (about-to-be-replaced) ones -- so a
	//     snapshot taken later records the wrong content, corrupting the very
	//     history it exists to keep.
	//  2. transfer() picks between two write mechanisms, and only one of them
	//     is storage.Writer.Write: on any driver implementing PartUploader
	//     (i.e. S3, which is what real deployments run) it calls
	//     streamMultipart instead, which never touches Writer.Write at all. A
	//     guard hung off the driver write would therefore protect small
	//     uploads and silently skip every large one on exactly the storage
	//     backend where it matters most.
	// wiring:e2 convert — an in-place E2E conversion write keeps no version of
	// the plaintext it replaces (e2e_convert.go checks that it is one).
	guardCtx := r.Context()
	if r.URL.Query().Get("e2e_convert") == "1" {
		guardCtx = e2eConversionContext(guardCtx, h.Store, h.ACL, drv, row.StorageID, row.StorageKey, true, h.stagedHead(row))
	}
	// The same overwrite precondition as the multipart path (upload_expect.go),
	// taken at COMMIT: that is the moment the file is replaced, and on a large
	// upload it can be minutes after the client last looked. A failed row stays
	// committable, so a refusal here costs no bytes.
	done, err := writehook.Accept(guardCtx, row.StorageID, row.StorageKey,
		expectStill(h.Store, h.Manager.StorageResolver, row.StorageID, row.StorageKey, r.URL.Query().Get("expect")))
	defer done()
	if errors.Is(err, errChanged) {
		writePreconditionFailed(w)
		return nil, false
	}
	if err != nil {
		writeSnapshotFailed(w, r, "staged commit: snapshot", err,
			slog.String("id", row.ID), slog.Int64("storage", row.StorageID),
			slog.String("path", row.StorageKey))
		return nil, false
	}

	mime := row.Mime
	if sniffed := h.sniffMime(row); sniffed != "" {
		// Same rule as vfUpload: the bytes decide, not the client's claim.
		mime = sniffed
	}

	node, err := h.publishStagedNode(r.Context(), row, mime, m, digest)
	if err != nil {
		writeInternal(w, r, "node", err)
		return nil, false
	}

	bg := context.WithoutCancel(r.Context())
	if err := h.Store.UpdateStagedUploadState(bg, row.ID, model.StagedUploadCommitting, ""); err != nil {
		writeInternal(w, r, "state", err)
		return nil, false
	}
	op, err := h.Ops.Submit(bg, ops.OpUploadCommit, row.StorageID, []string{row.ID}, "")
	if err != nil {
		// The database's words go to the log (writeInternal), never the row.
		_ = h.Store.UpdateStagedUploadState(bg, row.ID, model.StagedUploadFailed,
			apierr.EncodeErr(apierr.New("internal_error", nil, nil)))
		writeInternal(w, r, "submit", err)
		return nil, false
	}
	if err := h.Store.AttachStagedUploadTarget(bg, row.ID, node.ID, op.ID); err != nil {
		slog.Warn("staged upload: attach op", slog.String("id", row.ID), slog.String("err", err.Error()))
	}
	// The row is listed now, before its bytes have moved — that is the point.
	emitFolderChange(row.StorageID, storageRelDir(node.Path), realtime.ChangeEvent{Action: "upload"})

	slog.Info("staged upload commit",
		slog.String("id", row.ID),
		slog.Int64("node", node.ID),
		slog.Int64("op", op.ID),
		slog.String("path", row.StorageKey),
		slog.Int64("size", row.TotalSize))

	return map[string]any{
		"id":             row.ID,
		"op_id":          op.ID,
		"opId":           op.ID,
		"node_id":        node.ID,
		"nodeId":         node.ID,
		"path":           row.StorageKey,
		"transfer_state": model.TransferStateStaged,
	}, true
}

// ── abort ───────────────────────────────────────────────────────────────────

// Abort drops the staging directory and the row.
func (h *StagedUpload) Abort(w http.ResponseWriter, r *http.Request) {
	defer h.sessions.Lock(chi.URLParam(r, "id"))()
	row, ok := h.authorize(w, r)
	if !ok {
		return
	}
	if h.abortRow(w, r, row) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// abortRow drops an upload the caller authorized, with the session's lock
// held. false: the refusal is written.
func (h *StagedUpload) abortRow(w http.ResponseWriter, r *http.Request, row *model.StagedUpload) bool {
	if row.State == model.StagedUploadCommitting {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "transfer in progress; cannot abort",
		})
		return false
	}
	if err := h.Area.Remove(row.ID); err != nil {
		slog.Warn("staged upload: remove staging", slog.String("id", row.ID), slog.String("err", err.Error()))
	}
	if err := h.Store.DeleteStagedUpload(r.Context(), row.ID); err != nil {
		writeInternal(w, r, "Abort", err)
		return false
	}
	metrics.StagedAborted.Inc()
	metrics.StagedInFlight.Dec()
	metrics.StagedBytes.Sub(float64(row.ReceivedBytes))
	slog.Info("staged upload abort", slog.String("id", row.ID), slog.String("path", row.StorageKey))
	return true
}

// ── the transfer (ops.UploadCommitter) ──────────────────────────────────────

// CommitUpload streams one staged upload into the driver and fires every
// post-write hook the synchronous path fires. Called by the ops worker with a
// server-lifetime context — never a request context.
//
// On success: transfer_state → "stored", staging deleted, row deleted.
// On failure: the row goes to "failed" with the message, the staging directory
// is KEPT (so a retry costs no bytes) and the node stays "staged".
//
// progress (may be nil) is told the bytes copied to the storage so far and the
// file's size (issue #144): the ops worker hands them to whoever reads the op,
// and the browser draws them under "Saving".
func (h *StagedUpload) CommitUpload(ctx context.Context, uploadID string, progress func(done, total int64)) error {
	row, err := h.Store.GetStagedUpload(ctx, uploadID)
	if err != nil || row == nil {
		// Already finished (or aborted) — nothing to do, and failing here would
		// mark a completed op as broken.
		slog.Info("staged upload: commit for unknown id", slog.String("id", uploadID))
		return nil
	}
	if terr := h.transfer(ctx, row, progress); terr != nil {
		if errors.Is(terr, errUploadGone) {
			metrics.StagedInFlight.Dec()
			return nil
		}
		if ops.Stopping(ctx) {
			// Not a failed upload: the server is stopping. The bytes are
			// still staged, the session still says so, and the job stores
			// them at the next start; nobody is told it failed.
			slog.Info("staged upload: the server is stopping; the file is stored at the next start", slog.String("id", row.ID))
			return terr
		}
		// The server is not stopping: a job's context that has ended was
		// ended by a Cancel.
		return h.uploadFailed(ctx, row, terr, ctx.Err() != nil)
	}
	metrics.StagedCommitted.Inc()
	metrics.StagedInFlight.Dec()
	return nil
}

// JobEnded is ops.EndNotice: the queue ended the commit without the transfer
// saying so (a Cancel while it waited, or once a stop had cut it off). The
// session went on saying "committing", which nothing else ends: it could not
// be aborted, its bytes were never swept, and RecoverUnstored leaves a file
// that has a session alone.
func (h *StagedUpload) JobEnded(ctx context.Context, op *ops.Op) {
	cancelled := op.Status == ops.StatusCancelled
	why := context.Canceled
	if !cancelled {
		why = errors.New(op.Error)
		if op.ErrorCode != "" {
			why = apierr.New(op.ErrorCode, nil, why)
		}
	}
	for _, id := range op.Sources {
		row, err := h.Store.GetStagedUpload(ctx, id)
		if err != nil || row == nil || row.State != model.StagedUploadCommitting {
			continue
		}
		_ = h.uploadFailed(ctx, row, why, cancelled)
	}
}

// uploadFailed writes down everywhere that a committed upload was not stored,
// and tells the person who uploaded it - unless it was cancelled: that is what
// the person asked for, not a failure to be told or counted. It answers the
// failure as the op's row keeps it.
func (h *StagedUpload) uploadFailed(ctx context.Context, row *model.StagedUpload, terr error, cancelled bool) error {
	// Off the job's context, which a Cancel has ended: these writes are
	// what says that the upload is over.
	ctx = context.WithoutCancel(ctx)
	if !cancelled {
		metrics.StagedFailed.Inc()
	}
	requestID := serverFaultID(nil)
	err := stagedFailure(terr, requestID)
	_ = h.Store.UpdateStagedUploadState(ctx, row.ID, model.StagedUploadFailed, apierr.EncodeErr(err))
	level, what := slog.LevelWarn, "staged upload: transfer failed"
	if cancelled {
		level, what = slog.LevelInfo, "staged upload: cancelled before it was stored"
	}
	slog.Log(ctx, level, what,
		slog.String("id", row.ID),
		slog.String("request_id", requestID),
		slog.String("path", row.StorageKey),
		slog.String("err", terr.Error()))
	// ⚠ Everything below is what makes the failure VISIBLE, and it is the
	// point of issue #16: the client was answered 202 the moment the last
	// chunk landed, so by now it has already drawn a finished upload. A
	// transfer that dies here used to leave exactly one WARN line in the
	// server log — the node stayed at "staged" (identical to still in
	// flight), no notification fired, and the user's only clue was that the
	// file would not download. Mark the node, then tell the user.
	if row.NodeID != nil {
		if serr := h.Store.SetNodeTransferState(ctx, *row.NodeID, model.TransferStateFailed); serr != nil {
			slog.Warn("staged upload: transfer_state failed-mark",
				slog.Int64("node", *row.NodeID), slog.String("err", serr.Error()))
		}
	}
	if cancelled {
		return err
	}
	code, params := apierr.CodeOf(err)
	writehook.OnUploadFailed(ctx, row.StorageID, row.UserID,
		row.StorageKey, path.Base(row.StorageKey), writehook.OriginManager, err.Error(),
		map[string]any{"staged": true, "upload_id": row.ID, "reason_code": code, "reason_params": params})
	return err
}

// stagedFailure is a transfer's failure as the upload's row, its op and the
// uploader's notification keep it (task #429): a code the reader's language
// says, never the driver's words. Those name the storage's place - a bucket
// and a key, a share's path, the server's disk - and used to reach all three
// word for word ("operation error S3: UploadPart, …"). The driver's error goes
// to the log under requestID, which the sentence gives the person to report.
// A refusal the person can act on keeps its own code: a file larger than the
// storage takes, a storage that cannot be reached, a read-only one, and any
// failure that already carries a code.
func stagedFailure(err error, requestID string) error {
	var said *apierr.Error
	switch {
	case storage.IsTooLarge(err):
		said = apierr.New("storage_too_large", nil, nil)
	case errors.Is(err, storage.ErrUnavailable):
		said = apierr.New("storage_unavailable", nil, nil)
	case errors.Is(err, storage.ErrReadOnly):
		said = apierr.New("read_only", nil, nil)
	default:
		if code, params := apierr.CodeOf(err); code != "" {
			said = apierr.New(code, params, nil)
		} else {
			said = apierr.New("upload_store_failed", apierr.Params{"request_id": requestID}, nil)
		}
	}
	return &stagedFault{said: said, cause: err}
}

// stagedFault is stagedFailure's answer: its text is the code's English
// sentence (the op's detail, the notification's English), and the driver's
// error stays in the chain for errors.Is and out of every text.
type stagedFault struct {
	said  *apierr.Error
	cause error
}

func (e *stagedFault) Error() string   { return e.said.Error() }
func (e *stagedFault) Unwrap() []error { return []error{e.said, e.cause} }

// logStagedWriteFailure emits one named, grep-able line -- "upload failed",
// the same message and field shape vfUpload's write-error branch uses -- no
// matter which of transfer's two driver write mechanisms failed. Without it a
// failed staged transfer showed up server-side only as "staged upload:
// transfer failed" with no size and no basename, so "which file failed
// yesterday afternoon" had no answer from the logs alone.
func logStagedWriteFailure(row *model.StagedUpload, err error) {
	slog.Warn("upload failed",
		slog.Int64("storage", row.StorageID),
		slog.String("path", row.StorageKey),
		slog.String("name", path.Base(row.StorageKey)),
		slog.Int64("size", row.TotalSize),
		slog.String("reason", err.Error()))
}

// uploadRefusal is the package's uploadRefusal for a staged upload.
func (h *StagedUpload) uploadRefusal(ctx context.Context, st *model.Storage, row *model.StagedUpload) error {
	return uploadRefusal(ctx, h.Store, h.Manager.uploadAsk(ctx, st), st.ID, row.StorageKey, h.stagedHead(row))
}

func (h *StagedUpload) transfer(ctx context.Context, row *model.StagedUpload, progress func(done, total int64)) error {
	drv, err := h.Manager.StorageResolver(row.StorageID)
	if err != nil {
		return fmt.Errorf("storage: %w", err)
	}
	if row.NodeID != nil {
		if _, err := h.Store.GetNode(ctx, *row.NodeID); nodeGone(err) {
			h.dropGoneUpload(context.WithoutCancel(ctx), row)
			return errUploadGone
		}
	}
	// The upload's own digest and staged ETag, from its own manifest: the
	// node's row may already describe another upload to the same path.
	known, stagedETag := "", ""
	if m, merr := h.Area.Manifest(row.ID); merr == nil {
		known, stagedETag = m.SHA256(), m.CompositeETag()
	}
	rd, err := h.Area.Open(row.ID)
	if err != nil {
		return err
	}
	defer rd.Close()
	digest, stopDigest := h.stagedDigest(ctx, row, known)
	// Every way out waits for the computation, which reads the staging too:
	// Windows cannot remove a file that is still open.
	defer stopDigest()

	if err := storage.EnsureFileTarget(ctx, drv, row.StorageKey); err != nil {
		return err
	}

	landed, err := writehook.Land(ctx, row.StorageID, row.StorageKey)
	if err != nil {
		return err
	}
	defer landed()

	// Asked again, of every staged upload (a commit, an agent's, a visitor's):
	// a job can wait in the queue, and the folder be encrypted meanwhile.
	st, err := h.Store.GetStorage(ctx, row.StorageID)
	if err != nil {
		return fmt.Errorf("storage row: %w", err)
	}
	if err := h.uploadRefusal(ctx, st, row); err != nil {
		return err
	}

	// Created vs replaced, asked of the DRIVER and asked HERE.
	//
	// ⚠ Every other surface answers this from its node-row lookup, and this
	// one cannot: Commit already ran publishStagedNode, so by the time the
	// bytes move there is a row at this path either way -- the DB has
	// forgotten whether it minted it. The storage itself has not. An object
	// still sitting at the target key one statement before we overwrite it is
	// exactly "a file was already there", and unlike a flag carried from
	// commit it survives a restart between commit and transfer.
	//
	// Inconclusive Stat (driver unwell, unsupported) degrades to Created --
	// the value the event carried before file.updated existed. A RETRY after a
	// transfer that failed part-way can find its own leftovers and report
	// Replaced; on the drivers that matters for (a plain Writer, not S3 -- a
	// multipart upload publishes no object until Complete) it is also not
	// wrong: there really are bytes at that key being overwritten.
	writeKind := writehook.Created
	if obj, serr := drv.Stat(ctx, row.StorageKey); serr == nil && obj.Kind != storage.KindDirectory {
		writeKind = writehook.Replaced
	}
	if err := h.keepWrittenSince(ctx, drv, row, stagedETag); err != nil {
		return err
	}

	// ⚠ Deliberately NOT writehook.BeforeOverwrite here, even though this is
	// the function that actually writes the bytes. Both routes into this
	// transfer -- Commit (this file) and IngestStream (upload_staged_ingest.go)
	// -- already ran the guard BEFORE publishing this row's node, which is the
	// moment that matters: publishing flips the node to
	// transfer_state="staged", and from then on a snapshot taken here reads
	// the staged (incoming) bytes instead of the live ones via
	// internal/filebody. A second call here would not add protection; it would
	// record a version holding the wrong content.
	// TestStagedCommit_OverExistingFile_KeepsAVersion pins this.

	// Time the DRIVER WRITE only — not the staging open, the DB mirror, the
	// index or the hooks. This number is what tells an operator "the NAS is
	// slow", so anything that is not the backend has to stay out of it. The
	// same observation feeds internal/throughput, which is where
	// internal/filecache reads its per-storage rate from: one signal, two
	// consumers, so the cache and the dashboard can never disagree.
	started := time.Now()

	// The bytes this copy has read from staging, for the client's "Saving"
	// phase (issue #144): the browser sent the file once already, and this is
	// the whole of it again, which on a large file to a NAS is minutes. Counted
	// by the counter a cross-storage transfer uses (ops.CountBytes): the staging
	// reader stays seekable (streamMultipart cuts rewindable parts from it, and
	// a SigV4 signer reads each part twice), and a rewind is not counted twice.
	var body io.Reader = rd
	if progress != nil {
		progress(0, row.TotalSize)
		var copied atomic.Int64
		body = ops.CountBytes(rd, func(n int64) { progress(copied.Add(n), row.TotalSize) })
	}

	// An S3-style backend gets a real multipart upload — no 5 GB single-PUT
	// ceiling, and the parts are re-chunked to the DRIVER's minimum rather than
	// the client's chunk size.
	if pu, isPart := drv.(storage.PartUploader); isPart && row.TotalSize > 0 {
		if err := streamMultipart(ctx, pu, row.StorageKey, body, row.TotalSize); err != nil {
			logStagedWriteFailure(row, err)
			return err
		}
	} else {
		wr, isWriter := drv.(storage.Writer)
		if !isWriter {
			return storage.ErrUnsupported
		}
		if err := wr.Write(ctx, row.StorageKey, body, row.TotalSize); err != nil {
			logStagedWriteFailure(row, err)
			return err
		}
	}
	// Release the final part before cleanup (Windows cannot unlink an open file).
	_ = rd.Close()
	// One call: internal/metrics subscribes to this, so the histogram, the
	// bytes counter and the rolling rate all come from the same observation.
	throughput.Observe(row.StorageID, throughput.Write, row.TotalSize, time.Since(started))
	metrics.StagedBytes.Sub(float64(row.TotalSize))

	// ⚠⚠ From here on the bytes ARE on the storage, and two catalogue writes
	// stand between them and a readable file: the backend's metadata and
	// transfer_state "stored". Both used to be fire-and-forget — the metadata
	// error discarded, the flip's only logged — and staging and the session
	// were deleted right after, whatever had happened. One failed write (a
	// database busy under a large scan) left a row that said "staged" with
	// nothing staged: listed, every read 503 STAGING_GONE, every overwrite
	// refused, never scanned, and the op had told the client "ok".
	//
	// So: the bookkeeping runs detached from the op's context (a shutdown
	// landing between the driver write and the flip must not cut it in half),
	// each write is retried through a transient failure, and staging and the
	// session are released only once the row says "stored". If the flip still
	// cannot be written, the transfer FAILS: the session and its staging stay,
	// reads keep coming out of staging, and the commit can be retried without
	// re-sending a byte. Once the session is gone for good, the storage sync
	// and the boot pass (RecoverUnstored) settle the row from the evidence.
	bctx := context.WithoutCancel(ctx)

	// Post-write, in the same order and through the same helpers as vfUpload:
	// node meta → search index → thumbnail → writehook (antivirus + webhook +
	// notify) → realtime. A commit path that skips one of these is a silent
	// regression across five features.
	size := row.TotalSize
	etag := ""
	mtime := time.Now()
	statCtx, cancelStat := context.WithTimeout(bctx, 30*time.Second)
	if obj, serr := drv.Stat(statCtx, row.StorageKey); serr == nil {
		size = obj.Size
		etag = obj.Etag
		if !obj.Mtime.IsZero() {
			mtime = obj.Mtime
		}
	}
	cancelStat()
	var node *model.Node
	if row.NodeID != nil {
		nodeID := *row.NodeID
		// Keep the mime the commit step resolved. It came from sniffing the
		// staged bytes (what vfUpload does); row.Mime is only what the client
		// claimed, and writing that back here would quietly undo the sniff.
		mime := row.Mime
		existing, err := h.Store.GetNode(bctx, nodeID)
		if nodeGone(err) {
			// Deleted for good while the bytes moved: the quiet end, as
			// above. What was written stays for the storage sync to judge.
			h.dropGoneUpload(bctx, row)
			return errUploadGone
		}
		if err != nil {
			return fmt.Errorf("load staged node: %w", err)
		}
		bound := ""
		if existing != nil {
			if existing.Mime != "" {
				mime = existing.Mime
			}
			// The digest is bound only while the row still describes THIS
			// upload: the staged ETag its commit published, and this
			// upload's size on the storage. Another upload published to
			// the same path since may have its bytes at the key by now; a
			// row without a digest is honest, one with the wrong digest is
			// not.
			// (A file of no bytes has no parts and no staged ETag; every
			// such file has the same digest.)
			if existing.Etag == stagedETag && (stagedETag != "" || row.TotalSize == 0) && size == row.TotalSize {
				bound = digest()
			}
		}
		if err := retryBookkeeping(bctx, func(c context.Context) error {
			return h.Store.UpdateNodeMeta(db.WithNodeDigest(c, bound), nodeID, size, mime, etag, mtime)
		}); err != nil {
			return fmt.Errorf("the bytes are on the storage, but the file's row could not be updated (the upload stays retryable): %w", err)
		}
		if err := retryBookkeeping(bctx, func(c context.Context) error {
			return h.Store.SetNodeTransferState(c, nodeID, model.TransferStateStored)
		}); err != nil {
			return fmt.Errorf("the bytes are on the storage, but the file's row could not be marked stored (the upload stays retryable): %w", err)
		}
		node, _ = h.Store.GetNode(bctx, nodeID)
	}
	if node != nil {
		h.Manager.indexNode(bctx, node)
		h.Manager.dispatchThumb(node)
		/* bag:b3 event + koru:k2 av — single post-write gate */
		writehook.OnFileWritten(protocolsync.UploadBegan(bctx, row.CreatedAt), row.StorageID, node, writehook.OriginManager, writeKind,
			map[string]any{"staged": true})
		emitFolderChange(row.StorageID, storageRelDir(node.Path), realtime.ChangeEvent{Action: "upload"})
	}

	// Only now, with the row saying "stored", may the session and the staging
	// go. The row first: a session row left behind with its staging gone is a
	// `committing` row the sweeper never touches (and a quota reservation that
	// never ends); a staging directory left behind is swept as an orphan.
	if err := retryBookkeeping(bctx, func(c context.Context) error {
		return h.Store.DeleteStagedUpload(c, row.ID)
	}); err != nil {
		slog.Warn("staged upload: row cleanup", slog.String("id", row.ID), slog.String("err", err.Error()))
		// ⚠ A row the delete could not remove must not stay `committing`:
		// the sweeper skips that state on purpose (its bytes are being read
		// right now) and SumOpenStagedUploadBytes counts it, so the user
		// would carry the reservation of a finished upload for ever. The
		// file is stored; it is the SESSION that failed to close, which is
		// what the message says.
		if err := retryBookkeeping(bctx, func(c context.Context) error {
			return h.Store.UpdateStagedUploadState(c, row.ID, model.StagedUploadFailed,
				"the file was stored; only this upload session could not be closed")
		}); err != nil {
			slog.Warn("staged upload: row demote", slog.String("id", row.ID), slog.String("err", err.Error()))
		}
	}
	stopDigest()
	if err := h.Area.Remove(row.ID); err != nil {
		slog.Warn("staged upload: staging cleanup", slog.String("id", row.ID), slog.String("err", err.Error()))
	}
	slog.Info("staged upload stored",
		slog.String("id", row.ID),
		slog.String("path", row.StorageKey),
		slog.Int64("size", size))
	return nil
}

// keepWrittenSince keeps, as a version, what another surface wrote over the
// file after this upload was accepted and before its bytes arrive. That write
// kept the upload's content (it is what the file was by then), and the version
// taken at the commit holds the content before both; without this, its own
// content was replaced here and was nowhere.
//
// The row tells: it describes the bytes on the storage, not a staged upload.
// The bytes are copied and stay where they are: a transfer that fails after
// this leaves the file as it was.
func (h *StagedUpload) keepWrittenSince(ctx context.Context, drv storage.Driver, row *model.StagedUpload, stagedETag string) error {
	if row.NodeID == nil || h.copyAsVersion == nil {
		return nil
	}
	node, err := h.Store.GetNode(ctx, *row.NodeID)
	if err != nil || node == nil || node.Etag == stagedETag {
		return nil
	}
	obj, err := drv.Stat(ctx, row.StorageKey)
	if err != nil || obj.Kind == storage.KindDirectory || obj.Size != node.Size || obj.Etag != node.Etag {
		return nil
	}
	if err := h.copyAsVersion(ctx, row.StorageID, node, row.StorageKey); err != nil {
		if writehook.OverwriteGuarded() {
			return fmt.Errorf("the file was written to while this upload waited, and that content could not be kept: %w", err)
		}
		slog.Warn("staged upload: content written meanwhile was not kept",
			slog.String("path", row.StorageKey), slog.String("err", err.Error()))
	}
	return nil
}

// bookkeepingRetry is the pause before each retry of a catalogue write that
// follows a successful driver write.
var bookkeepingRetry = []time.Duration{100 * time.Millisecond, 500 * time.Millisecond, 2 * time.Second}

// retryBookkeeping runs one catalogue write, retrying it through a transient
// failure such as a busy database. The bytes are already on the storage when
// this runs, so giving up on the first error is what turned a hiccup into a
// file nobody could read.
func retryBookkeeping(ctx context.Context, write func(context.Context) error) error {
	err := write(ctx)
	for _, pause := range bookkeepingRetry {
		if err == nil {
			return nil
		}
		time.Sleep(pause)
		err = write(ctx)
	}
	return err
}

// streamMultipart pushes an assembled staging reader into a driver multipart
// upload, RE-CHUNKING to the driver's grid.
//
// ⚠ This is the boundary rule: staging part sizes belong to the client, backend
// part sizes belong to the driver. A client that sent 1 MiB chunks must not
// break an S3 backend, which rejects any non-final part below 5 MiB — and it
// rejects it at CompleteMultipartUpload, i.e. after every byte has been sent.
//
// ⚠⚠ The second boundary rule is that a part body has to be REWINDABLE.
// AWS SigV4 signs the SHA256 of the payload, so the S3 SDK reads the part
// once to hash it and then rewinds to send it; when the body is a plain
// io.Reader it cannot rewind and fails the request before a byte leaves the
// process, with "failed to compute payload hash: failed to seek body to
// start, request stream is not seekable" (issue #16 — every staged upload
// above the client's 8 MiB chunk threshold died this way on every S3
// backend, while smaller uploads took the single-shot path and worked).
// io.LimitReader would drop the Seek method the staging reader already has,
// so parts are cut with sectionOf, which keeps it.
func streamMultipart(ctx context.Context, pu storage.PartUploader, key string, rd io.Reader, total int64) error {
	partSize := int64(storage.MinBackendPartSize)
	// Keep the part count inside the protocol's ceiling for very large objects.
	if n := (total + partSize - 1) / partSize; n > staging.MaxParts {
		partSize = (total + staging.MaxParts - 1) / staging.MaxParts
	}
	count := int((total + partSize - 1) / partSize)
	if count < 1 {
		count = 1
	}
	uploadID, _, err := pu.InitMultipart(ctx, key, total, count)
	if err != nil {
		return fmt.Errorf("init multipart: %w", err)
	}
	completions := make([]storage.PartCompletion, 0, count)
	remaining := total
	var offset int64
	for i := 1; i <= count; i++ {
		n := partSize
		if remaining < n {
			n = remaining
		}
		etag, perr := pu.UploadPart(ctx, key, uploadID, i, sectionOf(rd, offset, n), n)
		if perr != nil {
			_ = pu.AbortMultipart(ctx, key, uploadID)
			return fmt.Errorf("upload part %d: %w", i, perr)
		}
		completions = append(completions, storage.PartCompletion{PartNumber: i, Etag: etag})
		remaining -= n
		offset += n
	}
	if err := pu.CompleteMultipart(ctx, key, uploadID, completions); err != nil {
		_ = pu.AbortMultipart(ctx, key, uploadID)
		return fmt.Errorf("complete multipart: %w", err)
	}
	return nil
}

// sectionOf cuts [offset, offset+size) out of rd for one multipart part.
//
// When rd can seek — which the staging reader can, and which is the only case
// that reaches production — the result can seek too, so a driver is free to
// read the part twice (hash, then send). When it cannot, this degrades to
// io.LimitReader: sequential, single-pass, exactly the old behaviour, so a
// driver that never rewinds keeps working with any reader.
func sectionOf(rd io.Reader, offset, size int64) io.Reader {
	rs, ok := rd.(io.ReadSeeker)
	if !ok {
		return io.LimitReader(rd, size)
	}
	return &partSection{rs: rs, start: offset, size: size}
}

// partSection is a rewindable, length-bounded window over a seekable source.
//
// io.SectionReader would be the stdlib answer, but it needs io.ReaderAt, and
// the staging reader is a cursor over a chain of part files rather than a
// single addressable file. Seeking the shared cursor is enough here because
// parts are uploaded one at a time: every Read and Seek positions the source
// explicitly, so no caller can be surprised by where the cursor was left.
type partSection struct {
	rs    io.ReadSeeker
	start int64
	size  int64
	pos   int64
}

func (p *partSection) Read(b []byte) (int, error) {
	if p.pos >= p.size {
		return 0, io.EOF
	}
	if int64(len(b)) > p.size-p.pos {
		b = b[:p.size-p.pos]
	}
	if _, err := p.rs.Seek(p.start+p.pos, io.SeekStart); err != nil {
		return 0, err
	}
	n, err := p.rs.Read(b)
	p.pos += int64(n)
	// A short source is a truncated staging area, not an empty part: report it
	// rather than completing the upload with fewer bytes than promised.
	if err == io.EOF && p.pos < p.size {
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}

func (p *partSection) Seek(offset int64, whence int) (int64, error) {
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = p.pos + offset
	case io.SeekEnd:
		abs = p.size + offset
	default:
		return 0, fmt.Errorf("partSection: invalid whence %d", whence)
	}
	if abs < 0 {
		return 0, fmt.Errorf("partSection: negative position %d", abs)
	}
	p.pos = abs
	if _, err := p.rs.Seek(p.start+abs, io.SeekStart); err != nil {
		return 0, err
	}
	return abs, nil
}

// publishStagedNode creates or updates the destination node with
// transfer_state="staged" so the file is listed the moment it is committed,
// while the bytes are still in staging.
//
// ⚠ The ETag comes from the STAGED PARTS (md5(concat(part md5s))-N, computed
// from the manifest without re-reading a byte), not from the driver and not
// from whatever the row carried before. On an overwrite, keeping the previous
// ETag would let a client that has the old file revalidate, get a 304 and keep
// the version it was just told had been replaced. The transfer overwrites it
// with the backend's own ETag when the bytes land.
//
// ⚠ One transaction: the row, its "staged" and the session that holds its
// bytes are seen together or not at all. Written one after the other, a
// download in between met the new size over the old bytes (an overwrite), or
// a staged file no session answered for.
func (h *StagedUpload) publishStagedNode(ctx context.Context, row *model.StagedUpload, mime string, m *staging.Manifest, digest string) (*model.Node, error) {
	// The transfer binds the upload's OWN digest to the stored file, read
	// from its staging; the node's row may say another upload's by then.
	if digest != "" && h.Area != nil {
		if err := h.Area.SetDigest(row.ID, digest); err != nil {
			slog.Warn("staged upload: seal digest", slog.String("id", row.ID), slog.String("err", err.Error()))
		}
	}
	clean := normalizeDBPath(row.StorageKey)
	hash := pathkey.Hash(row.StorageID, clean)
	etag := ""
	if m != nil {
		etag = m.CompositeETag()
	}
	var published *model.Node
	err := h.Store.WithTx(ctx, func(ctx context.Context) error {
		node, err := h.stagedNode(ctx, row, clean, hash, mime, etag, digest)
		if err != nil {
			return err
		}
		published = node
		return h.Store.AttachStagedUploadTarget(ctx, row.ID, node.ID, 0)
	})
	if err != nil {
		return nil, err
	}
	h.Manager.indexNode(ctx, published)
	return published, nil
}

// stagedNode is the row publishStagedNode writes: the one at the path, or a
// new one.
func (h *StagedUpload) stagedNode(ctx context.Context, row *model.StagedUpload, clean, hash, mime, etag, digest string) (*model.Node, error) {
	if existing, _ := h.Store.GetNodeByPath(ctx, row.StorageID, hash); existing != nil {
		if err := h.Store.UpdateNodeMeta(db.WithNodeDigest(ctx, digest), existing.ID, row.TotalSize, mime, etag, time.Now()); err != nil {
			return nil, err
		}
		if err := h.Store.SetNodeTransferState(ctx, existing.ID, model.TransferStateStaged); err != nil {
			return nil, err
		}
		return h.Store.GetNode(ctx, existing.ID)
	}
	parentID, _ := h.Manager.lookupDirID(ctx, row.StorageID, path.Dir(clean))
	return h.Store.CreateNode(ctx, &model.Node{
		StorageID:     row.StorageID,
		ParentID:      parentID,
		Name:          path.Base(clean),
		Path:          clean,
		PathHash:      hash,
		StorageKey:    clean,
		Type:          model.NodeTypeFile,
		Size:          row.TotalSize,
		Mime:          mime,
		Etag:          etag,
		SHA256:        digest,
		SyncState:     model.SyncStateSynced,
		TransferState: model.TransferStateStaged,
	})
}

// ── sweeper ─────────────────────────────────────────────────────────────────

// Sweep removes staging that has seen no activity for longer than TTL, and the
// rows that describe it. Returns (rows, orphan directories) removed.
//
// `committing` rows are never swept: their bytes are being read right now.
// Neither is an upload a request is sending to: a slow line may take longer
// than TTL for one part.
// `failed` rows are, once they too have been idle for a full TTL — otherwise a
// permanently failing upload keeps its bytes forever.
func (h *StagedUpload) Sweep(ctx context.Context) (int, int) {
	if h == nil || h.Area == nil || !h.Area.Enabled() {
		return 0, 0
	}
	now := time.Now()
	tenants := h.stagingTenants()
	for _, t := range tenants {
		t.ExpireStaging(now)
	}
	cutoff := now.Add(-h.TTL)
	rows, err := h.Store.ListIdleStagedUploads(ctx, cutoff, 500)
	if err != nil {
		slog.Warn("staged upload sweep: list", slog.String("err", err.Error()))
		return 0, 0
	}
	live := map[string]bool{}
	removed := 0
	for _, row := range rows {
		if row.State == model.StagedUploadCommitting || h.transfers.sending(row.ID) {
			live[row.ID] = true
			continue
		}
		if err := h.Area.Remove(row.ID); err != nil {
			slog.Warn("staged upload sweep: remove", slog.String("id", row.ID), slog.String("err", err.Error()))
			continue
		}
		if err := h.Store.DeleteStagedUpload(ctx, row.ID); err != nil {
			slog.Warn("staged upload sweep: delete row", slog.String("id", row.ID), slog.String("err", err.Error()))
			continue
		}
		removed++
		slog.Info("staged upload swept",
			slog.String("id", row.ID),
			slog.String("path", row.StorageKey),
			slog.Int64("staged_bytes", row.ReceivedBytes),
			slog.String("state", row.State))
	}
	// Directories with no row at all: debris from a crash between mkdir and the
	// INSERT. Anything the DB still knows about is protected.
	orphans, err := h.Area.Sweep(h.TTL, now, func(id string) bool {
		if live[id] {
			return true
		}
		for _, t := range tenants {
			if t.HoldsStaging(id) {
				return true
			}
		}
		row, err := h.Store.GetStagedUpload(ctx, id)
		return err == nil && row != nil
	})
	if err != nil {
		slog.Warn("staged upload sweep: orphans", slog.String("err", err.Error()))
	}
	for _, id := range orphans {
		slog.Info("staged upload swept orphan directory", slog.String("id", id))
	}

	// Reconcile the gauges against what is actually on disk. The counters are
	// moved by events (begin / chunk / commit / abort) so they are fresh
	// between sweeps; this is what makes them TRUE again after a restart, or
	// after a crash that left parts behind with no event to account for them.
	uploads, bytes := h.Area.Usage()
	metrics.StagedInFlight.Set(float64(uploads))
	metrics.StagedBytes.Set(float64(bytes))
	metrics.SweepRuns.Inc()
	metrics.Swept.WithLabelValues("row").Add(float64(removed))
	metrics.Swept.WithLabelValues("orphan").Add(float64(len(orphans)))

	// One line per pass, always — including the quiet ones. A sweeper that
	// only speaks when it deletes something is indistinguishable from a
	// sweeper that has stopped running, and 29 GB of temp files went
	// unnoticed here once already (v0.13.4).
	slog.Info("staged upload sweep",
		slog.Int("rows_removed", removed),
		slog.Int("orphans_removed", len(orphans)),
		slog.Int("remaining_uploads", uploads),
		slog.Int64("remaining_bytes", bytes),
		slog.String("ttl", h.TTL.String()))
	return removed, len(orphans)
}

// RecoverUnstored settles the rows a staged upload left "staged" or "failed"
// although their bytes are on the storage, and reports how many it settled.
//
// transfer() now makes the "stored" flip a condition of releasing staging, but
// a process that died between the driver write and the flip, or ran a version
// that released staging regardless, can leave such a row with no session
// behind it: listed, and unreadable. Nothing else settles it on a storage
// nobody scans (sync_mode `ondemand`), so this runs once at boot, from
// RunSweeper, after the first sweep.
//
// A row is settled only on the evidence the storage sync uses: no session
// references it (a session owns its bytes — in flight, or retryable), and the
// object at its key has the committed size and is not older than the commit
// (model.TransferLanded). Anything short of that is left exactly as it is and
// logged: an error a person can read beats a wrong file served as the right
// one.
func (h *StagedUpload) RecoverUnstored(ctx context.Context) int {
	if h == nil || h.Store == nil || h.Manager == nil || h.Manager.StorageResolver == nil {
		return 0
	}
	const page = 200
	settled, left := 0, 0
	var after int64
	for {
		rows, err := h.Store.ListUnstoredNodes(ctx, after, page)
		if err != nil {
			slog.Warn("staged upload recovery: list", slog.String("err", err.Error()))
			break
		}
		for _, n := range rows {
			after = n.ID
			if h.settleUnstored(ctx, n) {
				settled++
			} else {
				left++
			}
		}
		if len(rows) < page {
			break
		}
	}
	if settled > 0 || left > 0 {
		slog.Info("staged upload recovery",
			slog.Int("settled", settled),
			slog.Int("left_unstored", left))
	}
	return settled
}

// settleUnstored is RecoverUnstored for one row.
func (h *StagedUpload) settleUnstored(ctx context.Context, n *model.Node) bool {
	if n.Type != model.NodeTypeFile {
		return false
	}
	sess, err := h.Store.GetStagedUploadByNode(ctx, n.ID)
	switch {
	case err == nil && sess != nil:
		return false // its session owns the bytes: the commit or the sweeper settles it
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return false // could not check: never guess
	}
	drv, err := h.Manager.StorageResolver(n.StorageID)
	if err != nil {
		return false
	}
	key := n.StorageKey
	if key == "" {
		key = n.Path
	}
	statCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	obj, err := drv.Stat(statCtx, key)
	cancel()
	if err != nil || obj.Kind == storage.KindDirectory || !model.TransferLanded(n, obj.Size, obj.Mtime) {
		reason := "the object at its key is not the committed upload"
		if err != nil {
			reason = err.Error()
		}
		slog.Warn("staged upload recovery: left unstored - its bytes are not provably on the storage",
			slog.Int64("node", n.ID),
			slog.String("path", n.Path),
			slog.String("transfer_state", n.TransferState),
			slog.String("reason", reason))
		return false
	}
	// The write the transfer never made, under the identity it would have
	// carried, so the uploader keeps ownership and last-actor attribution.
	actx := ctx
	if n.OwnerID != nil {
		actx = quotastore.WithOwner(actx, *n.OwnerID)
	}
	if n.LastActorID != nil {
		actx = quotastore.WithActor(actx, *n.LastActorID)
	}
	mime := n.Mime
	if mime == "" {
		mime = obj.Mime
	}
	if err := h.Store.UpdateNodeMeta(db.WithNodeDigest(actx, n.SHA256), n.ID, obj.Size, mime, obj.Etag, obj.Mtime); err != nil {
		slog.Warn("staged upload recovery: node meta", slog.Int64("node", n.ID), slog.String("err", err.Error()))
		return false
	}
	if err := h.Store.SetNodeTransferState(actx, n.ID, model.TransferStateStored); err != nil {
		slog.Warn("staged upload recovery: transfer_state", slog.Int64("node", n.ID), slog.String("err", err.Error()))
		return false
	}
	if fresh, _ := h.Store.GetNode(ctx, n.ID); fresh != nil {
		// The hooks the transfer would have run. The upload event is not
		// re-sent: whoever uploaded was already answered.
		h.Manager.indexNode(ctx, fresh)
		h.Manager.dispatchThumb(fresh)
		enqueueAntivirusScan(ctx, fresh)
	}
	slog.Info("staged upload recovery: the bytes were already on the storage; the row now says stored",
		slog.Int64("node", n.ID),
		slog.String("path", n.Path),
		slog.String("was", n.TransferState))
	return true
}

// RunSweeper sweeps once at boot and then on every tick until ctx is done.
func (h *StagedUpload) RunSweeper(ctx context.Context, interval time.Duration) {
	if h == nil || h.Area == nil || !h.Area.Enabled() {
		return
	}
	if interval <= 0 {
		interval = time.Hour
	}
	h.Sweep(ctx)
	// Once per process, after the first sweep: the sweep may just have removed
	// the session that was the only thing standing between a row and the
	// recovery.
	h.RecoverUnstored(ctx)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.Sweep(ctx)
		}
	}
}

// ── helpers ─────────────────────────────────────────────────────────────────

func (h *StagedUpload) enabled(w http.ResponseWriter) bool {
	if h.Area == nil || !h.Area.Enabled() {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "staged uploads are not configured"})
		return false
	}
	if h.Manager == nil || h.Manager.StorageResolver == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no storage resolver"})
		return false
	}
	return true
}

// storageRelDir turns a DB node path ("/a/b.txt") into the storage-relative
// directory the realtime change event is keyed by ("a"), matching what vfUpload
// passes. A root-level file yields "" — never ".".
func storageRelDir(nodePath string) string {
	return strings.TrimPrefix(path.Dir(nodePath), "/")
}

// authorize loads the row named by the URL and re-checks, on EVERY call, that
// the caller owns it and may still write to it. An upload id is not a
// capability: it is a handle whose owner is verified each time.
//
// A caller who is not the owner gets 404 rather than 403 — the id space is
// random and there is nothing to gain from confirming that someone else's
// upload exists.
func (h *StagedUpload) authorize(w http.ResponseWriter, r *http.Request) (*model.StagedUpload, bool) {
	return h.authorizeID(w, r, chi.URLParam(r, "id"))
}

// authorizeID is authorize for an upload the address does not name: the one a
// request has just begun (upload_resumable.go).
func (h *StagedUpload) authorizeID(w http.ResponseWriter, r *http.Request, id string) (*model.StagedUpload, bool) {
	if !h.enabled(w) {
		return nil, false
	}
	if !staging.ValidID(id) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "upload not found"})
		return nil, false
	}
	row, err := h.Store.GetStagedUpload(r.Context(), id)
	if err != nil || row == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "upload not found"})
		return nil, false
	}
	if row.UserID != currentUserID(r.Context()) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "upload not found"})
		return nil, false
	}
	// The caller's tenant as it is NOW, on every chunk, status, commit and
	// abort: Begin resolved the storage under the tenant scope, but the row
	// pins it by id and lives up to the staging TTL, and the platform operator
	// may move the storage to another tenant meanwhile. The ACL below is
	// tenant-blind, so without this an upload begun before the move went on
	// writing into the other tenant's storage. Answered like an upload that
	// does not exist (ownsStorage's 404, "upload not found").
	if !ownsStorage(w, r, row.StorageID, "upload") {
		return nil, false
	}
	// Re-asked on every chunk and at commit: a freeze taken while the bytes
	// were still arriving stops them landing.
	if gate(w, r, h.ACL, row.StorageID, writegate.Writes(row.StorageKey)) {
		return nil, false
	}
	if !aclAllowID(r.Context(), h.ACL, h.Store, row.StorageID, row.StorageKey, acl.LevelEditor) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "insufficient permission"})
		return nil, false
	}
	// A root-confined credential must not be able to drive an upload that was
	// begun outside its subtree, even when it belongs to the same account.
	if root, ok := confine.RootFrom(r.Context()); ok {
		st, err := h.Store.GetStorage(r.Context(), row.StorageID)
		if err != nil || st == nil || !root.Within(st.Name, strings.TrimPrefix(row.StorageKey, "/")) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "outside confinement root"})
			return nil, false
		}
	}
	return row, true
}

// currentUserID is 0 for an unauthenticated/system caller. Rows created by such
// a caller also carry 0, so ownership stays an equality check everywhere.
func currentUserID(ctx context.Context) int64 {
	if u := auth.UserFrom(ctx); u != nil {
		return u.ID
	}
	return 0
}

// effectiveChunk resolves the part size: the client's request when sane, the
// configured default otherwise, grown when the object would need more parts
// than the protocol allows.
func (h *StagedUpload) effectiveChunk(requested, total int64) (int64, error) {
	chunk := requested
	if chunk <= 0 {
		chunk = h.ChunkSize
	}
	if chunk < minStagingChunk {
		chunk = minStagingChunk
	}
	if chunk > maxStagingChunk {
		chunk = maxStagingChunk
	}
	if total > 0 {
		if n := (total + chunk - 1) / chunk; n > staging.MaxParts {
			chunk = (total + staging.MaxParts - 1) / staging.MaxParts
		}
	}
	if total > 0 && (total+chunk-1)/chunk > staging.MaxParts {
		return 0, fmt.Errorf("upload too large for %d parts", staging.MaxParts)
	}
	return chunk, nil
}

// parseChunkRange reads `Content-Range: bytes A-B/total` and returns the start
// offset and the length. B is inclusive, per RFC 9110.
//
// A missing header is accepted only when the whole object fits in one part —
// the convenience case for a curl user with a small file.
func parseChunkRange(header string, m *staging.Manifest) (int64, int64, error) {
	if header == "" {
		if m.TotalSize > m.ChunkSize {
			return 0, 0, errors.New("Content-Range required")
		}
		return 0, m.TotalSize, nil
	}
	v := strings.TrimSpace(header)
	if !strings.HasPrefix(v, "bytes ") {
		return 0, 0, errors.New("Content-Range must use the `bytes` unit")
	}
	v = strings.TrimSpace(strings.TrimPrefix(v, "bytes "))
	spec, totalStr, found := strings.Cut(v, "/")
	if !found {
		return 0, 0, errors.New("Content-Range must be `bytes A-B/total`")
	}
	startStr, endStr, found := strings.Cut(spec, "-")
	if !found {
		return 0, 0, errors.New("Content-Range must be `bytes A-B/total`")
	}
	start, err := strconv.ParseInt(strings.TrimSpace(startStr), 10, 64)
	if err != nil || start < 0 {
		return 0, 0, errors.New("bad Content-Range start")
	}
	end, err := strconv.ParseInt(strings.TrimSpace(endStr), 10, 64)
	if err != nil || end < start {
		return 0, 0, errors.New("bad Content-Range end")
	}
	if t := strings.TrimSpace(totalStr); t != "*" {
		declared, err := strconv.ParseInt(t, 10, 64)
		if err != nil {
			return 0, 0, errors.New("bad Content-Range total")
		}
		if declared != m.TotalSize {
			return 0, 0, fmt.Errorf("Content-Range total %d does not match the declared size %d", declared, m.TotalSize)
		}
	}
	if end >= m.TotalSize {
		return 0, 0, fmt.Errorf("Content-Range end %d is past the declared size %d", end, m.TotalSize)
	}
	return start, end - start + 1, nil
}

// parseDeclaredHash splits "<algo>:<hex>" into a fresh hasher and the expected
// digest. sha256 and md5 only — the two every client already has.
func parseDeclaredHash(declared string) (hash.Hash, string, error) {
	algo, want, found := strings.Cut(strings.TrimSpace(declared), ":")
	if !found {
		// Bare hex: treat as sha256, the only sensible default in 2026.
		algo, want = "sha256", declared
	}
	want = strings.ToLower(strings.TrimSpace(want))
	if _, err := hex.DecodeString(want); err != nil || want == "" {
		return nil, "", errors.New("hash must be hex")
	}
	switch strings.ToLower(algo) {
	case "sha256":
		return sha256.New(), want, nil
	case "md5":
		return md5.New(), want, nil
	default:
		return nil, "", fmt.Errorf("unsupported hash algorithm %q (sha256, md5)", algo)
	}
}

// hashRefusal is a commit refused for the client's declared hash: one that
// cannot be parsed, or that the staged bytes do not match. Its text is the
// client's own input and the digest of its own bytes, so it is answered as
// is; any other error reading the staging is the server's and goes to the log.
type hashRefusal struct{ msg string }

func (e *hashRefusal) Error() string { return e.msg }

// commitDigest is the upload's SHA-256 as far as the commit can know it
// without reading the file, which on a file of several gigabytes would take
// longer than a reverse proxy waits for the answer:
//
//   - parts that arrived in order were hashed as they landed: the running
//     digest (staging.Manifest.SHA256) is the file's digest, and a declared
//     sha256 is checked against it;
//   - otherwise, with no declared hash, "": the transfer computes the digest
//     from the staged bytes after the commit, in the background, and binds it
//     to the stored file (transfer);
//   - a declared hash the running digest cannot answer (an md5, or parts that
//     came out of order) is checked by reading the staged bytes once: the
//     check the client asked for, before anything is replaced.
func (h *StagedUpload) commitDigest(ctx context.Context, row *model.StagedUpload, m *staging.Manifest) (string, error) {
	digest := m.SHA256()
	if row.Hash == "" {
		return digest, nil
	}
	check, want, err := parseDeclaredHash(row.Hash)
	if err != nil {
		return "", &hashRefusal{msg: err.Error()}
	}
	if digest != "" && check.Size() == sha256.Size {
		if digest != want {
			return "", &hashRefusal{msg: fmt.Sprintf("hash mismatch: declared %s, staged %s", want, digest)}
		}
		return digest, nil
	}
	return h.verifyHash(ctx, row)
}

// verifyHash reads the staged bytes once: their SHA-256, checked against the
// client's declared hash (a legacy md5 included) in the same pass.
func (h *StagedUpload) verifyHash(ctx context.Context, row *model.StagedUpload) (string, error) {
	sum := sha256.New()
	var out io.Writer = sum
	var check hash.Hash
	var want string
	if row.Hash != "" {
		var err error
		check, want, err = parseDeclaredHash(row.Hash)
		if err != nil {
			return "", &hashRefusal{msg: err.Error()}
		}
		if check.Size() == sha256.Size {
			check = sum
		} else {
			out = io.MultiWriter(sum, check)
		}
	}
	digest, err := h.hashStaging(ctx, row, out, sum)
	if err != nil {
		return "", err
	}
	if check != nil {
		if got := hex.EncodeToString(check.Sum(nil)); got != want {
			return "", &hashRefusal{msg: fmt.Sprintf("hash mismatch: declared %s, staged %s", want, got)}
		}
	}
	return digest, nil
}

// hashStaging copies an upload's staged bytes into out and returns sum's
// digest of them.
func (h *StagedUpload) hashStaging(ctx context.Context, row *model.StagedUpload, out io.Writer, sum hash.Hash) (string, error) {
	rd, err := h.Area.Open(row.ID)
	if err != nil {
		return "", err
	}
	defer rd.Close()
	n, err := io.Copy(out, ctxReader{ctx: ctx, r: rd})
	if err != nil {
		return "", fmt.Errorf("hash staging: %w", err)
	}
	if n != row.TotalSize {
		return "", fmt.Errorf("hash staging: expected %d bytes, got %d", row.TotalSize, n)
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// ctxReader stops a long read once its context ends.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// stagedDigest is an upload's own SHA-256 for its transfer. Known without
// reading (sealed by the commit, or the running digest of parts that came in
// order), it is returned at once; otherwise it is computed from the staged
// bytes beside the driver write, and wait() blocks until it is (task #283: the
// file's digest then appears a moment after the upload is stored). stop()
// abandons the computation. Both are safe to call more than once.
func (h *StagedUpload) stagedDigest(ctx context.Context, row *model.StagedUpload, known string) (wait func() string, stop func()) {
	if known != "" {
		return func() string { return known }, func() {}
	}
	hctx, cancel := context.WithCancel(ctx)
	ch := make(chan string, 1)
	go func() {
		sum := sha256.New()
		digest, err := h.hashStaging(hctx, row, sum, sum)
		if err != nil {
			if hctx.Err() == nil {
				slog.Warn("staged upload: digest", slog.String("id", row.ID), slog.String("err", err.Error()))
			}
			digest = ""
		}
		ch <- digest
	}()
	var got string
	done := false
	wait = func() string {
		if !done {
			got, done = <-ch, true
		}
		return got
	}
	return wait, func() { cancel(); wait() }
}

// errUploadGone ends the transfer of an upload whose file was deleted for
// good while it was queued or moving (dropGoneUpload).
var errUploadGone = errors.New("staged upload: the file was deleted while it was being stored")

// nodeGone reports whether the error of loading an upload's node says the
// row no longer exists.
func nodeGone(err error) bool { return errors.Is(err, sql.ErrNoRows) }

// dropGoneUpload ends the transfer of an upload whose file was deleted for
// good: nothing is left to receive the bytes, so the session and its staging
// go now. Marked "failed" instead, they would keep the staging, and the
// uploader's reservation, until the sweeper's TTL, and tell the uploader that
// storing a file they deleted had failed.
func (h *StagedUpload) dropGoneUpload(ctx context.Context, row *model.StagedUpload) {
	if err := retryBookkeeping(ctx, func(c context.Context) error {
		return h.Store.DeleteStagedUpload(c, row.ID)
	}); err != nil {
		slog.Warn("staged upload: row cleanup", slog.String("id", row.ID), slog.String("err", err.Error()))
	}
	if err := h.Area.Remove(row.ID); err != nil {
		slog.Warn("staged upload: staging cleanup", slog.String("id", row.ID), slog.String("err", err.Error()))
	}
	slog.Info("staged upload dropped: its file was deleted while it was being stored",
		slog.String("id", row.ID),
		slog.String("path", row.StorageKey))
}

// sniffMime detects the content type from the first bytes of the staged data,
// then refines ZIP-based office formats — identical to what vfUpload does with
// the multipart body, so a file uploaded either way gets the same mime.
// stagedHead is the first 8 bytes of an upload's staged body, or nil.
func (h *StagedUpload) stagedHead(row *model.StagedUpload) []byte {
	rd, err := h.Area.Open(row.ID)
	if err != nil {
		return nil
	}
	defer rd.Close()
	var head [8]byte
	n, _ := io.ReadFull(rd, head[:])
	return head[:n]
}

func (h *StagedUpload) sniffMime(row *model.StagedUpload) string {
	rd, err := h.Area.Open(row.ID)
	if err != nil {
		return ""
	}
	defer rd.Close()
	var sniff [512]byte
	n, _ := io.ReadFull(rd, sniff[:])
	if n <= 0 {
		return ""
	}
	return storage.RefineOfficeMime(http.DetectContentType(sniff[:n]), path.Base(row.StorageKey))
}

// writeStagingErr maps a staging error onto a status code.
func (h *StagedUpload) writeStagingErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, staging.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case errors.Is(err, staging.ErrBadID), errors.Is(err, staging.ErrBadPart):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, staging.ErrShortPart):
		// The chunk did not arrive whole. The offset has NOT moved; the client
		// re-sends this chunk from the offset it can read back.
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "code": "SHORT_CHUNK"})
	case errors.Is(err, staging.ErrIncomplete):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case errors.Is(err, staging.ErrNoDiskSpace):
		writeJSON(w, http.StatusInsufficientStorage, map[string]string{"error": err.Error(), "code": "NO_DISK_SPACE"})
	case errors.Is(err, staging.ErrDiskWrite):
		// The rest of the error names the server's disk: for the log.
		slog.Error("staged upload: the staging disk did not take a part", slog.String("err", err.Error()))
		writeJSON(w, http.StatusInsufficientStorage, map[string]string{"error": "the server could not write the upload to its disk", "code": "NO_DISK_SPACE"})
	default:
		writeInternal(w, r, "writeStagingErr", err)
	}
}

func (h *StagedUpload) lockReservation(ctx context.Context, userID int64) (func(), error) {
	u, err := h.Store.GetUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	key := "user:" + strconv.FormatInt(userID, 10)
	if u != nil && u.ProviderID != nil {
		key = "tenant:" + strconv.FormatInt(*u.ProviderID, 10)
	}
	return h.reservations.Lock(key), nil
}
