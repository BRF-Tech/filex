package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/recovery"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/trash"
)

// "Delete the original for good" when a single file is encrypted (`.fxe`):
// what the server still holds of it in the clear, at once, also during the
// protection period (docs/TRASH-VERSIONING.md, "Encrypting is not held back").
//
// ⚠⚠ It must not become a way around the period for anything else, so the
// request proves nothing by itself: the server looks at the encrypted copy
// (encryptedCopyOf). It cannot see that the copy OPENS, and somebody with the
// owner's session can make a file that passes. That is the risk the choice
// carries, and the documentation says so.

const (
	// originalWithin is how old the encrypted copy may be: the explorer asks
	// right after it is stored.
	originalWithin = 24 * time.Hour
	// originalLook is how much of the copy is read.
	originalLook = 1 << 20
)

// AttachStorage wires the storages the encrypted files are looked at on.
func (h *E2E) AttachStorage(resolve func(int64) (storage.Driver, error)) { h.resolve = resolve }

type e2eOriginalReq struct {
	Path      string `json:"path"`      // wire path the original was at
	NodeID    int64  `json:"node_id"`   // its id
	Encrypted string `json:"encrypted"` // wire path of the `.fxe` made from it
}

// PurgeOriginal deletes for good what is left of a file that was encrypted on
// its own: its trash entry, its versions, and those kept of its owner's
// earlier files at the same path.
//
//	POST /api/files/e2e/purge-original {path, node_id, encrypted}
//	  → {versions_deleted, trash_purged}
//
// The original is moved to the trash first, by the ordinary delete. Its owner
// or an administrator may ask, with files.purge on it, as for a folder's
// cleanup.
func (h *E2E) PurgeOriginal(w http.ResponseWriter, r *http.Request) {
	var req e2eOriginalReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	st, rel := h.resolveDir(w, r, req.Path)
	if st == nil {
		return
	}
	est, erel := h.resolveDir(w, r, req.Encrypted)
	if est == nil {
		return
	}
	ctx := r.Context()
	// Deleting for good, on top of the route's `write` (auth/token_verbs.go).
	if !auth.AllowVerb(w, r, auth.VerbDelete) {
		return
	}
	if v := aclCanID(ctx, h.ACL, h.Store, st.ID, rel, perm.FilesPurge); !v.ok || !aclAllowID(ctx, h.ACL, h.Store, st.ID, rel, acl.LevelEditor) {
		if v.ok || !v.WritePerm(w, r) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "insufficient permission"})
		}
		return
	}

	notFound := func() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "original not found in the trash"})
	}
	n, err := h.Store.GetNode(ctx, req.NodeID)
	if err != nil {
		n = nil
	}
	if n != nil && (n.StorageID != st.ID || n.Type != model.NodeTypeFile || n.DeletedAt == nil ||
		strings.Trim(n.StorageKey, "/") != rel) {
		notFound()
		return
	}
	// Versions of a file at this path whose row is gone: the original's own on
	// a storage that has no trash.
	kept, err := h.Store.ListKeptVersionsAt(ctx, st.ID, pathkey.Hash(st.ID, rel))
	if err != nil {
		writeInternal(w, r, "PurgeOriginal", err)
		return
	}
	var owner *int64
	gone := time.Time{}
	if n != nil {
		owner, gone = n.OwnerID, *n.DeletedAt
	}
	for _, k := range kept {
		if n == nil && k.NodeID == req.NodeID {
			owner, gone = k.OwnerID, time.Unix(k.DroppedAt, 0)
		}
	}
	// ⚠ Not those of somebody else's file that was at this path before.
	kept = slices.DeleteFunc(kept, func(k *model.KeptVersion) bool {
		return k.NodeID != req.NodeID && (n == nil || owner == nil || k.OwnerID == nil || *k.OwnerID != *owner)
	})
	actor := auth.UserFrom(ctx)
	if actor == nil || (!actor.IsAdmin() && (owner == nil || *owner != actor.ID)) {
		if n == nil && len(kept) == 0 && actor != nil {
			// Nothing of it is left; said without looking further.
			writeJSON(w, http.StatusOK, map[string]int{"versions_deleted": 0, "trash_purged": 0})
			return
		}
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "only the file's owner or an administrator can delete it for good",
		})
		return
	}
	if n != nil || len(kept) > 0 {
		ok, err := h.encryptedCopyOf(ctx, est, erel, st.ID, rel, n, gone, actor.ID)
		if err != nil {
			writeInternal(w, r, "PurgeOriginal", err)
			return
		}
		if !ok {
			writeError(w, r, http.StatusConflict, "original_not_encrypted", nil, "code", "E2E_COPY_NOT_VERIFIED")
			return
		}
	}

	// Finished even if the client leaves (detachedMutation).
	ctx, cancel := detachedMutation(ctx)
	defer cancel()
	out := map[string]int{"versions_deleted": 0, "trash_purged": 0}
	if h.cleanVersions != nil {
		if n != nil {
			vs, err := h.cleanVersions.List(ctx, n.ID)
			if err != nil {
				writeInternal(w, r, "PurgeOriginal", err)
				return
			}
			for _, v := range vs {
				if err := h.cleanVersions.HardDeleteVersion(ctx, v.ID); err != nil {
					writeInternal(w, r, "PurgeOriginal", err)
					return
				}
				out["versions_deleted"]++
			}
		}
		out["versions_deleted"] += h.cleanVersions.DropKept(ctx, kept)
	}
	if n != nil && h.cleanTrash != nil {
		if err := h.cleanTrash.PurgeOne(ctx, n.ID); err != nil && !errors.Is(err, trash.ErrNotInTrash) {
			writeInternal(w, r, "PurgeOriginal", err)
			return
		} else if err == nil {
			out["trash_purged"]++
		}
	}
	_ = h.Store.InsertAuditEntry(ctx, &model.AuditEntry{
		UserID: &actor.ID, Action: "e2e.original_purged", TargetType: "node", TargetID: strconv.FormatInt(req.NodeID, 10),
		Metadata: map[string]any{
			"storage": st.Name, "path": rel, "encrypted": erel, "actor_email": actor.Email,
			"versions_deleted": out["versions_deleted"], "trash_purged": out["trash_purged"],
			"protection_days": recovery.Days(ctx, h.Store),
		},
		IP: clientIP(r),
	})
	writeJSON(w, http.StatusOK, out)
}

