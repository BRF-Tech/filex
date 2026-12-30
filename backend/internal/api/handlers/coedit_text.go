// Package handlers — coedit_text.go
//
// Editing a text together (#630): the relay of coedit.go for filex's own text
// editor, without an app in between.
//
//	POST /api/files/coedit/join                {path, e2e?, unsent?}
//	POST /api/files/coedit/{sid}/append        {client, token, kind: "text", base, ctr, ct}
//	POST /api/files/coedit/{sid}/key|ticket|leave
//	PUT  /api/files/coedit/{sid}/save?client=&token=&through=[&e2e=1]
//	PUT  /api/files/coedit/{sid}/blob/{name} · GET …
//	GET  /api/files/coedit/status?path=        who has a file open, with any app
//
// The session, its key, its order of entries and its saves are an app's. What
// differs:
//
//   - who may join is whoever may open the file, and who writes is whoever may
//     change it: no app has to be installed or granted anything;
//   - only text, up to maxCoEditText;
//   - a change needs no lease (coedit.KindText);
//   - a member who may change the file does not get in while another program
//     has it open for editing: 409 coedit_locked, with who. The page shows the
//     file and says so;
//   - a save names the session, not a path: it lands on the session's file,
//     wherever that was renamed to.
package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path"
	"strconv"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/coedit"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/officesave"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// textBuild is the build the members of a text's session share: the format of
// what they append. A page that writes another one gets another number.
const textBuild = "text-1"

// maxCoEditText is the largest text edited together.
const maxCoEditText = 5 << 20

// coeditTextLimit is maxCoEditText as the storage holds it: an encrypted
// folder's file is its text, sealed in parts.
func coeditTextLimit(encrypted bool) int64 {
	if encrypted {
		return maxCoEditText + maxCoEditText/64 + 4096
	}
	return maxCoEditText
}

// file resolves a wire path to a storage of the caller's and a path in it the
// caller may read; on failure the answer is written. Whoever may not read the
// file is told nothing about its session.
func (h *CoEdit) file(w http.ResponseWriter, r *http.Request, target string) (*model.Storage, string, bool) {
	ctx := r.Context()
	storageID, rels, err := h.Apps.resolvePaths(ctx, 0, []string{target})
	if errors.Is(err, errOutsideRoot) || errors.Is(err, errSealedPath) {
		writePathsRefused(w, r, err)
		return nil, "", false
	}
	if err != nil || len(rels) != 1 {
		writeError(w, r, http.StatusBadRequest, "bad_path", nil)
		return nil, "", false
	}
	rel := rels[0]
	st, ok := h.storage(w, r, storageID, rel)
	if !ok {
		return nil, "", false
	}
	if !aclAllowName(ctx, h.Apps.ACL, h.Apps.Store, st.Name, rel, acl.LevelViewer) {
		writeErrorSaid(w, r, http.StatusNotFound, "not_found", "path_missing", nil)
		return nil, "", false
	}
	return st, rel, true
}

// storage is a storage the caller's tenant and token reach, at rel.
func (h *CoEdit) storage(w http.ResponseWriter, r *http.Request, storageID int64, rel string) (*model.Storage, bool) {
	if !ownsStorage(w, r, storageID, "storage") {
		return nil, false
	}
	st, err := h.Apps.Store.GetStorage(r.Context(), storageID)
	if err != nil || st == nil || !st.Enabled {
		notFound(w, "storage")
		return nil, false
	}
	if !rootAllows(r.Context(), h.Apps.Store, storageID, rel) {
		refuseOutsideRoot(w, r)
		return nil, false
	}
	return st, true
}

// mayChange asks files.modify at rel on a storage that takes writes.
func (h *CoEdit) mayChange(w http.ResponseWriter, r *http.Request, st *model.Storage, rel string) bool {
	if st.ReadOnly {
		writeReadOnly(w, r, http.StatusConflict)
		return false
	}
	if v := aclCanID(r.Context(), h.Apps.ACL, h.Apps.Store, st.ID, rel, perm.FilesModify); !v.ok {
		if !v.WritePerm(w, r) {
			writeErrorSaid(w, r, http.StatusForbidden, "permission_denied", "app_save_denied", nil)
		}
		return false
	}
	return true
}

