package handlers

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/filebody"
	"github.com/brf-tech/filex/backend/internal/filesum"
	"github.com/brf-tech/filex/backend/internal/httpx"
	"github.com/brf-tech/filex/backend/internal/nodefilter"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/search"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/tenanturl"
	"github.com/brf-tech/filex/backend/internal/thumb"
	"github.com/brf-tech/filex/backend/internal/writegate"
)

// AI is the token-authenticated REST surface consumed by AI agents and the
// work.example.com FilexClient. It is a thin HTTP adapter over aiOps; the routes
// are mounted under /api/ai behind auth.APITokenMiddleware + RequireScope.
//
// Contract (all JSON unless noted):
//
//	GET    /api/ai/files?path=<adapter://dir>     → {entries:[…]}
//	GET    /api/ai/info?path=<adapter://file>     → {entry:{…}}
//	GET    /api/ai/download?path=<adapter://file> → raw bytes (stream)
//	POST   /api/ai/upload                         → {entry:{…}}  (see body below)
//	POST   /api/ai/upload/ticket {"path":"…"}     → {url,curl,…} (credential-free
//	                                                 upload URL; upload_ticket.go)
//	POST   /api/ai/delete  {"path":"…"}           → {ok:true}
//	POST   /api/ai/mkdir   {"path":"…"}           → {entry:{…}}
//	POST   /api/ai/move    {"src":"…","dst":"…"}  → {entry:{…}}
//	GET    /api/ai/search?path=<adapter://>&q=…   → {entries:[…]}
//	POST   /api/ai/zip     {"sources":[…],"dest":"…"} → {entry:{…}}  (server-side)
//	POST   /api/ai/unzip   {"src":"…","dest":"…"}     → {ok,extracted}
type AI struct {
	ops *aiOps
}

// NewAI constructs the AI REST handler. shareSvc + publicURL power the share
// endpoints (pass nil shareSvc to disable sharing).
func NewAI(store db.Store, resolver func(int64) (storage.Driver, error), shareSvc *share.Service, publicURL string) *AI {
	return &AI{ops: newAIOps(store, resolver, shareSvc, publicURL)}
}

// AttachSearchIndex wires the search index into the ops core, so a file an
// agent writes is searchable at once rather than when the next storage sync
// walks the folder.
func (h *AI) AttachSearchIndex(idx *search.Index) { h.ops.attachSearchIndex(idx) }

// AttachACL wires the RBAC resolver into the AI REST surface's ops core so
// every /api/ai file op is gated by the bound user's grants + role ceiling.
func (h *AI) AttachACL(r *acl.Resolver) { h.ops.acl = r }

// AttachPlainMarks wires the `plaintext` an entry says (nil = none says it).
func (h *AI) AttachPlainMarks(m PlainMarker) { h.ops.plainMarks = m }

// AttachTenants wires the shared origin resolver (internal/tenanturl).
func (h *AI) AttachTenants(rv tenanturl.Resolver) { h.ops.tenants = rv }

// AttachThumbs wires the thumbnail pipeline so AI-surface writes dispatch
// generation like manager uploads (nil = thumbnails skipped).
func (h *AI) AttachThumbs(p *thumb.Pipeline) { h.ops.thumbs = p }

// AttachStaged routes writes above the chunk threshold through filex's staging
// area, exactly as the browser and the CLI do (nil = synchronous writes).
func (h *AI) AttachStaged(s *StagedUpload) { h.ops.staged = s }

// AttachBody wires the byte-source resolver so /api/ai reads serve a file that
// is still being transferred out of staging.
func (h *AI) AttachBody(b *filebody.Resolver) { h.ops.attachBody(b) }