// encryptedCopyOf reports whether the file at erel is what encrypting the
// original at rel makes: a `.fxe` beside it, stored whole not long ago by the
// person who then put the original in the trash, whose header says as many bytes
// as the original had, and whose body looks like ciphertext. orig is nil where
// the original's row is gone; its size is not known then.
func (h *E2E) encryptedCopyOf(ctx context.Context, est *model.Storage, erel string, storageID int64, rel string, orig *model.Node, gone time.Time, actor int64) (bool, error) {
	if est.ID != storageID || path.Dir("/"+erel) != path.Dir("/"+rel) || h.resolve == nil {
		return false, nil
	}
	c, err := h.Store.GetNodeByPath(ctx, est.ID, pathkey.Hash(est.ID, erel))
	if err != nil || c == nil {
		return false, nil
	}
	if c.Type != model.NodeTypeFile || !e2e.LooksEncryptedFile(c.Name) || c.DeletedAt != nil || c.TransferState == model.TransferStateStaged || c.TransferState == model.TransferStateFailed ||
		c.OwnerID == nil || *c.OwnerID != actor || orig != nil && (orig.DeletedBy == nil || *orig.DeletedBy != actor) {
		return false, nil
	}
	// Whole seconds: the engines keep the two with different precision.
	made := c.CreatedAt.Truncate(time.Second)
	if gone.Truncate(time.Second).Before(made) || time.Since(made) > originalWithin {
		return false, nil
	}
	drv, err := h.resolve(est.ID)
	if err != nil {
		return false, err
	}
	obj, err := drv.Stat(ctx, erel)
	if errors.Is(err, storage.ErrNotFound) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	head := readHead(ctx, drv, erel, e2e.FileHeaderFixedLen+e2e.FileHeaderMaxLen+originalLook)
	plain, whole, ok := e2e.FileSizes(head)
	if !ok || obj.Size != whole || orig != nil && orig.Size != plain {
		return false, nil
	}
	if err := e2e.CheckSealedPart(bytes.NewReader(head), int64(len(head)), 0, int64(len(head))); errors.Is(err, e2e.ErrNotSealed) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return true, nil
}

// sealedNow reports whether the file is encrypted on its storage: only then are
// the versions of it that the protection period holds dropped with a folder's
// cleanup. Everything goes when the period is off.
func (h *E2E) sealedNow(ctx context.Context, n *model.Node) bool {
	if recovery.Days(ctx, h.Store) == 0 {
		return true
	}
	if h.resolve == nil {
		return false
	}
	drv, err := h.resolve(n.StorageID)
	if err != nil {
		return false
	}
	return plaindoor.SealedAt(ctx, drv, strings.Trim(n.Path, "/"))
}