// textE2E is AppPlugins.e2eDoor for the text editor: the page has the folder's
// key itself, so nobody has to be granted the plaintext. kind is
// encryptedAtDoor's answer.
func (h *CoEdit) textE2E(w http.ResponseWriter, r *http.Request, storageID int64, rel, kind string) bool {
	if kind != encryptedInFolder {
		refuseEncryptedAtDoor(w, r, kind, rel, false)
		return false
	}
	if _, inVault := h.Apps.ACL.VaultRoot(r.Context(), storageID, rel); inVault {
		writeErrorSaid(w, r, http.StatusForbidden, "encrypted", "app_e2e_vault", apierr.Params{"name": rel})
		return false
	}
	return true
}

// textKind holds the text editor to texts of a size it can edit together. The
// kind of a file whose stored name is ciphertext (unread) is the page's to
// know: it has the name.
func (h *CoEdit) textKind(w http.ResponseWriter, r *http.Request, storageID int64, rel string, size int64, unread, encrypted bool) bool {
	if !unread && !isTextSafePath(rel) {
		n, err := h.Apps.Store.GetNodeByPath(r.Context(), storageID, pathkey.Hash(storageID, normalizeDBPath(rel)))
		if err != nil || n == nil || !isTextualMime(n.Mime) {
			writeError(w, r, http.StatusUnprocessableEntity, "coedit_not_text", nil)
			return false
		}
	}
	if size > coeditTextLimit(encrypted) {
		writeError(w, r, http.StatusRequestEntityTooLarge, "coedit_too_large", nil)
		return false
	}
	return true
}

// writeCoEditLocked answers a member another program keeps out: who has the
// file, as /api/files/locks says it.
func writeCoEditLocked(w http.ResponseWriter, r *http.Request, l *model.FileLock, u *model.User) {
	body := lockSeen(l, u)
	writeJSON(w, http.StatusConflict, map[string]any{
		"error": "coedit_locked", "message": lockSentence(r, l, u), "holder": body, "since": body["since"],
	})
}

// errSaveOrder: a member saves less than the file already holds.
var errSaveOrder = errors.New("coedit: an older save")

