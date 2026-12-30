// Package handlers — app_ui.go
//
// The server half of an app's OWN interface (docs/APP-PLUGINS-API.md → An
// app's own interface). The interface runs in a sandboxed frame with no
// network; what it asks for goes through filex's frame (AppFrame, the
// explorer), which calls these with the PERSON's session:
//
//	PUT  /api/files/plugins/ui/{plugin}/{view}/save?path=<qualified>        — a new version of an opened file
//	PUT  /api/files/plugins/ui/{plugin}/{view}/save?dir=<qualified>&name=   — a NEW file there ("save as")
//	POST /api/files/plugins/ui/{plugin}/{view}/call                        — the app's module (`ui_call`)
//
// ⚠⚠ Every check is made again HERE, whatever the frame already decided: the
// app is running, the view is its interface, the app was granted what the
// call needs (files:write for a save), the file is one the view applies to,
// and the person may write it (confinement, ACL editor, the write gate —
// locks, filex's own folders, a draft only its owner's). The frame is the
// person's own page, but a check that lives only in a page is a check a
// crafted request skips.
package handlers

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/officesave"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/wasmplugin"
	"github.com/brf-tech/filex/backend/internal/writegate"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// uiView resolves {plugin}/{view} to a running app and its interface view;
// on failure the answer is written.
func (h *AppPlugins) uiView(w http.ResponseWriter, r *http.Request) (*wasmplugin.Installed, *wire.View, bool) {
	p, ok := h.Registry.ByName(chi.URLParam(r, "plugin"))
	if !ok {
		writeErrorSaid(w, r, http.StatusNotFound, "not_found", "app_missing", nil)
		return nil, nil, false
	}
	if state, _ := p.State(); state != wasmplugin.StateRunning {
		writeErrorSaid(w, r, http.StatusNotFound, "unsupported", "app_not_running", nil)
		return nil, nil, false
	}
	if h.offForCaller(w, r, p) {
		return nil, nil, false
	}
	v, ok := p.Manifest.View(chi.URLParam(r, "view"))
	if !ok || v.UI == "" {
		writeErrorSaid(w, r, http.StatusNotFound, "not_found", "app_screen_missing", nil)
		return nil, nil, false
	}
	if !h.appUserPermOK(w, r, p, v.Requires) {
		return nil, nil, false
	}
	return p, v, true
}

// UISave writes what an app's interface saved.
func (h *AppPlugins) UISave(w http.ResponseWriter, r *http.Request) {
	if h.off(w, r) {
		return
	}
	p, v, ok := h.uiView(w, r)
	if !ok {
		return
	}
	if !p.Grants.Has(wasmplugin.PermFilesWrite) {
		writeError(w, r, http.StatusForbidden, "not_granted", apierr.Params{"permission": string(wasmplugin.PermFilesWrite)})
		return
	}
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeError(w, r, http.StatusUnauthorized, "unauthenticated", nil)
		return
	}
	limit := h.Registry.MaxOutputBytes()
	if r.ContentLength > limit {
		writeError(w, r, http.StatusRequestEntityTooLarge, "too_large", apierr.Params{"max": srvtext.Bytes(langOf(r), limit)})
		return
	}
	q := r.URL.Query()
	// The kind it writes: the file it was opened with, or the new name.
	target := keptPath(q.Get("path"))
	if target == "" {
		target = keptPath(q.Get("name"))
	}
	if !h.openAllowed(w, r, p, v, path.Base(strings.ReplaceAll(target, "\\", "/"))) {
		return
	}
	// A save in chunks (app_ui_chunks.go): each chunk is one request under
	// the proxy's body limit, and the file is written once, at the end.
	if q.Get("chunk") == "start" || q.Get("session") != "" {
		h.uiSaveChunk(w, r, p, v, u.ID, limit)
		return
	}
	body, size, cleanup, err := sizedBody(r, limit)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, r, http.StatusRequestEntityTooLarge, "too_large", apierr.Params{"max": srvtext.Bytes(langOf(r), limit)})
			return
		}
		writeError(w, r, http.StatusBadRequest, "bad_body", nil)
		return
	}
	defer cleanup()
	uid := u.ID
	if target := keptPath(q.Get("path")); target != "" {
		h.uiSaveOver(w, r, p, v, target, body, size, uid)
		return
	}
	h.uiSaveNew(w, r, p, v, keptPath(q.Get("dir")), keptPath(q.Get("name")), body, size, uid)
}

