// Package handlers — trash_held.go
//
// Endpoints (issue #383):
//
//	GET  /api/admin/trash/held                 (admin) deleted folders the purge keeps
//	POST /api/admin/trash/held/{id}/reattach   (admin) put their live rows back where the storage has them
//	POST /api/admin/trash/held/{id}/discard    (admin) reattach, then queue the folder's ordinary delete
//
// A held folder is a deleted folder row that live rows still name as their
// parent: the purge keeps it, because the parent_id cascade would take them
// with it (trash.ErrRowsStillUnder). Older versions left this shape behind and
// the trash listing never shows it (such a row is usually deleted where it
// stood, trash.Vanished), so this is where an administrator sees it and
// decides. Neither action deletes anything for good: discard puts the folder
// in the trash the way the explorer's delete does, for the retention window.
package handlers

import (
	"errors"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/realtime"
	"github.com/brf-tech/filex/backend/internal/rowgate"
	"github.com/brf-tech/filex/backend/internal/trash"
)

// HeldList answers the deleted folders the purge keeps, in the caller's reach:
// `{folders: [trash.HeldEntry], total}`. An install without any answers an
// empty list; the Trash page shows nothing for it.
func (h *Trash) HeldList(w http.ResponseWriter, r *http.Request) {
	if h.Service == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "trash service unavailable"})
		return
	}
	held, err := h.Service.HeldFolders(r.Context(), trash.Reach(r.Context()), 0)
	if err != nil {
		writeInternal(w, r, "HeldList", err)
		return
	}
	root, rooted := confine.RootFrom(r.Context())
	kept := held[:0]
	for _, e := range held {
		// An embedded client's root holds here too, as in the trash listing.
		if rooted && !root.Within(e.StorageName, e.Path) {
			continue
		}
		kept = append(kept, e)
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": kept, "total": len(kept)})
}

// HeldReattach puts the live rows under held folder {id} back where the
// storage has them (trash.Service.Reattach): `{ok, folder_id, moved, skipped,
// revived}`.
func (h *Trash) HeldReattach(w http.ResponseWriter, r *http.Request) {
	n, ok := h.heldFolder(w, r)
	if !ok {
		return
	}
	res, ok := h.reattach(w, r, n)
	if !ok {
		return
	}
	orig, _ := trash.OriginalPath(n)
	auth.SetAuditTarget(r.Context(), strconv.FormatInt(n.ID, 10), orig)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "folder_id": res.FolderID, "moved": res.Moved, "skipped": res.Skipped, "revived": res.Revived,
		"from_trash": res.FromTrash,
	})
}

// HeldDiscard is the other way out: the folder and what is under it go to the
// trash, the ordinary way. Its live rows are put back under the live folder
// first (Reattach), so the folder the delete names is the one they are in,
// and then the delete is a job of the queue - the explorer's own delete, with
// its gates (names, app locks) - which moves the bytes into `.filex-trash/`
// and its rows with them: restorable for the retention window, purged after
// it. 202 `{op, moved, revived}`.
func (h *Trash) HeldDiscard(w http.ResponseWriter, r *http.Request) {
	if h.Ops == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "ops queue unavailable"})
		return
	}
	n, ok := h.heldFolder(w, r)
	if !ok {
		return
	}
	if st := readOnlyStorage(r.Context(), h.Store, n.StorageID); st != nil {
		writeError(w, r, http.StatusForbidden, "read_only", apierr.Params{"storage": st.Name}, "code", "READ_ONLY")
		return
	}
	res, ok := h.reattach(w, r, n)
	if !ok {
		return
	}
	orig, _ := trash.OriginalPath(n)
	op, err := h.Ops.Submit(r.Context(), ops.OpDelete, n.StorageID, []string{strings.Trim(orig, "/")}, "")
	if answerGate(w, r, err) {
		return
	}
	if err != nil {
		writeInternal(w, r, "HeldDiscard", err)
		return
	}
	auth.SetAuditTarget(r.Context(), strconv.FormatInt(n.ID, 10), orig)
	writeJSON(w, http.StatusAccepted, map[string]any{"op": op, "moved": res.Moved, "revived": res.Revived})
}

