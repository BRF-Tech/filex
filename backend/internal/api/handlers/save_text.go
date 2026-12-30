// Package handlers — save_text.go
//
// `/api/files/save-text` accepts plain-text writes from the SFC's code
// editor (Monaco) + markdown viewer "edit" mode. The SFC posts:
//
//	POST /api/files/save-text
//	{ "path": "<adapter>://<rel>", "content": "..." }
//
// We resolve the storage from the adapter prefix, write the content
// through the storage Driver, then refresh the cache row's metadata
// (size + mtime + etag where the driver supplies one).
//
// Whitelist: only files matching a text/code MIME class are saveable
// here. Binary edits go through OnlyOffice's callback channel.
//
// # Antivirus
//
// This surface does NOT call writehook.OnFileWritten, and that omission was
// the gap: the hook enqueues an antivirus scan, so routing every Ctrl+S
// through it would have queued a ClamAV pass per keystroke-burst — and the
// answer taken instead was to scan nothing, which made the editor a way to
// introduce a file that is never scanned on an install where every uploaded
// file is. The two branches below now split it the way the behaviour actually
// splits:
//
//	create (no node row for the path)  → scan immediately, like an upload
//	save   (node row already existed)  → schedule one scan, debounced
//
// The debounce lives in the queue (not_before + a coalescing key), not in a
// timer in this process, so a restart mid-window does not lose the pending
// scan. See queue.AntivirusScanner.EnqueueAfterSave.
//
// # The write event
//
// The scan is the only thing this surface schedules for itself. The EVENT goes
// through the shared gate like every other write surface --
// writehook.EmitWritten, which is OnFileWritten minus the antivirus half it
// has already taken care of -- so the editor is not a place where webhook
// subscribers hear something different from the browser upload that wrote the
// same file. The two branches split the event exactly as they split the scan:
//
//	create (no node row for the path)  -> file.uploaded
//	save   (node row already existed)  -> file.updated
//
// Same `existing` fact, one decision, two consequences. Until this was wired
// the editor announced NOTHING at all: a file created or rewritten in the
// browser reached no webhook and no notification bell, so an integration
// watching a folder simply did not see edits happen.
package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2epolicy"
	"github.com/brf-tech/filex/backend/internal/editkind"
	"github.com/brf-tech/filex/backend/internal/filesum"
	"github.com/brf-tech/filex/backend/internal/keylock"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/realtime"
	"github.com/brf-tech/filex/backend/internal/search"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/writegate"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// VersionSnapshotter is the narrow surface save-text needs to capture
// a snapshot before a destructive write.
type VersionSnapshotter interface {
	SnapshotReplaced(ctx context.Context, node *model.Node) (*model.NodeVersion, error)
}

// SaveText handles plain-text edits from the SFC's code/markdown viewer.
type SaveText struct {
	Store           db.Store
	StorageResolver func(int64) (storage.Driver, error)
	Versions        VersionSnapshotter
	ACL             *acl.Resolver
	// Index keeps the saved text searchable. Optional; nil skips indexing.
	Index *search.Index
	// E2EPolicy is who may encrypt (e2e_policy_gate.go): a save that creates
	// an encrypted folder's key file asks it. nil = not wired.
	E2EPolicy *e2epolicy.Service
	// Thumbs draws the saved file again. ⚠ Before 0.50 nothing did: an SVG
	// edited in the built-in editor kept the picture of its first version.
	Thumbs ThumbPipeline
	// Manager says which folders the catalogue answers for (uploadAsk). Nil:
	// the storage is asked about every folder.
	Manager *Manager
}

// askAbout is how a save asks whether a folder is encrypted: as an upload does.
func (h *SaveText) askAbout(ctx context.Context, storageID int64, s *model.Storage) askMarker {
	if h.Manager != nil && s != nil {
		return h.Manager.uploadAsk(ctx, s)
	}
	return askStorage(ctx, h.StorageResolver, storageID)
}

// AttachThumbs wires the thumbnail pipeline (see Thumbs).
func (h *SaveText) AttachThumbs(p ThumbPipeline) { h.Thumbs = p }