// uiSaveOver writes a new version of a file the interface was opened with —
// or of the draft that file is (issue #71: a draft is written only by its
// owner, syspath.OwnDraft, and CommitVersion holds it to that).
func (h *AppPlugins) uiSaveOver(w http.ResponseWriter, r *http.Request, p *wasmplugin.Installed, v *wire.View, target string, body io.Reader, size int64, uid int64) {
	storageID, rels, err := h.resolvePaths(r.Context(), 0, []string{target})
	if errors.Is(err, errOutsideRoot) || errors.Is(err, errSealedPath) {
		writePathsRefused(w, r, err)
		return
	}
	if err != nil || len(rels) != 1 {
		writeError(w, r, http.StatusBadRequest, "bad_path", nil)
		return
	}
	rel := rels[0]
	// Editing together: the file was renamed while it was open, and this is
	// the name it was opened by. Everything below is asked of the new one.
	if sid, now, renamed := h.coeditRenamed(r, p, storageID, rel); renamed {
		storageID, rel = sid, now
	}
	if !ownsStorage(w, r, storageID, "storage") {
		return
	}
	st, err := h.Store.GetStorage(r.Context(), storageID)
	if err != nil || st == nil || !st.Enabled {
		notFound(w, "storage")
		return
	}
	if st.ReadOnly {
		writeReadOnly(w, r, http.StatusConflict)
		return
	}
	if !rootAllows(r.Context(), h.Store, storageID, rel) {
		refuseOutsideRoot(w, r)
		return
	}
	// A draft of the caller's own is theirs to write (making it took
	// files.create); anything else is a save over a file: files.modify
	// there (≥editor), like every other save.
	if !syspath.IsDraftOf(rel, uid) {
		if v := aclCanID(r.Context(), h.ACL, h.Store, storageID, rel, perm.FilesModify); !v.ok {
			if !v.WritePerm(w, r) {
				writeErrorSaid(w, r, http.StatusForbidden, "permission_denied", "app_save_denied", nil)
			}
			return
		}
	}
	// `e2e=1` (filex 0.56, app_ui_e2e.go): a body the browser encrypted with
	// the folder's key, from an app granted files:e2e-plaintext. Without it,
	// a file of an encrypted folder is refused as before.
	e2eSave := wantsE2E(r)
	kind := encryptedAtDoor(r.Context(), h.Store, storageID, rel)
	if e2eSave {
		if !h.e2eDoor(w, r, p, storageID, rel, kind, true) {
			return
		}
	} else if refuseEncryptedAtDoor(w, r, kind, rel, true) {
		return
	}
	drv, err := h.StorageResolver(storageID)
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, "storage_unavailable", nil)
		return
	}
	obj, err := drv.Stat(r.Context(), rel)
	if err != nil || obj.Kind == storage.KindDirectory {
		notFound(w, "file")
		return
	}
	// The kinds the view opens, wherever the server can read the kind: over a
	// file whose stored name is ciphertext (a folder with encrypted names,
	// level 2) the browser chose the app by the decrypted name, and the
	// server holds the save to the grant, the folder, the person's write
	// right and ciphertext only (app_ui_e2e.go).
	if !(e2eSave && kind == encryptedInFolder && e2eKindUnreadable(r.Context(), h.Store, drv, storageID, rel)) && !viewSaves(w, r, v, rel, obj.Mime) {
		return
	}
	// What the save asks beyond its bytes (filex 0.57, app_ui_beside.go):
	// `beside=<ext>`, a format the file cannot hold, written beside it;
	// `conflict=copy`, a conflict copy instead of a refusal.
	aside, ok := uiAsideOf(w, r, rel, e2eSave)
	if !ok {
		return
	}
	// "Only over the file as the app opened it" (`expect`, the listing's
	// size and date - upload_expect.go): asked when the explorer sends it, as
	// it does for a file of an encrypted folder, so a version written
	// meanwhile is never overwritten unseen.
	// In an editing session (coedit.go) the session says it instead: the
	// file must be what the session holds - its base or its last save -
	// whoever of its members saved it last; a session whose saves already go
	// beside the file (savedTo) asks it of that file, and writes there.
	ask := func() (holds bool, at string) {
		inSession, holds, savedTo := h.coeditSaveHolds(r, p, drv, storageID, rel)
		if !inSession {
			holds = uploadExpectHolds(r.Context(), h.Store, h.StorageResolver, storageID, rel, r.URL.Query().Get("expect"))
		}
		if savedTo != "" {
			return holds, savedTo
		}
		return holds, rel
	}
	holds, at := ask()
	switch {
	case !holds && !aside.copy:
		writeErrorSaid(w, r, http.StatusPreconditionFailed, "changed", "app_save_changed", apierr.Params{"name": rel})
		return
	case !holds:
		h.uiSaveAside(w, r, h.aside(w, r, p, v, drv, storageID, rel, true), st, drv, rel, at, aside.ext(at), true, body, size, uid)
		return
	case at == rel && aside.besideOf(rel):
		h.uiSaveAside(w, r, h.aside(w, r, p, v, drv, storageID, rel, false), st, drv, rel, rel, aside.beside, false, body, size, uid)
		return
	case at != rel:
		// A version of the file the session's saves go to: the person's
		// files.modify there, and the kind the view saves.
		if pv := aclCanID(r.Context(), h.ACL, h.Store, storageID, at, perm.FilesModify); !pv.ok {
			if !pv.WritePerm(w, r) {
				writeErrorSaid(w, r, http.StatusForbidden, "permission_denied", "app_save_denied", nil)
			}
			return
		}
		if !viewSaves(w, r, v, at, "") {
			return
		}
	}
	if e2eSave {
		enc, ok := encryptedBody(body)
		if !ok {
			writeErrorSaid(w, r, http.StatusUnprocessableEntity, "not_encrypted", "app_e2e_not_encrypted", apierr.Params{"name": rel})
			return
		}
		body = enc
	}
	// A .csv is written in the file's own way - its delimiter, byte order
	// mark, line ends and encoding, the cells nobody changed as it has them -
	// whichever way the app wrote it (app_ui_csv.go, internal/officesave). A
	// save whose bytes are not what the app declared is refused here, before
	// a byte is written.
	if !e2eSave && at == rel && isCSV(rel) {
		out, ok := h.csvSaveOver(w, r, drv, storageID, rel, obj.Size, body)
		if !ok {
			return
		}
		body, size = bytes.NewReader(out), int64(len(out))
	}
	if !h.roomFor(w, r, storageID, size) {
		return
	}
	actor := uid
	// Asked again once no other write of the file is running, and the session
	// told before the next one begins (which part of its log this save holds:
	// editing together), or another member's save would look like a stranger's.
	still := func(context.Context) error {
		if holds, now := ask(); !holds || now != at {
			return errChanged
		}
		return nil
	}
	landed := func() { h.coeditSaved(r, p, drv, storageID, rel, at) }
	err = h.commitVersion(r.Context(), storageID, at, body, size, &actor, still, landed)
	if errors.Is(err, errChanged) {
		if aside.copy {
			h.uiSaveAside(w, r, h.aside(w, r, p, v, drv, storageID, rel, true), st, drv, rel, at, aside.ext(at), true, body, size, uid)
			return
		}
		writeErrorSaid(w, r, http.StatusPreconditionFailed, "changed", "app_save_changed", apierr.Params{"name": rel})
		return
	}
	if err != nil {
		writeSaveFailure(w, r, err)
		return
	}
	if e2eSave {
		h.auditE2E(r, p, v, storageID, rel, "save", size)
	} else {
		h.auditUISave(r, p, storageID, at, size, "version")
	}
	out := map[string]any{"saved": true, "path": st.Name + "://" + at, "name": path.Base(at), "size": size}
	// A session whose saves go beside the file says so on each of them: a
	// member who joined after the first is told where its saves go too.
	if at != rel {
		if officesave.IsConflictName(path.Base(at)) {
			out["conflict"] = path.Base(at)
		} else {
			out["beside"] = true
		}
	}
	// The listing's date of the version just written: with `size`, the
	// `expect` of the next save over the same file.
	if ms, ok := h.listingModified(r.Context(), storageID, at); ok {
		out["modified"] = ms
	}
	writeJSON(w, http.StatusOK, out)
}