// SaveText writes what a member's page made of the log up to `through` over
// the session's file.
//
//	PUT …/coedit/{sid}/save?client=&token=&through=[&e2e=1]  (body: the text; e2e: sealed with the folder key)
//	→ 200 {saved, path, name, size, modified?, conflict?}
//	· 409 coedit_save_order: the file holds a later save already
//	· 412 changed: an encrypted folder's file was changed outside the session
//
// A file somebody changed outside the session is not overwritten: the text
// goes to a conflict copy beside it (`conflict`), and so do the session's next
// saves. In an encrypted folder the server cannot name a new file, so the save
// is refused and the page decides.
func (h *CoEdit) SaveText(w http.ResponseWriter, r *http.Request) {
	d, ok := h.door(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	s, m, ok := h.member(w, r, d, q.Get("client"), q.Get("token"))
	if !ok {
		return
	}
	if !m.CanEdit {
		writeCoEditError(w, r, coedit.ErrReadOnly)
		return
	}
	through, err := strconv.ParseUint(q.Get("through"), 10, 63)
	if err != nil {
		writeCoEditError(w, r, coedit.ErrBadRequest)
		return
	}
	ctx := r.Context()
	st, ok := h.storage(w, r, s.StorageID, s.Path)
	if !ok || !h.mayChange(w, r, st, s.Path) {
		return
	}
	kind := encryptedAtDoor(ctx, h.Apps.Store, st.ID, s.Path)
	sealed := wantsE2E(r)
	switch {
	case !sealed && refuseEncryptedAtDoor(w, r, kind, s.Path, true):
		return
	case sealed && kind == "":
		writeErrorSaid(w, r, http.StatusConflict, "changed", "app_save_changed", apierr.Params{"name": s.Path})
		return
	case sealed && !h.textE2E(w, r, st.ID, s.Path, kind):
		return
	}
	limit := coeditTextLimit(sealed)
	body, size, cleanup, err := sizedBody(r, limit)
	defer cleanup()
	if err != nil || size > limit {
		var tooBig *http.MaxBytesError
		if err == nil || errors.As(err, &tooBig) {
			writeError(w, r, http.StatusRequestEntityTooLarge, "coedit_too_large", nil)
			return
		}
		writeError(w, r, http.StatusBadRequest, "bad_body", nil)
		return
	}
	if sealed {
		if body, ok = encryptedBody(body); !ok {
			writeErrorSaid(w, r, http.StatusUnprocessableEntity, "not_encrypted", "app_e2e_not_encrypted", apierr.Params{"name": s.Path})
			return
		}
	}
	drv, err := h.Apps.StorageResolver(st.ID)
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, "storage_unavailable", nil)
		return
	}
	if obj, err := drv.Stat(ctx, s.Path); err != nil || obj.Kind == storage.KindDirectory {
		notFound(w, "file")
		return
	}
	at := s.Path
	if s.SavedTo != "" {
		at = s.SavedTo
		if !h.mayChange(w, r, st, at) {
			return
		}
	}
	if !h.Apps.roomFor(w, r, st.ID, size) {
		return
	}
	// The question before the write and again once no other write of the file
	// is running: the file is what the session holds, and the save is not
	// behind it.
	still := func(ctx context.Context) error {
		now, err := h.Relay.Session(ctx, s.SID)
		if err != nil {
			return err
		}
		if through < uint64(now.SavedThrough) || through > uint64(now.Head) {
			return errSaveOrder
		}
		if now.StorageID != s.StorageID || now.Path != s.Path || now.SavedTo != s.SavedTo || !coeditHolds(ctx, now, drv) {
			return errChanged
		}
		return nil
	}
	saved := func(target string, _ int64) {
		h.textSaved(ctx, r, st, drv, s, m, through, target)
	}
	err = still(ctx)
	if err == nil {
		err = h.Apps.commitVersion(ctx, st.ID, at, body, size, &m.UserID, still, func() { saved(at, size) })
	}
	switch {
	case errors.Is(err, errSaveOrder):
		writeError(w, r, http.StatusConflict, "coedit_save_order", nil)
		return
	case errors.Is(err, coedit.ErrNoSession):
		writeCoEditError(w, r, err)
		return
	case errors.Is(err, errChanged) && !sealed:
		h.Apps.uiSaveAside(w, r, uiSaver{saved: saved}, st, drv, s.Path, at, officesave.DocExt(at), true, body, size, m.UserID)
		return
	case errors.Is(err, errChanged):
		writeErrorSaid(w, r, http.StatusPreconditionFailed, "changed", "app_save_changed", apierr.Params{"name": s.Path})
		return
	case err != nil:
		writeSaveFailure(w, r, err)
		return
	}
	out := map[string]any{"saved": true, "path": st.Name + "://" + at, "name": path.Base(at), "size": size}
	if at != s.Path {
		out["conflict"] = path.Base(at)
	}
	if ms, ok := h.Apps.listingModified(ctx, st.ID, at); ok {
		out["modified"] = ms
	}
	writeJSON(w, http.StatusOK, out)
}

// textSaved records a save in its session and in the audit log.
func (h *CoEdit) textSaved(ctx context.Context, r *http.Request, st *model.Storage, drv storage.Driver, s *model.CoEditSession, m *model.CoEditMember, through uint64, target string) {
	obj, err := drv.Stat(ctx, target)
	to := ""
	if target != s.Path {
		to = target
	}
	if err == nil {
		_, err = h.Relay.SavedTo(ctx, s.SID, m.Client, through, coeditSig(&obj), to)
	}
	if err != nil {
		slog.Warn("coedit: a text was written but not recorded in its session",
			slog.String("sid", s.SID), slog.String("client", m.Client), slog.String("err", err.Error()))
	}
	meta := map[string]any{"storage_id": st.ID, "path": s.Path, "session": s.SID, "client": m.Client, "through": through}
	if to != "" {
		meta["saved_to"] = to
	}
	_ = h.Apps.Store.InsertAuditEntry(ctx, &model.AuditEntry{
		UserID: &m.UserID, Action: AuditActionTextSaved, TargetType: "file", TargetID: joinAdapterPath(st.Name, target),
		Metadata: meta, IP: clientIP(r),
	})
}