// AttachSearchIndex wires the search index. ⚠ Without it an edit saved from
// the built-in editor never reaches Bleve: the file keeps whatever text it had
// when it was last indexed, so a content search finds the OLD words and misses
// the new ones — and a name search only appears to work because the search
// endpoint falls back to a SQL LIKE over node rows.
func (h *SaveText) AttachSearchIndex(i *search.Index) { h.Index = i }

// NewSaveText constructs the handler.
func NewSaveText(store db.Store, resolver func(int64) (storage.Driver, error)) *SaveText {
	return &SaveText{Store: store, StorageResolver: resolver}
}

// AttachACL wires the RBAC resolver so save-text requires ≥editor on the file.
func (h *SaveText) AttachACL(r *acl.Resolver) { h.ACL = r }

// AttachVersions wires the versioning service so save-text snapshots
// the previous content before writing. Without it edits silently
// overwrite history (the SFC's "Sürüm geçmişi" / Versions page would
// show no entries even after multiple saves).
func (h *SaveText) AttachVersions(v VersionSnapshotter) {
	h.Versions = v
}

// saveTextReq is the editor's save.
//
// ⚠ Content is a pointer (GitHub #190). As a plain string, a body with no
// `content` at all - or `"content": null` - decoded to "" and was written:
// the file became 0 bytes and the answer was 200. A save of an empty file is
// `"content": ""`, said in so many words; anything else is refused before a
// byte moves.
//
// Expect is the optional precondition the upload path already takes
// (upload_expect.go): `<size>:<last_modified ms>` of the file the editor
// loaded or last saved, or `none` for a file that must not exist yet. A file
// that is not that any more is refused 412 PRECONDITION_FAILED and keeps its
// bytes. The preview hands the value out with the text it serves
// (X-Filex-Version, the header an app's read carries for the same purpose,
// app_ui_beside.go) and every save answers the next one (`expect`).
type saveTextReq struct {
	Path    string  `json:"path"`
	Content *string `json:"content"`
	Expect  string  `json:"expect"`
}

// saveTextLocks puts the saves of one file in a line (GitHub #190): the
// expectation, the version snapshot, the write and the catalogue row of one
// save, then the next. Two saves of the same file that overlapped used to
// interleave - the second could snapshot the file while the first had
// truncated it, and the row could end up with the size of the other's bytes.
// One map for the process, keyed by storage and path: a handler built twice
// (a test, a tenant) still shares it.
var saveTextLocks keylock.Map

// expectOf is the precondition that names the file as it is now: what a
// listing reports for it (listingMtimeMillis), the form upload_expect.go reads.
func expectOf(size int64, mtime time.Time) string {
	return strconv.FormatInt(size, 10) + ":" + strconv.FormatInt(mtime.UnixMilli(), 10)
}