// uiSaveNew writes a NEW file into a folder the person picked in filex's own
// dialog ("save as"), under a free name beside anything already there.
func (h *AppPlugins) uiSaveNew(w http.ResponseWriter, r *http.Request, p *wasmplugin.Installed, v *wire.View, dir, name string, body io.Reader, size int64, uid int64) {
	if dir == "" || name == "" || strings.ContainsAny(name, "/\\\x00") || name == "." || name == ".." || len(name) > 255 {
		writeError(w, r, http.StatusBadRequest, "bad_name", nil)
		return
	}
	folder, ok := h.checkOutputFolder(w, r, dir, p.Row.ID)
	if !ok {
		return
	}
	if gate(w, r, h.ACL, folder.storage.ID, writegate.Writes(strings.Trim(path.Join(folder.rel, name), "/"))) {
		return
	}
	// "Save as" makes a new file: files.create on that name, which also holds
	// a role's blocked file types and folder exceptions to it.
	if v := aclCanID(r.Context(), h.ACL, h.Store, folder.storage.ID, strings.Trim(path.Join(folder.rel, name), "/"), perm.FilesCreate); !v.ok {
		if !v.WritePerm(w, r) {
			writeErrorSaid(w, r, http.StatusForbidden, "permission_denied", "app_save_denied", nil)
		}
		return
	}
	// "Save as" is held to what a save over a file is held to (security
	// review UI-9): the kind of file the view opens — a diagram editor never
	// saves an .html beside the diagram — and the person's quota.
	if !viewSaves(w, r, v, name, mime.TypeByExtension(path.Ext(name))) {
		return
	}
	// A new .csv is written as the app wrote it (there is no file to write it
	// the way of), once its bytes are what the app declared (app_ui_csv.go).
	if isCSV(name) {
		checked, ok := csvCheckDeclared(w, r, name, body)
		if !ok {
			return
		}
		body = checked
	}
	if !h.roomFor(w, r, folder.storage.ID, size) {
		return
	}
	actor := uid
	rel, err := h.CommitSibling(r.Context(), folder.storage.ID, folder.rel, name, body, size, &actor)
	if err != nil {
		if writeE2ERefusal(w, r, err) {
			return
		}
		writeSaveFailure(w, r, err)
		return
	}
	h.auditUISave(r, p, folder.storage.ID, rel, size, "new")
	writeJSON(w, http.StatusCreated, map[string]any{"saved": true, "path": folder.storage.Name + "://" + rel, "name": path.Base(rel), "size": size})
}