// List → GET /api/ai/files?path=<adapter://dir>
func (h *AI) List(w http.ResponseWriter, r *http.Request) {
	entries, err := h.ops.List(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		writeAIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

// Info → GET /api/ai/info?path=<adapter://file>
func (h *AI) Info(w http.ResponseWriter, r *http.Request) {
	e, err := h.ops.Info(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		writeAIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entry": e})
}

// Download → GET /api/ai/download?path=<adapter://file> (streams bytes).
func (h *AI) Download(w http.ResponseWriter, r *http.Request) {
	rc, mime, size, err := h.ops.Read(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		writeAIError(w, err)
		return
	}
	defer rc.Close()
	httpx.ProtectServedFile(w.Header(), httpx.ServedType(mime, r.URL.Query().Get("path")))
	if size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	if s, rel, err := h.ops.resolveStorage(r.Context(), r.URL.Query().Get("path")); err == nil {
		var done func()
		w, done = trackDownload(w, r, s.ID, rel, func() int64 { return size })
		defer done()
	}
	_, _ = io.Copy(w, rc)
}

// aiUploadBody is the JSON body for POST /api/ai/upload. Exactly one of
// `content_base64` or `content` (UTF-8 text) must be set. multipart form is
// also accepted (field `file`) for large binaries.
type aiUploadBody struct {
	Path          string `json:"path"`
	Content       string `json:"content,omitempty"`        // UTF-8 text
	ContentBase64 string `json:"content_base64,omitempty"` // binary
	Hash          string `json:"hash,omitempty"`           // sha256:<hex> of the bytes, checked before the write
}

// Upload → POST /api/ai/upload. Accepts JSON (base64/text) or multipart.
//
// A multipart body is STREAMED: the part is handed to WriteStream as a reader,
// so a large capture never has to exist in memory, and above the chunk
// threshold it goes through filex's staging area like every other client.
func (h *AI) Upload(w http.ResponseWriter, r *http.Request) {
	ct := r.Header.Get("Content-Type")

	if hasPrefix(ct, "multipart/form-data") {
		// Parts above the in-memory limit are spilled to $TMPDIR as
		// multipart-*. net/http clears those only for the request struct it
		// holds itself, which is not the one the router hands us, so without
		// this the files survive a 200 response and the disk fills silently
		// (fm.example.com: 74 files / 29 GB in two hours, 2026-08-09). Deferred
		// before the parse so a rejected body is cleaned up too.
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad multipart: " + err.Error()})
			return
		}
		dest := r.FormValue("path")
		f, fh, err := r.FormFile("file")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing file field"})
			return
		}
		defer f.Close()
		if fh.Size > aiMaxUploadBytes {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{
				"error": fmt.Sprintf("file too large for this endpoint (> %d bytes); use /api/files/upload/begin", aiMaxUploadBytes),
			})
			return
		}
		declared, err := declaredBody(r)
		if err != nil {
			refuseChecksum(w, r, http.StatusUnprocessableEntity, err)
			return
		}
		// multipart.File is an io.Seeker; passed straight through it stays one,
		// which is what keeps the S3 SDK able to measure and replay the body.
		e, err := h.ops.WriteStream(filesum.WithDeclared(r.Context(), declared), dest, f, fh.Size)
		if err != nil {
			if writeE2ERefusal(w, r, err) || refuseChecksum(w, r, http.StatusUnprocessableEntity, err) {
				return
			}
			writeAIError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"entry": e})
		return
	}

	var body aiUploadBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	var data []byte
	switch {
	case body.ContentBase64 != "":
		b, err := base64.StdEncoding.DecodeString(body.ContentBase64)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad base64: " + err.Error()})
			return
		}
		data = b
	default:
		data = []byte(body.Content)
	}

	declared, err := filesum.Parse(body.Hash)
	if err == nil && declared.None() {
		declared, err = declaredBody(r)
	}
	if err != nil {
		refuseChecksum(w, r, http.StatusUnprocessableEntity, err)
		return
	}
	e, err := h.ops.Write(filesum.WithDeclared(r.Context(), declared), body.Path, data)
	if err != nil {
		if writeE2ERefusal(w, r, err) || refuseChecksum(w, r, http.StatusUnprocessableEntity, err) {
			return
		}
		writeAIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entry": e})
}

// aiMaxUploadBytes caps a single /api/ai/upload multipart body. The bytes no
// longer sit in memory, but an unbounded ceiling here would let one request
// fill the staging filesystem; a client with more than this uses the chunked
// protocol, which has a disk guard and a resume point.
const aiMaxUploadBytes = 512 << 20

// aiPathBody is the shared {"path":"…"} body.
type aiPathBody struct {
	Path string `json:"path"`
}