// heldFolder reads {id} and judges it for the caller: the caller's tenant
// (ownsNode) and an embedded client's root. A refusal is written, and ok is
// false.
func (h *Trash) heldFolder(w http.ResponseWriter, r *http.Request) (*model.Node, bool) {
	if h.Service == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "trash service unavailable"})
		return nil, false
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id"})
		return nil, false
	}
	if !ownsNode(w, r, h.Store, id, "folder") {
		return nil, false
	}
	n, err := h.Store.GetNode(r.Context(), id)
	if err != nil || n == nil || n.DeletedAt == nil || n.Type != model.NodeTypeDirectory {
		writeError(w, r, http.StatusNotFound, "folder_not_held", nil, "code", "NOT_HELD")
		return nil, false
	}
	if root, rooted := confine.RootFrom(r.Context()); rooted {
		orig, known := trash.OriginalPath(n)
		if !known || !root.Within(h.storageName(r.Context(), n.StorageID), orig) {
			confine.Refuse(w)
			return nil, false
		}
	}
	return n, true
}

// reattach runs trash.Service.Reattach for n under the storage's row gate (a
// fence instead, for a folder an object store brings back from the trash one
// object at a time: Service.RestoreFence) and answers its refusals. A
// refusal is written, and ok is false.
func (h *Trash) reattach(w http.ResponseWriter, r *http.Request, n *model.Node) (trash.ReattachResult, bool) {
	// Finished even if the client leaves (detachedMutation): the rows move one
	// at a time.
	ctx, cancel := detachedMutation(r.Context())
	defer cancel()
	done, err := h.placeTurn(r.Context(), n.StorageID, n.ID)
	if err != nil {
		writeDriverErr(w, r, "restore", err)
		return trash.ReattachResult{}, false
	}
	defer done()
	release, err := rowgate.HoldCtx(r.Context(), n.StorageID, h.Service.RestoreFence(ctx, n.StorageID, n.ID)...)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return trash.ReattachResult{}, false
	}
	res, err := h.Service.Reattach(ctx, n.ID)
	release()
	if err != nil {
		var conflict *trash.ConflictError
		switch {
		case errors.As(err, &conflict):
			name := path.Base(conflict.Path)
			writeError(w, r, http.StatusConflict, "name_taken", apierr.Params{"name": name},
				"code", "EXISTS", "name", name, "path", conflict.Path)
		case errors.Is(err, trash.ErrNotHeld):
			writeError(w, r, http.StatusNotFound, "folder_not_held", nil, "code", "NOT_HELD")
		case errors.Is(err, trash.ErrFolderNotThere):
			orig, _ := trash.OriginalPath(n)
			writeError(w, r, http.StatusConflict, "held_folder_not_there", apierr.Params{"path": orig}, "code", "NOT_THERE")
		default:
			writeInternal(w, r, "reattach", err)
		}
		return trash.ReattachResult{}, false
	}
	switch {
	case res.Revived && res.FromTrash:
		// The ordinary restore: bytes and rows back from `.filex-trash/`,
		// indexed and scanned like every restore.
		h.announceRestore(ctx, n.ID)
	case res.Revived:
		// Deleted where it stood: the folder row alone came back. The rows
		// under it were live all along (indexed, scanned when they came), so
		// only the folder is indexed, and the folder it is in is told.
		if folder, err := h.Store.GetNode(ctx, n.ID); err == nil && folder != nil {
			protocolsync.New(h.Store, h.Index, nil, "").IndexNode(ctx, folder)
			emitFolderChange(folder.StorageID, path.Dir(normalizeDBPath(folder.Path)), realtime.ChangeEvent{
				Action: "create", Name: folder.Name,
			})
		}
	default:
		// The live folder's open listings: the rows it shows changed.
		if folder, err := h.Store.GetNode(ctx, res.FolderID); err == nil && folder != nil {
			emitFolderChange(folder.StorageID, normalizeDBPath(folder.Path), realtime.ChangeEvent{Action: "create"})
		}
	}
	return res, true
}