// viewSaves holds a save to the kind of file its view opens — a diagram
// editor writes diagrams, never the spreadsheet beside them. On refusal the
// answer is written.
func viewSaves(w http.ResponseWriter, r *http.Request, v *wire.View, name, mimeType string) bool {
	if len(v.Applies.Ext) == 0 && len(v.Applies.Mime) == 0 {
		return true
	}
	if i := strings.IndexByte(mimeType, ';'); i >= 0 {
		mimeType = strings.TrimSpace(mimeType[:i])
	}
	a := v.Applies
	a.Multi = true
	it := wasmplugin.Item{Kind: "file", Mime: mimeType, Ext: strings.TrimPrefix(strings.ToLower(path.Ext(name)), ".")}
	if !wasmplugin.Matches(a, []wasmplugin.Item{it}) {
		writeErrorSaid(w, r, http.StatusUnprocessableEntity, "not_applicable", "app_kind_unsaved", nil)
		return false
	}
	return true
}

// roomFor refuses a save that would put the person over their quota, before
// a byte is written (security review UI-7) — the same ceiling, the same
// answer (507 quota_exceeded) as an upload.
func (h *AppPlugins) roomFor(w http.ResponseWriter, r *http.Request, storageID, size int64) bool {
	if h.Quota == nil {
		return true
	}
	if err := h.Quota.CheckWriteOn(r.Context(), quotastore.OwnerFrom(r.Context()), storageID, size); err != nil {
		if errors.Is(err, quota.ErrTenantQuotaExceeded) {
			writeError(w, r, http.StatusInsufficientStorage, "tenant_quota_exceeded", nil, "code", "TENANT_QUOTA_EXCEEDED")
			return false
		}
		if errors.Is(err, quota.ErrQuotaExceeded) {
			writeError(w, r, http.StatusInsufficientStorage, "quota_exceeded", nil)
			return false
		}
		slog.Warn("app ui save: quota check failed", slog.String("err", err.Error()))
		writeError(w, r, http.StatusInternalServerError, "save_failed", nil)
		return false
	}
	return true
}