// Delete → POST /api/ai/delete {"path":"…"}.
func (h *AI) Delete(w http.ResponseWriter, r *http.Request) {
	var body aiPathBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	if err := h.ops.Delete(r.Context(), body.Path); err != nil {
		writeAIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// Mkdir → POST /api/ai/mkdir {"path":"…"}.
func (h *AI) Mkdir(w http.ResponseWriter, r *http.Request) {
	var body aiPathBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	e, err := h.ops.Mkdir(r.Context(), body.Path)
	if err != nil {
		writeAIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entry": e})
}

// aiMoveBody is the body for POST /api/ai/move.
type aiMoveBody struct {
	Src string `json:"src"`
	Dst string `json:"dst"`
}

// Move → POST /api/ai/move {"src":"…","dst":"…"}.
func (h *AI) Move(w http.ResponseWriter, r *http.Request) {
	var body aiMoveBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	e, err := h.ops.Move(r.Context(), body.Src, body.Dst)
	if err != nil {
		if writeE2ERefusal(w, r, err) {
			return
		}
		writeAIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entry": e})
}

// Search → GET /api/ai/search?path=<adapter://>&q=…
//
// Goes through aiNameSearch rather than aiOps.Search so this speaks the
// same query language as the MCP file_search tool and the web endpoints:
// separator-blind text and `tag:` filters. The response shape is
// unchanged — entries, no snippets; content search stays on the MCP tool.
func (h *AI) Search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p := q.Get("path")
	parsed := search.ParseQuery(q.Get("q"))
	s, _, err := h.ops.resolveStorage(r.Context(), p)
	if err != nil {
		writeAIError(w, err)
		return
	}
	tags, err := aiTagFilter(r.Context(), h.ops, s.Name, parsed)
	if err != nil {
		writeAIError(w, err)
		return
	}
	// The narrowing /api/files/search takes (filex 0.54, audit D6).
	crit, cerr := nodefilter.Parse(q)
	if cerr != nil {
		writeBadFilter(w, cerr)
		return
	}
	tags.index = newNarrowing(r.Context(), h.ops.store, h.ops.acl, crit).into(tags.index)
	entries, err := aiNameSearch(r.Context(), h.ops, p, parsed, tags)
	if err != nil {
		writeAIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

// Root → GET /api/ai/root. Reports the caller's confinement root + reachable
// storages so a confined agent knows how to address paths instead of guessing.
func (h *AI) Root(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.ops.RootInfo(r.Context()))
}

// aiShareBody is the body for POST /api/ai/share.
type aiShareBody struct {
	Path          string `json:"path"`
	Pin           bool   `json:"pin,omitempty"`
	ExpiresInDays int    `json:"expires_in_days,omitempty"`
	MaxDownloads  int    `json:"max_downloads,omitempty"`
	// NotifyDownload: one notification to the token's person when the link is
	// first downloaded.
	NotifyDownload bool `json:"notify_download,omitempty"`
}

// Share → POST /api/ai/share. Mints a public /s/<token> link for a file/folder
// (folders download as a ZIP). Returns the URL + a one-time PIN if requested.
func (h *AI) Share(w http.ResponseWriter, r *http.Request) {
	var body aiShareBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	res, err := h.ops.CreateShare(r.Context(), body.Path, body.Pin, body.ExpiresInDays, body.MaxDownloads, body.NotifyDownload)
	if err != nil {
		writeAIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// Unshare → POST /api/ai/unshare {"token":"…"}. Revokes a share by token.
func (h *AI) Unshare(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	if err := h.ops.RevokeShare(r.Context(), body.Token); err != nil {
		writeAIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// aiZipBody is the body for POST /api/ai/zip.
type aiZipBody struct {
	Sources []string `json:"sources"`
	Dest    string   `json:"dest"`
}

// Zip → POST /api/ai/zip {"sources":[…],"dest":"…"}. Packs the sources into a
// .zip ON THE SERVER (folders recurse); the bytes never travel over the wire.
// To download the result, mint a share link for `dest`.
func (h *AI) Zip(w http.ResponseWriter, r *http.Request) {
	var body aiZipBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	e, err := h.ops.Zip(r.Context(), body.Sources, body.Dest)
	if err != nil {
		if writeE2ERefusal(w, r, err) {
			return
		}
		writeAIError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entry": e})
}

// aiUnzipBody is the body for POST /api/ai/unzip.
type aiUnzipBody struct {
	Src  string `json:"src"`
	Dest string `json:"dest"`
}

// Unzip → POST /api/ai/unzip {"src":"…","dest":"…"}. Extracts a stored zip into
// the dest dir ON THE SERVER (zip-slip protected, confined to the token root).
func (h *AI) Unzip(w http.ResponseWriter, r *http.Request) {
	var body aiUnzipBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	n, refused, skips, err := h.ops.Unzip(r.Context(), body.Src, body.Dest)
	if err != nil {
		resp := aiErrorBody(err)
		if errors.Is(err, errAISnapshotRefused) {
			// The all-refused case: say so the way every other pre-write
			// guard refusal does, with the count too -- an error string alone
			// leaves "how many, of how many" unanswered.
			resp["code"] = "SNAPSHOT_FAILED"
			resp["refused"] = refused
		}
		writeJSON(w, aiStatus(err), resp)
		return
	}
	// refused: members the pre-write guard turned away, distinct from a
	// permanent skip (zip-slip, kind conflict). Surfaced on an otherwise-200
	// partial batch too, not only on the all-refused case above.
	// skipped / skipped_more: the members left out for their names, one by
	// one (archive_skips.go, task #238).
	writeJSON(w, http.StatusOK, skips.fields(map[string]any{"ok": true, "extracted": n, "refused": refused}))
}

// writeAIError is the one shape of a refused AI REST call: aiStatus for the
// status, the message in `error`, and the wire code an agent matches on in
// `code` when the refusal has one (aiErrCode: E2E_ENCRYPTED,
// E2E_PLAINTEXT_REFUSED, E2E_BOUNDARY, RESERVED_NAME, NO_FREE_NAME,
// ENTRY_UNAVAILABLE, STORAGE_TOO_LARGE). An unavailable entry
// (entry_unavailable.go, #104) also names the entry and the storage's
// answer, as the explorer's 409 does.
func writeAIError(w http.ResponseWriter, err error) {
	var ue *entryUnavailableError
	if errors.As(err, &ue) {
		writeJSON(w, http.StatusConflict, ue.body(""))
		return
	}
	// A storage that is down (storage.ErrUnavailable: no answer in time, the
	// connection refused, a 5xx after the retries) gets the answer the upload
	// ticket's redeem gives it (TicketUpload.failWrite): 503 with its own code
	// and a hint saying the call was fine and to retry it. Before task #382
	// /api/ai/download answered such a store with mapDriverErr's 500, which
	// reads as "your request was wrong".
	if errors.Is(err, storage.ErrUnavailable) {
		ticketRefusal(w, http.StatusServiceUnavailable, "storage_unavailable", aiStorageUnavailableHint, nil)
		return
	}
	writeJSON(w, aiStatus(err), aiErrorBody(err))
}

// aiStorageUnavailableHint is the hint of an agent call refused because the
// storage is down (writeAIError).
const aiStorageUnavailableHint = "The storage did not answer - this is not your request. " +
	"Retry the same call in a minute or two, and tell the user the storage is down if it keeps failing."

func aiErrorBody(err error) map[string]any {
	text, id := aiErrTextID(err)
	body := map[string]any{"error": text}
	if id != "" {
		body["request_id"] = id
	}
	if code := aiErrCode(err); code != "" {
		body["code"] = code
	}
	return body
}

// aiErrText is the words an agent reads for err (aiErrTextID).
func aiErrText(err error) string {
	text, _ := aiErrTextID(err)
	return text
}

// aiErrTextID is the words an agent reads for err: its own text, except a
// storage's "name too long" and "too large", whose text is the driver's and
// carries the server's disk path or the store's own words (tasks #238,
// #425), and a failure of the server's own (aiStatus 500: a driver that
// broke off, a disk that failed), whose words go to the log under the
// request id it answers instead (task #425). A 500 in filex's own words
// keeps them: a coded refusal (aiErrCode) and an encryption rule that could
// not be decided, which names no path and is logged where it was asked.
func aiErrTextID(err error) (text, requestID string) {
	if storage.IsNameTooLong(err) {
		return "the name is too long for this storage", ""
	}
	if storage.IsTooLarge(err) {
		return "the file is larger than this storage takes; upload a smaller file, or to another storage", ""
	}
	if errors.Is(err, filebody.ErrStagingGone) {
		// Which staging session it was names the server's disk: the log.
		slog.Warn("the staged copy is gone", slog.String("op", "agent api"), slog.String("err", err.Error()))
		return apierr.Text("", "staging_gone", nil), ""
	}
	if errors.Is(err, e2e.ErrUnknown) {
		// The cause can name the server's disk: it goes to the log.
		slog.Warn("encrypted folder lookup failed", slog.String("op", "agent api"), slog.String("err", err.Error()))
		return e2e.ErrUnknown.Error(), ""
	}
	if aiStatus(err) == http.StatusInternalServerError && aiErrCode(err) == "" && !isE2EUndecided(err) {
		id := serverFaultID(nil)
		slog.Warn("request failed on the server", slog.String("request_id", id),
			slog.String("op", "agent api"), slog.String("err", err.Error()))
		return "the server failed on this request (request id " + id + "); its log has the cause", id
	}
	return err.Error(), ""
}

// aiStatus maps an aiOps error to an HTTP status code, reusing the driver
// error mapping for storage-level failures.
func aiStatus(err error) int {
	if err == nil {
		return http.StatusOK
	}
	if errors.Is(err, errAINoStorage) {
		return http.StatusServiceUnavailable
	}
	// A call that cannot be acted on as asked (a field missing): fix the call,
	// not retry it - mapDriverErr's default 500 reads as "retry".
	if errors.Is(err, errAIBadInput) {
		return http.StatusBadRequest
	}
	// End-to-end encryption (ai_e2e.go): a conflict with where the bytes are,
	// which retrying never changes. The boundary refusal used to fall through
	// to mapDriverErr's 500, so an agent was told "server fault, retry" for a
	// move the explorer answers 409.
	switch aiErrCode(err) {
	case codeE2EEncrypted, codeE2EPlaintextRefused, codeE2EBoundary:
		return http.StatusConflict
	case codeE2EUnknown:
		// The lookup failed, not the call: retry it.
		return http.StatusServiceUnavailable
	}
	// An entry the storage could not answer for (issue #104): a state the
	// caller can see and wait out, not a fault (writeAIError adds the code).
	if errors.Is(err, errEntryUnavailable) {
		return http.StatusConflict
	}
	// The explorer's answer for the same file (writeStagingGone).
	if errors.Is(err, filebody.ErrStagingGone) {
		return stagingGoneStatus
	}
	// writegate's vault rule (docs/E2E-VAULT-FORMAT.md): inside a vault only
	// the vault API writes (403, VAULT_PATH), and a vault's key file keeps
	// its vault block and its place (409, VAULT_KEYFILE). The agent surface
	// has no vault API: it holds no key.
	if errors.Is(err, writegate.ErrVaultKeyFile) {
		return http.StatusConflict
	}
	if errors.Is(err, writegate.ErrVaultPath) {
		return http.StatusForbidden
	}
	// writegate: an app has frozen the path (423, the message names the app),
	// or it is one of filex's own names (403).
	if errors.Is(err, writegate.ErrLocked) {
		return http.StatusLocked
	}
	if errors.Is(err, syspath.ErrReserved) {
		return http.StatusForbidden
	}
	// Who may encrypt (e2e_policy_gate.go): permanent, like a permission —
	// a 5xx would read as "retry".
	if isE2ERefusal(err) {
		return http.StatusForbidden
	}
	// …unless the rule could not be decided: a server failure, logged where
	// it was asked. Its words are filex's own, so mapDriverErr's match on the
	// text (a store's "not found") never makes it a 404 or a 409.
	if isE2EUndecided(err) {
		return http.StatusInternalServerError
	}
	// A transient, system-caused refusal: the snapshot guard could not
	// preserve a file this write would have replaced. 503, not mapDriverErr's
	// default 500 and not the 404/409 its substring match on the error text
	// would otherwise produce.
	if errors.Is(err, errAISnapshotRefused) {
		return http.StatusServiceUnavailable
	}
	// Same shape: the backend could not say whether a move's destination is
	// free, so the move was refused. Transient, not a conflict.
	if errors.Is(err, errNameCheckFailed) {
		return http.StatusServiceUnavailable
	}
	// A move whose destination is taken lands beside it (ops.MoveDest,
	// ops.UniqueDest), and only when every name beside it is taken too is the
	// move refused, with nothing moved. A conflict the caller can resolve, as
	// the explorer's move answers it (manager_mutate.go). It fell through to
	// mapDriverErr, whose text match finds neither "exists" nor "not found" in
	// "no free name left", and answered 500, which reads as "retry" (task #116).
	if errors.Is(err, ops.ErrNoFreeName) {
		return http.StatusConflict
	}
	// The per-file upload limit and the account's ceiling (checkWriteQuota):
	// 413 with FILE_TOO_LARGE / QUOTA_EXCEEDED, the explorer's upload answer.
	// mapDriverErr would call either a server fault (500).
	if errors.Is(err, quota.ErrQuotaExceeded) {
		return http.StatusRequestEntityTooLarge
	}
	// Permanent refusals, not server faults: a confined token reaching outside
	// its root, or the bound user lacking the grant level. These must NOT fall
	// through to mapDriverErr's 500 — a 5xx reads as "retry" to any client.
	if errors.Is(err, confine.ErrOutOfRoot) || errors.Is(err, errAIForbidden) {
		return http.StatusForbidden
	}
	if errors.Is(err, storage.ErrNotFound) {
		return http.StatusNotFound
	}
	if errors.Is(err, storage.ErrReadOnly) {
		return http.StatusForbidden
	}
	if errors.Is(err, storage.ErrUnsupported) {
		return http.StatusNotImplemented
	}
	return mapDriverErr(err)
}

// hasPrefix is a tiny case-tolerant Content-Type prefix check.
func hasPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && equalFold(s[:len(prefix)], prefix)
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