// Save writes `content` as the new body of the addressed file.
//
// The answer is `{ok, size, expect}`: `expect` names the file as the save
// left it, for the next save's precondition (saveTextReq). The bytes it
// replaced are kept as a version first (AttachVersions).
func (h *SaveText) Save(w http.ResponseWriter, r *http.Request) {
	if h.StorageResolver == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "storage offline"})
		return
	}
	var req saveTextReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	if req.Path == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing path"})
		return
	}
	if req.Content == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing content", "code": "MISSING_CONTENT"})
		return
	}

	// A bare path is on a confined caller's own storage, as the middleware
	// reads it in a JSON body (confinedPath).
	adapter, rel := splitAdapterPath(confinedPath(r.Context(), req.Path))
	if rel == "" || pathHasDotDot(rel) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad path"})
		return
	}
	storages, err := h.Store.ListEnabledStorages(r.Context())
	if err != nil || len(storages) == 0 {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no storages"})
		return
	}
	if adapter == "" {
		adapter = storages[0].Name
	}
	var stRow *model.Storage
	var storageID int64
	var readOnly bool
	for _, s := range storages {
		if s.Name == adapter {
			stRow = s
			storageID = s.ID
			readOnly = s.ReadOnly
			break
		}
	}
	if storageID == 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown adapter: " + adapter})
		return
	}
	// The token's `root:`. Up to 0.52 confine.Middleware rewrote `path` only
	// in a body labelled JSON, and the decoder above reads it whatever the
	// label: the same body as text/plain wrote a file anywhere in the storage
	// (GHSA-8gvc-6w52-6c7j). Asked before anything about the storage or the
	// entry is told.
	if !rootAllowsIn(r.Context(), stRow, rel) {
		refuseOutsideRoot(w, r)
		return
	}
	if readOnly {
		writeReadOnly(w, r, http.StatusForbidden)
		return
	}
	// No save onto an entry the storage could not answer for, or into one
	// (issue #104).
	if refuseUnavailable(w, r, h.Store, stRow, rel) {
		return
	}
	// The text editor never opens anything among filex's own (the desktop's
	// working copies are office documents, saved by the document editor) —
	// except a draft of the caller's OWN (issue #71): a new text document is
	// written there until its first save, and this is how its content
	// arrives (syspath.OwnDraft; anybody else's draft is refused here and has
	// no ACL level either).
	// …and a document an app has frozen is not saved over (writegate).
	if gate(w, r, h.ACL, storageID, writegate.Writes(rel).As(syspath.OwnDraft).By(currentUserID(r.Context()))) {
		return
	}
	// RBAC: editing file content needs ≥editor.
	if !aclAllowID(r.Context(), h.ACL, h.Store, storageID, rel, acl.LevelEditor) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "insufficient permission"})
		return
	}

	drv, err := h.StorageResolver(storageID)
	if err != nil {
		writeInternal(w, r, "no driver", err)
		return
	}
	wr, ok := drv.(storage.Writer)
	if !ok {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "driver does not support write"})
		return
	}
	// Saving text onto an existing folder name would leave `X` and `X/…` side
	// by side on an object store (storage.ErrKindConflict).
	if err := storage.EnsureFileTarget(r.Context(), drv, rel); err != nil {
		writeDriverErr(w, r, "", err)
		return
	}
	// Look up the existing node FIRST so we can snapshot the
	// pre-edit bytes into the version history before the destructive
	// write. The cache row's `clean`/`hash` derivation also feeds the
	// post-write metadata refresh below.
	clean := strings.TrimRight(path.Clean("/"+rel), "/")
	hash := pathkey.Hash(storageID, clean)
	// From here to the answer, this is the one save of this file in progress
	// (saveTextLocks): the row read below is still the row when it is written.
	unlock := saveTextLocks.Lock(strconv.FormatInt(storageID, 10) + "\x00" + clean)
	defer unlock()
	// And the one write of it on any surface (writehook.Turn): what is read,
	// compared and kept below is still what this save replaces.
	done, err := writehook.Turn(r.Context(), storageID, rel)
	defer done()
	if err != nil {
		writeSnapshotFailed(w, r, "save-text: turn", err,
			slog.Int64("storage", storageID), slog.String("path", rel))
		return
	}
	var existing *model.Node
	if n, err := h.Store.GetNodeByPath(r.Context(), storageID, hash); err == nil {
		existing = n
	}
	// The ≥editor check above is the path; the action is a change to a file
	// that is there, or the addition of one that is not.
	saveNeed := perm.FilesModify
	if existing == nil {
		if _, serr := drv.Stat(r.Context(), rel); serr != nil {
			saveNeed = perm.FilesCreate
		}
	}
	if v := aclCanID(r.Context(), h.ACL, h.Store, storageID, rel, saveNeed); !v.ok {
		if !v.WritePerm(w, r) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "insufficient permission"})
		}
		return
	}
	// A NEW file's name goes through the one name rule (leafname, task #238);
	// a save over a file that is there keeps the name it has.
	if saveNeed == perm.FilesCreate {
		if err := leafname.Check(path.Base(rel)); err != nil {
			writeNameRefusal(w, r, err)
			return
		}
	}
	// The kind of file the text editor saves - asked after the name rule, so
	// a refused name is said as the name rule whatever its extension (a name
	// of only dots and spaces has none, task #238).
	if !isTextSafePath(rel) && !h.catalogueSaysText(r.Context(), storageID, rel) {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "extension not allowed for save-text"})
		return
	}
	// A key file saved where there was none is a new encryption
	// (e2e_policy_gate.go); saving over one that is there is not. "There" is
	// a FILE on the storage — the rule's own look — not the catalogue row
	// saveNeed trusts: a folder's row can outlive the folder (on an object
	// store, a prefix whose last file went to the trash).
	if refuseE2EWrite(w, r, h.E2EPolicy, drv, stRow, rel) {
		return
	}
	// The editor's precondition (#190): the file is still the one its text
	// came from. Asked after every refusal about who may write what, so a
	// caller who may not write learns nothing about the file from a 412.
	if strings.TrimSpace(req.Expect) != "" && !uploadExpectHolds(r.Context(), h.Store, h.StorageResolver, storageID, rel, req.Expect) {
		writePreconditionFailed(w)
		return
	}
	// The editor has no key either: its text is not saved into an encrypted
	// folder, over a file that lies there unencrypted included.
	if refuseUpload(w, r, contentRefusal(r.Context(), h.Store, h.askAbout(r.Context(), storageID, stRow), drv, storageID, rel, strings.NewReader(*req.Content))) {
		return
	}
	// This call predates writehook.BeforeOverwrite and still snapshots
	// directly through h.Versions, because it already has the node row in
	// hand. What it no longer does is proceed past a failure: it used to log
	// "snapshot failed (continuing with write)" and overwrite anyway, which
	// contradicted Snapshot's own documented contract two lines up from its
	// body -- "if the snapshot itself fails the caller should NOT proceed".
	// Editing a file in the browser is now refused on a failed snapshot for
	// the same reason every other write surface is: losing history is not a
	// reason to also lose the file.
	if existing != nil && h.Versions != nil {
		if _, snapErr := h.Versions.SnapshotReplaced(r.Context(), existing); snapErr != nil {
			writeSnapshotFailed(w, r, "save-text: snapshot", snapErr,
				slog.Int64("node", existing.ID), slog.Int64("storage", storageID),
				slog.String("path", rel))
			return
		}
	}

	body := []byte(*req.Content)
	// The per-file limit, and the account's ceiling for what the save adds
	// (an edit adds only what it grows the file by): the upload's question
	// and its answer, 413 FILE_TOO_LARGE / QUOTA_EXCEEDED.
	var replacing int64
	if existing != nil && existing.Type == model.NodeTypeFile {
		replacing = existing.Size
	}
	if err := checkWriteQuota(r.Context(), h.Store, storageID, int64(len(body)), replacing); err != nil {
		switch {
		case errors.Is(err, quota.ErrFileTooLarge):
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": err.Error(), "code": "FILE_TOO_LARGE"})
		case errors.Is(err, quota.ErrTenantQuotaExceeded):
			writeQuotaExceeded(w, r, err)
		case errors.Is(err, quota.ErrQuotaExceeded):
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "quota exceeded", "code": "QUOTA_EXCEEDED"})
		default:
			writeInternal(w, r, "Save", err)
		}
		return
	}
	wctx, err := filesum.Write(r.Context(), wr, rel, bytes.NewReader(body), int64(len(body)))
	if err != nil {
		writeDriverErr(w, r, "write", err)
		return
	}

	// Whatever happens to the row below, the bytes changed and anyone looking
	// at this folder is now out of date.
	defer emitFolderChange(storageID, path.Dir(clean), realtime.ChangeEvent{
		Action: "upload", Name: path.Base(clean),
	})
	sy := protocolsync.New(h.Store, h.Index, nil, "")
	// What the file is now, for the answer's `expect`: the size and date the
	// row below records, which is what the next save's precondition is read
	// against.
	var next string

	// Refresh cache metadata so the next listing carries the new size.
	if existing != nil {
		// What landed: size, etag and mtime from the backend. The row's own etag
		// is the PRE-edit file's, and indexing against it below would leave the
		// old text searchable (search.ContentFingerprint prefers the etag).
		size, etag, mtime := storage.Landed(r.Context(), drv, rel, int64(len(body)))
		next = expectOf(size, mtime)
		_ = h.Store.UpdateNodeMeta(wctx, existing.ID, size, existing.Mime, etag, mtime)
		existing.Size = size
		existing.Etag = etag
		existing.BackendMtime = &mtime
		// ⚠ Re-index, or the document keeps the pre-edit text for good:
		// nothing else ever revisits a file whose path did not change.
		sy.IndexNode(r.Context(), existing)
		dispatchThumb(h.Thumbs, existing)
		// SAVE to a file that already existed → file.updated, and a debounced
		// scan. Scanning on every Ctrl+S is why this surface had no scan at
		// all; one scan per file per editing window is the answer to that, not
		// no scan.
		writehook.EmitWritten(r.Context(), storageID, existing, writehook.OriginManager, writehook.Replaced,
			map[string]any{"editor": true})
		enqueueAntivirusScanAfterSave(r.Context(), existing)
	} else {
		// A brand-new file had NO node row: the bytes went to the driver and
		// the catalogue only learned about them on the next storage scan —
		// which meant the file was invisible until then, and the row it
		// eventually got belonged to nobody, so those bytes were never
		// counted against anyone's quota. Create the row here, the way every
		// other write path does.
		//
		// ⚠ The parent chain is ENSURED, not looked up. A save into a folder
		// the catalogue has not seen yet (the driver creates it on write) used
		// to find no parent row and file the new row at the storage root,
		// where it listed under neither folder until the next full scan.
		parentID, perr := sy.EnsureDirChain(r.Context(), stRow, path.Dir(clean))
		if perr != nil {
			slog.Warn("save-text: parent folders",
				slog.String("path", clean), slog.String("err", perr.Error()))
		}
		lsize, etag, mtime := storage.Landed(r.Context(), drv, rel, int64(len(body)))
		next = expectOf(lsize, mtime)
		created, cerr := h.Store.CreateNode(wctx, &model.Node{
			StorageID:    storageID,
			ParentID:     parentID,
			Name:         path.Base(clean),
			Path:         clean,
			PathHash:     hash,
			StorageKey:   clean,
			Type:         model.NodeTypeFile,
			Size:         lsize,
			Mime:         "text/plain; charset=utf-8",
			Etag:         etag,
			BackendMtime: &mtime,
			SyncState:    model.SyncStateSynced,
		})
		if cerr != nil {
			slog.Warn("save-text: node create",
				slog.String("path", clean), slog.String("err", cerr.Error()))
		} else {
			sy.IndexNode(r.Context(), created)
			dispatchThumb(h.Thumbs, created)
			writehook.EmitWritten(r.Context(), storageID, created, writehook.OriginManager, writehook.Created,
				map[string]any{"editor": true})
			// CREATE → scan now, exactly like an upload. This branch is the
			// hole: `existing == nil` means no catalogue row addressed this
			// path before the write, so these bytes are new to filex and
			// nothing else will ever look at them. Until now the editor was
			// the one way to put a file on an install where every uploaded
			// file is scanned and have it never be.
			//
			// ⚠ There is no debounce here on purpose. A create happens once;
			// the saves that follow it take the branch above.
			enqueueAntivirusScan(r.Context(), created)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"size":   len(body),
		"expect": next,
	})
}

