package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/filesum"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/newdoc"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/realtime"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/throughput"
	"github.com/brf-tech/filex/backend/internal/wasmplugin"
	"github.com/brf-tech/filex/backend/internal/writegate"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// vfNewFileBody is POST /api/files/manager?action=newfile.
//
// `Name` is what the person typed, `Type` is the registry key from
// newdoc.Types() (published in /api/files/capabilities as `newdoc_types`).
// The two are separate because the extension is not a free-text field: it
// selects which bytes get written, and a name alone could not do that. The
// person may still type the extension themselves — see resolveNewDocName.
type vfNewFileBody struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Type string `json:"type"`
	// ExactName: `Name` is the WHOLE file name, extension and all (#56). A
	// text type is then created under exactly that name — `LICENSE`,
	// `Makefile`, `test.conf` — because its bytes are the same whatever it is
	// called. Without it the old contract holds and the extension is appended,
	// which is what a dialog from before #56 means by "Q3 report".
	ExactName bool `json:"exact_name"`
	// DryRun asks only whether the name is free (filex #211, audit B18):
	// nothing is written, and the answer is a vfNewFileCheck. The New
	// document dialog asks it while a name is typed, so "already here" and
	// the free name it offers instead are the SERVER's - the same Stat the
	// create makes, byte for byte on a case-sensitive store, and the
	// " (2)" numbering ops.UniqueDestNumbered gives a draft saved beside a
	// file of its name - not a lower-cased copy in the browser that refused
	// "Report.docx" beside "report.docx" on S3.
	DryRun bool `json:"dry_run"`
}

// vfNewFileCheck answers a dry run: the name the create would write, whether
// something already holds it, and the first free name beside it when so.
type vfNewFileCheck struct {
	DryRun bool   `json:"dry_run"`
	Path   string `json:"path"`
	Name   string `json:"name"`
	Taken  bool   `json:"taken"`
	// Code is NAME_TAKEN when Taken, the create's own refusal code.
	Code string `json:"code,omitempty"`
	// Suggested is the first free `name (n).ext`; empty when Taken and every
	// candidate is taken too.
	Suggested string `json:"suggested,omitempty"`
}

// vfNewFileResponse tells the caller where the file landed, so it can open it
// without guessing how the server resolved the name.
//
// `Ext` is the TYPE the bytes were made from (the registry key), not the
// extension of the name: since #56 a Plain text document may be called
// `LICENSE`, and the caller opens it as the type it asked for.
//
// ⚠ Deliberately NOT the re-rendered listing that the other mutating verbs
// answer with. A create is followed by "open the thing I just made", and the
// one fact the client cannot reconstruct is the final path — the name it sent
// may have gained an extension, and on a name collision there is no file at
// all. Returning the listing would answer the question nobody asked and leave
// that one unanswered.
type vfNewFileResponse struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Ext  string `json:"ext"`
	Size int64  `json:"size"`
	Mime string `json:"mime"`
}

// Why a name was refused, as the response's `code`.
const (
	newDocBadName = "BAD_NAME"
	// newDocExtNeedsType: an exact name whose extension belongs to a type that
	// is a container of its own (#56) — "x.docx" asked for as Plain text.
	newDocExtNeedsType = "EXT_NEEDS_TYPE"
)