// writeSaveFailure answers a save that failed while writing.
//
// ⚠ Security review UI-15: what reaches the interface is a CODE and a
// sentence of filex's own. The error itself — a path on the server's disk, a
// driver's or a database's words — goes to the log, never to the app.
func writeSaveFailure(w http.ResponseWriter, r *http.Request, err error) {
	// A lock, a name filex keeps, somebody else's draft: the gate's own
	// answers (answerGate), as every other write says them.
	if answerGate(w, r, err) {
		return
	}
	if strings.HasPrefix(err.Error(), "read_only") {
		writeReadOnly(w, r, http.StatusConflict)
		return
	}
	if errors.Is(err, quota.ErrTenantQuotaExceeded) {
		writeError(w, r, http.StatusInsufficientStorage, "tenant_quota_exceeded", nil, "code", "TENANT_QUOTA_EXCEEDED")
		return
	}
	if errors.Is(err, quota.ErrQuotaExceeded) {
		writeError(w, r, http.StatusInsufficientStorage, "quota_exceeded", nil)
		return
	}
	if errors.Is(err, errPlaintextIntoEncrypted) {
		writeError(w, r, http.StatusConflict, "plaintext_into_encrypted", nil, "code", codeE2EPlaintextRefused)
		return
	}
	if !isE2EUndecided(err) { // logged where the rule was asked
		slog.Warn("app ui save failed", slog.String("err", err.Error()))
	}
	writeError(w, r, http.StatusInternalServerError, "save_failed", nil)
}

func (h *AppPlugins) auditUISave(r *http.Request, p *wasmplugin.Installed, storageID int64, rel string, size int64, how string) {
	var uid *int64
	if u := auth.UserFrom(r.Context()); u != nil {
		id := u.ID
		uid = &id
	}
	_ = h.Store.InsertAuditEntry(r.Context(), &model.AuditEntry{
		UserID: uid, Action: "app_plugin.ui_save", TargetType: "app_plugin", TargetID: p.Row.Name,
		Metadata: map[string]any{"storage_id": storageID, "path": rel, "size": size, "how": how}, IP: clientIP(r),
	})
}

// sizedBody hands back the request body with its size known: the body itself
// when Content-Length says it, else a spooled copy (a chunked request). Both
// are capped at limit.
func sizedBody(r *http.Request, limit int64) (io.Reader, int64, func(), error) {
	if r.ContentLength >= 0 {
		return http.MaxBytesReader(nil, r.Body, limit), r.ContentLength, func() {}, nil
	}
	f, err := os.CreateTemp("", "filex-ui-save-*")
	if err != nil {
		return nil, 0, func() {}, err
	}
	cleanup := func() { _ = f.Close(); _ = os.Remove(f.Name()) }
	n, err := io.Copy(f, http.MaxBytesReader(nil, r.Body, limit))
	if err != nil {
		cleanup()
		return nil, 0, func() {}, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		cleanup()
		return nil, 0, func() {}, err
	}
	return f, n, cleanup, nil
}