// catalogueSaysText answers for a name isTextSafePath cannot judge (#56):
// `LICENSE`, `NOTICE`, `example.custom` — a document created as Plain text
// under a name of the person's choosing, or an upload with text in it. The
// list above allows by extension, and these names carry none it knows, so
// the text editor that had just opened the file refused its first save.
//
// The catalogue row's mime is the word on the BYTES: the New document path
// writes the chosen type's, the upload path sniffs them. An existing file it
// calls text is saved; a file it calls anything else, and a path with no row
// at all, are refused exactly as before — nothing vouches for them.
func (h *SaveText) catalogueSaysText(ctx context.Context, storageID int64, rel string) bool {
	clean := strings.TrimRight(path.Clean("/"+rel), "/")
	n, err := h.Store.GetNodeByPath(ctx, storageID, pathkey.Hash(storageID, clean))
	if err != nil || n == nil || n.Type != model.NodeTypeFile {
		return false
	}
	return isTextualMime(n.Mime)
}

// isTextualMime reports whether a media type is text a person edits as text.
// The rule is internal/editkind's, the one the server publishes to every
// client (`capabilities.edit_kinds`, filex #211): a file the editor opens but
// save-text refuses is the bug #56 found.
func isTextualMime(m string) bool { return editkind.TextualMime(m) }

// isTextSafePath returns true for names that round-trip cleanly as UTF-8
// plain text (internal/editkind TextEditable): JSON, YAML, code, markdown,
// config files, and a draw.io or Mermaid diagram, which their viewers save
// here. Binary formats (images, archives, office docs) are rejected; they
// have dedicated edit channels (OnlyOffice / explicit upload).
func isTextSafePath(rel string) bool { return editkind.TextEditable(rel) }