// resolveNewDocName turns what the person typed into the file name to write,
// or says why it is not one.
//
// Without `exact` the extension is appended unless it is already there,
// case-insensitively: somebody who types "Q3 report" gets "Q3 report.docx",
// and somebody who types "Q3 report.docx" gets the same thing rather than
// "Q3 report.docx.docx". A name that is nothing but the extension ("docx",
// ".docx") is not a name.
//
// With `exact` (#56) the name is the whole file name for a text type — the
// bytes are empty and valid under any name — and only a type whose editor
// finds it by extension (ty.ExtRequired) still gains its own. What that does
// NOT open is a way round the registry: an empty "x.docx" is the file this
// feature exists never to produce, so a text type may not borrow a
// container's extension.
//
// ⚠ Only the extension step differs between the two. Every check on the name
// itself — a leaf, not all dots, not the bare extension, the upload path's
// gate, and the reserved-name gate the caller applies to the full path — is
// the same for both, so an exact name is not a looser name.
func resolveNewDocName(raw string, ty newdoc.Type, exact bool) (string, string) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", newDocBadName
	}
	// Path separators are how a "name" becomes a traversal. The caller already
	// chose a directory; the name is a leaf and nothing else.
	if strings.ContainsAny(name, `/\`) {
		return "", newDocBadName
	}
	// ⚠ A name of nothing but dots is not refused by the checks below: "." and
	// ".." both survive the extension step (as "..md" and "...md") and both
	// pass sanitizeUploadName, because by then they ARE ordinary leaf names.
	// Measured in TestNewFile_RejectsNamesThatAreNotLeaves. Nobody means to
	// create a file called "...md", so the intent is refused here where it is
	// still legible, rather than honoured into a file nobody can explain.
	if strings.Trim(name, ".") == "" {
		return "", newDocBadName
	}
	suffix := "." + ty.Ext
	if exact && !ty.ExtRequired {
		if other, ok := newdoc.Lookup(path.Ext(name)); ok && other.ExtRequired {
			return "", newDocExtNeedsType
		}
	} else if !strings.EqualFold(path.Ext(name), suffix) {
		name += suffix
	}
	if strings.EqualFold(name, suffix) {
		return "", newDocBadName
	}
	// One shared gate with the upload path: whatever it refuses there it
	// refuses here, so a name cannot be legal to create and illegal to upload.
	clean, ok := sanitizeUploadName(name)
	if !ok {
		return "", newDocBadName
	}
	return clean, ""
}

// vfNewFile creates an empty document of a known type.
//
// # Why this is not "upload with no bytes"
//
// For a .md it nearly is — an empty text file is a correct empty text file.
// For a .docx it is not: an Office document is a ZIP of XML parts and a
// zero-byte file with that name is rejected by Word, OnlyOffice and
// LibreOffice alike. internal/newdoc owns that difference; this handler only
// asks it for bytes and never decides what "empty" means for a format.
//
// # Why it refuses instead of overwriting
//
// Every other write verb in this file may replace an existing file, and
// writehook.BeforeOverwrite exists to snapshot the bytes first. Creation is
// the one verb where replacing is never the intent: a person asking for a new
// document has not asked to destroy an old one that happens to share a name.
// So the collision is a refusal (409) rather than a snapshot, and the client's
// own pre-flight warning is a courtesy on top of it — not the check.
func (h *Manager) vfNewFile(w http.ResponseWriter, r *http.Request) {
	var body vfNewFileBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	plan, ok := h.planNewDoc(w, r, body)
	if !ok {
		return
	}
	current, destRel, name, docType := plan.storage, plan.destRel, plan.name, plan.ty
	blob, size, drv, wr := plan.blob, int64(len(plan.blob)), plan.drv, plan.wr

	fullRel := path.Join(destRel, name)
	if gate(w, r, h.ACL, current.ID, writegate.Writes(fullRel)) {
		return
	}

	// The catalogue's half of "is this name taken?": an upload whose bytes are
	// still on their way has only its row, and would be written over the new
	// document (liveRowTaken).
	rowAt := liveRowTaken(r.Context(), h.Store, current.ID)

	// A file landing on an existing folder name: the same collision from the
	// other side, and on an object store nothing else would notice it.
	if err := storage.EnsureFileTarget(r.Context(), drv, fullRel); err != nil {
		// A folder, or a file in another letter case, holds the name: taken.
		taken := errors.Is(err, storage.ErrOtherSpelling)
		if body.DryRun && (taken || errors.Is(err, storage.ErrKindConflict)) {
			writeJSON(w, http.StatusOK, vfNewFileCheck{
				DryRun: true, Path: joinAdapterPath(current.Name, fullRel), Name: name,
				Taken: true, Code: "NAME_TAKEN", Suggested: freeNewDocName(r, drv, fullRel, rowAt),
			})
			return
		}
		if taken {
			writeJSON(w, http.StatusConflict, map[string]string{
				"error": "a file with that name already exists here", "code": "NAME_TAKEN",
				"name": name, "suggested": freeNewDocName(r, drv, fullRel, rowAt),
			})
			return
		}
		writeDriverErr(w, r, "", err)
		return
	}

	// ⚠ The refusal, and the one place where failing OPEN would be wrong.
	// storage.EnsureFileTarget deliberately allows the write when Stat is
	// inconclusive, because a flaky backend must not start rejecting uploads.
	// Here the stakes are reversed: "I could not tell whether a file is
	// already there" followed by a write is how a document gets destroyed by
	// a feature whose entire purpose is to make a new one. So anything other
	// than a clean not-found stops us.
	if _, err := drv.Stat(r.Context(), fullRel); err == nil || (errors.Is(err, storage.ErrNotFound) && rowAt(fullRel)) {
		suggested := freeNewDocName(r, drv, fullRel, rowAt)
		if body.DryRun {
			writeJSON(w, http.StatusOK, vfNewFileCheck{
				DryRun: true, Path: joinAdapterPath(current.Name, fullRel), Name: name,
				Taken: true, Code: "NAME_TAKEN", Suggested: suggested,
			})
			return
		}
		writeJSON(w, http.StatusConflict, map[string]string{
			"error":     "a file with that name already exists here",
			"code":      "NAME_TAKEN",
			"name":      name,
			"suggested": suggested,
		})
		return
	} else if storage.IsNameTooLong(err) {
		// Longer than the storage holds (a local disk answers the Stat with
		// ENAMETOOLONG): the name to change, not a check to retry (task #238).
		writeNameRefusal(w, r, err)
		return
	} else if !errors.Is(err, storage.ErrNotFound) {
		writeServerFault(w, r, http.StatusServiceUnavailable, "exists_check_failed", "EXISTS_CHECK_FAILED",
			"newfile: existence check", err,
			slog.Int64("storage", current.ID), slog.String("path", fullRel))
		return
	}

	// A new document is always a create (it refuses to overwrite, above), so
	// one named like an encrypted folder's key file or a `.fxe` is a new
	// encryption (e2e_policy_gate.go).
	if refuseE2ECreate(w, r, h.E2EPolicy, current, fullRel) {
		return
	}

	// A dry run stops here: the name is free and everything above would let
	// the create through.
	if body.DryRun {
		writeJSON(w, http.StatusOK, vfNewFileCheck{
			DryRun: true, Path: joinAdapterPath(current.Name, fullRel), Name: name,
		})
		return
	}

	// Same reasoning as the upload path: a destination whose directories have
	// no node rows yet is normal, and giving up here would leave the new file
	// out of the catalogue.
	parentID, parentLookupErr := h.ensureDirChain(r.Context(), current.ID, destRel)

	// The name was free when it was asked above. It is this document's from
	// here (writehook.Onto), and is asked once more: a rename, an upload or a
	// second "new document" that took it meanwhile is not written over.
	named, err := writehook.Onto(r.Context(), writehook.NameWait, current.ID, fullRel)
	if err != nil {
		writeDriverErr(w, r, "write", err)
		return
	}
	defer named()
	err = storage.StillFree(r.Context(), drv, fullRel, "")
	if err == nil && rowAt(fullRel) {
		err = storage.ErrTakenMeanwhile
	}
	if err != nil {
		if errors.Is(err, storage.ErrTakenMeanwhile) {
			writeJSON(w, http.StatusConflict, map[string]string{
				"error":     "a file with that name already exists here",
				"code":      "NAME_TAKEN",
				"name":      name,
				"suggested": freeNewDocName(r, drv, fullRel, rowAt),
			})
			return
		}
		writeDriverErr(w, r, "write", err)
		return
	}

	started := time.Now()
	wctx, err := filesum.Write(r.Context(), wr, fullRel, bytes.NewReader(blob), size)
	if err != nil {
		slog.Warn("newfile failed",
			slog.Int64("storage", current.ID),
			slog.String("path", fullRel),
			slog.String("type", docType.Ext),
			slog.String("reason", err.Error()))
		writeDriverErr(w, r, "write", err)
		return
	}
	throughput.Observe(current.ID, throughput.Write, size, time.Since(started))

	// The mime comes from the registry rather than from sniffing what we just
	// wrote. We know exactly what these bytes are; sniffing an empty .json
	// would answer "text/plain" and sniffing a .docx would answer
	// "application/zip", and both would be a worse answer than the one the
	// template already carries.
	mime := docType.MIME
	clean := normalizeDBPath(fullRel)

	if parentLookupErr != nil {
		// DB mirror unavailable — the bytes ARE on storage, so still announce
		// the write. A transient (unsaved) node makes the writehook skip the
		// antivirus enqueue, same as the upload path.
		writehook.OnFileWritten(r.Context(), current.ID, &model.Node{
			StorageID: current.ID,
			Name:      name,
			Path:      clean,
			Type:      model.NodeTypeFile,
			Size:      size,
			Mime:      mime,
		}, writehook.OriginManager, writehook.Created)
	} else {
		h.mirrorNewDocNode(wctx, drv, current.ID, parentID, name, fullRel, clean, mime, size)
	}

	emitFolderChange(current.ID, destRel, realtime.ChangeEvent{Action: "upload"})
	writeJSON(w, http.StatusOK, vfNewFileResponse{
		Path: joinAdapterPath(current.Name, fullRel),
		Name: name,
		Ext:  docType.Ext,
		Size: size,
		Mime: mime,
	})
}

// newDocPlan is what a New-document request resolved to before anything was
// written: the type and its bytes, the name, and where it was asked for — the
// half vfNewFile (a file at the destination) and CreateDraft (a draft meant
// for it, issue #71) share, so a name, a type, a folder or a quota that one of
// them refuses the other refuses the same way.
type newDocPlan struct {
	ty      newdoc.Type
	name    string
	storage *model.Storage
	destRel string
	blob    []byte
	drv     storage.Driver
	wr      storage.Writer
}

// planNewDoc resolves a New-document request, answering the refusal itself
// (ok=false) when there is one: an unknown type, a name that is not one, a
// folder the caller may not write to or a read-only storage, a quota the
// bytes would step over, a driver that cannot write.
func (h *Manager) planNewDoc(w http.ResponseWriter, r *http.Request, body vfNewFileBody) (*newDocPlan, bool) {
	docType, known := newdoc.Lookup(body.Type)
	// An app's row (`app:<plugin>:<ext>`, new_documents): offered only while
	// the app runs with the kind granted, and made of the app's template.
	var appBlob []byte
	if !known && h.AppDocs != nil && wasmplugin.IsNewDocumentKey(body.Type) {
		if row, ok := h.AppDocs.NewDocumentFor(r.Context(), auth.UserFrom(r.Context()), body.Type); ok {
			if b, err := h.AppDocs.NewDocumentBytes(r.Context(), body.Type); err == nil {
				docType, known, appBlob = appNewDocType(row), true, b
			}
		}
	}

	if !known {
		// A type this build cannot materialise must never reach storage: the
		// alternative is a file named .docx that no editor can open, which is
		// worse than the error.
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "unsupported document type: " + body.Type,
			"code":  "UNSUPPORTED_TYPE",
		})
		return nil, false
	}

	name, refused := resolveNewDocName(body.Name, docType, body.ExactName)
	switch refused {
	case "":
	case newDocExtNeedsType:
		ext := strings.ToLower(strings.TrimPrefix(path.Ext(strings.TrimSpace(body.Name)), "."))
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "a ." + ext + " file is created as its own type; an empty one would not open",
			"code":  newDocExtNeedsType,
			"ext":   ext,
		})
		return nil, false
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad file name", "code": refused})
		return nil, false
	}

	// ACL (acl.LevelEditor on the destination) happens in here. The picker
	// also refuses to offer a folder the person cannot write to, but that is
	// a courtesy to the person, not a permission check: the client is never
	// the check.
	current, destRel, _, ok := h.resolveAdapterDir(w, r, body.Path, perm.FilesCreate)
	if !ok {
		return nil, false
	}
	if current.ReadOnly {
		writeReadOnly(w, r, http.StatusForbidden)
		return nil, false
	}
	// The server writes the template: plaintext, in any folder.
	if refusePlaintextInto(w, r, h.Store, h.uploadAsk(r.Context(), current), current.ID, destRel) {
		return nil, false
	}

	blob := appBlob
	if docType.App == nil {
		b, err := newdoc.Bytes(docType.Ext)
		if err != nil {
			writeInternal(w, r, "planNewDoc", err)
			return nil, false
		}
		blob = b
	}
	size := int64(len(blob))

	// The templates are kilobytes, but "small" is not a reason to skip the
	// ceiling: a quota that the New-document button can step over is not a
	// quota. Same status + code as the upload path so one client branch
	// handles both.
	if err := h.checkQuota(r.Context(), current.ID, size, size); err != nil {
		if errors.Is(err, quota.ErrQuotaExceeded) {
			slog.Info("newfile refused: quota",
				slog.Int64("user", quotastore.OwnerFrom(r.Context())),
				slog.Int64("size", size))
			writeQuotaExceeded(w, r, err)
			return nil, false
		}
		writeInternal(w, r, "planNewDoc", err)
		return nil, false
	}

	drv, err := h.StorageResolver(current.ID)
	if err != nil {
		writeInternal(w, r, "no driver", err)
		return nil, false
	}
	wr, ok := drv.(storage.Writer)
	if !ok {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "driver does not support write"})
		return nil, false
	}

	return &newDocPlan{ty: docType, name: name, storage: current, destRel: destRel, blob: blob, drv: drv, wr: wr}, true
}

// mirrorNewDocNode puts the new file into the catalogue: node row, search
// index, thumbnail, notify + antivirus gate.
//
// The "row already exists" branch is not dead code even though the write
// refuses a name that a row has as well as one the storage has: a storage scan
// that runs between the write and this finds the new file first and gives it a
// row. A plain CreateNode would then fail the path-hash uniqueness constraint.
//
// The row takes what landed (storage.Landed), or an empty etag when the backend
// cannot say.
func (h *Manager) mirrorNewDocNode(ctx context.Context, drv storage.Driver, storageID int64, parentID *int64, name, rel, clean, mime string, size int64) {
	hash := pathkey.Hash(storageID, clean)

	if existing, _ := h.Store.GetNodeByPath(ctx, storageID, hash); existing != nil {
		lsize, etag, mtime := storage.Landed(ctx, drv, rel, size)
		_ = db.RecordWrite(ctx, h.Store, existing, lsize, mime, etag, mtime)
		if fresh, _ := h.Store.GetNode(ctx, existing.ID); fresh != nil {
			h.indexNode(ctx, fresh)
			h.dispatchThumb(fresh)
			writehook.OnFileWritten(ctx, storageID, fresh, writehook.OriginManager, writehook.Replaced)
		}
		return
	}

	lsize, etag, mtime := storage.Landed(ctx, drv, rel, size)
	n := &model.Node{
		StorageID:    storageID,
		ParentID:     parentID,
		Name:         name,
		Path:         clean,
		PathHash:     hash,
		StorageKey:   clean,
		Type:         model.NodeTypeFile,
		Size:         lsize,
		Mime:         mime,
		Etag:         etag,
		BackendMtime: &mtime,
		SyncState:    model.SyncStateSynced,
	}
	created, err := h.Store.CreateNode(ctx, n)
	if err != nil {
		slog.Warn("manager: newfile db create",
			slog.String("path", clean),
			slog.String("err", err.Error()))
		return
	}
	h.indexNode(ctx, created)
	h.dispatchThumb(created)
	writehook.OnFileWritten(ctx, storageID, created, writehook.OriginManager, writehook.Created)
}

// freeNewDocName is the first free `name (n).ext` beside a taken rel - the
// server's numbering (ops.UniqueDestNumbered, the one a draft saved beside a
// file of its name gets) - or "" when there is none. rowAt is the catalogue's
// half (liveRowTaken): a name it offers is one the create takes.
func freeNewDocName(r *http.Request, drv storage.Driver, rel string, rowAt ops.Taken) string {
	free, err := ops.UniqueDestNumbered(r.Context(), drv, rel, rowAt)
	if err != nil || free == "" {
		return ""
	}
	return path.Base(free)
}