// Status says who is editing a file together, with whatever app, and what of
// it is saved: for the page that opens the file, before it joins.
//
//	GET /api/files/coedit/status?path=
//	→ 200 {active, app?, members: [{user, name, can_edit}], unsaved, saved_at?, saved_by?}
//
// `unsaved` without `active`: the members left before their work was saved;
// the next one who joins finds it.
func (h *CoEdit) Status(w http.ResponseWriter, r *http.Request) {
	if !h.on(w, r) {
		return
	}
	st, rel, ok := h.file(w, r, keptPath(r.URL.Query().Get("path")))
	if !ok {
		return
	}
	got, err := h.Relay.Status(r.Context(), st.ID, rel)
	if err != nil {
		writeInternal(w, r, "Status", err)
		return
	}
	members := []map[string]any{}
	out := map[string]any{"active": false, "unsaved": false}
	if got != nil {
		seen := map[string]int{}
		for _, m := range got.Members {
			// Two tabs of one person are one person here.
			if i, twice := seen[m.User]; twice {
				if m.CanEdit {
					members[i]["can_edit"] = true
				}
				continue
			}
			seen[m.User] = len(members)
			members = append(members, map[string]any{"user": m.User, "name": m.Name, "can_edit": m.CanEdit})
		}
		out["active"], out["app"], out["unsaved"] = len(members) > 0, got.Session.App, coedit.Unsaved(got.Session)
		if got.Session.SavedMs > 0 {
			out["saved_at"], out["saved_by"] = got.Session.SavedMs, got.Session.SavedBy
		}
	}
	out["members"] = members
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// FileMoved takes the sessions of a file or a folder filex moved along
// (protocolsync.ObserveMoves).
func (h *CoEdit) FileMoved(ctx context.Context, fromStorage int64, from string, toStorage int64, to string) {
	if h == nil || h.Relay == nil || h.Apps == nil {
		return
	}
	err := h.Relay.Moved(ctx, coedit.Move{
		FromStorage: fromStorage, From: from, ToStorage: toStorage, To: to,
		Resign: func(ctx context.Context, was, now, sig string) string {
			return h.resign(ctx, fromStorage, was, toStorage, now, sig)
		},
	})
	if err != nil {
		slog.Warn("coedit: an editing session did not follow its file",
			slog.String("from", from), slog.String("to", to), slog.String("err", err.Error()))
	}
}

// resign is sig read again of a file that was moved: many storages give the
// copy a new date. Only when the version that was moved is the one sig says -
// it kept its date or its etag, or the catalogue's row, still at the old
// path, has them.
func (h *CoEdit) resign(ctx context.Context, fromStorage int64, from string, toStorage int64, to, sig string) string {
	size, ms, etag, ok := parseCoEditSig(sig)
	if !ok || h.Apps.StorageResolver == nil {
		return sig
	}
	drv, err := h.Apps.StorageResolver(toStorage)
	if err != nil {
		return sig
	}
	obj, err := drv.Stat(ctx, to)
	if err != nil || obj.Size != size {
		return sig
	}
	same := obj.Mtime.UnixMilli() == ms || (etag != "" && obj.Etag == etag)
	if !same {
		n, err := h.Apps.Store.GetNodeByPath(ctx, fromStorage, pathkey.Hash(fromStorage, protocolsync.NormalizePath(from)))
		same = err == nil && n != nil && n.Size == size && n.BackendMtime != nil && n.BackendMtime.UnixMilli() == ms
	}
	if !same {
		return sig
	}
	return coeditSig(&obj)
}
