package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/filelock"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/writegate"
)

// Who is editing a file (internal/filelock, docs/API.md → File locks).
//
//	POST /api/files/locks          {path, client, label}  take a lock
//	POST /api/files/locks/renew    {tokens}               keep them
//	POST /api/files/locks/release  {tokens}               let go of them
//	GET  /api/files/locks?path=                           who has it
//	POST /api/files/locks/break    {path}                 end somebody's
//
// A lock taken here and one a WebDAV client takes are the same lock. It is on
// a file, taken by whoever may change the file; a client that is told 423
// opens the file for reading.
//
// ⚠ A lock says who is editing a document, so every answer is bounded by what
// the caller may see of the storage, and is asked for afresh: a storage of
// another tenant, a path outside a token's folder and a path without a grant
// answer what a missing one does, before the lock table is asked.

const (
	// maxLockTokens bounds one renewal; a client with more sends two.
	maxLockTokens = 500
	// maxLocksInside bounds the locks GET lists below a folder.
	maxLocksInside = 100
)

// FileLocks serves /api/files/locks.
type FileLocks struct {
	M     *Manager
	Locks *filelock.Service
	// Enabled is FILEX_FILE_LOCKS. Off, every route answers 501: a client
	// then opens files without asking, as with a filex that has no locks.
	Enabled bool
	// ReleaseSeconds is how long a client keeps a lock once the file is
	// closed there (FILEX_FILE_LOCKS_RELEASE_SECONDS). 0 leaves it to the
	// client.
	ReleaseSeconds int
}

// placeOf resolves a wire path (`docs://a/b.txt`) to its storage and clean
// relative path ("" = the storage), and holds it to the caller's tenant and
// token root: the root is asked before the storage is looked up, and a storage
// outside the tenant reads exactly like one that does not exist. bad answers a
// path that is none.
func (h *Manager) placeOf(w http.ResponseWriter, r *http.Request, wire string, bad func(detail string)) (*model.Storage, string, bool) {
	ctx := r.Context()
	if auth.UserFrom(ctx) == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return nil, "", false
	}
	adapter, rel := splitAdapterPath(confinedPath(ctx, wire))
	if adapter == "" || pathHasDotDot(rel) {
		bad("path must be <storage>://<path>")
		return nil, "", false
	}
	rel = strings.Trim(path.Clean("/"+rel), "/")
	if !rootAllowsNamed(ctx, adapter, rel) {
		refuseOutsideRoot(w, r)
		return nil, "", false
	}
	st, err := h.Store.GetStorageByName(ctx, adapter)
	if err != nil || st == nil || !scopeOf(ctx).CanAccessStorage(st.ID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown adapter: " + adapter})
		return nil, "", false
	}
	if !rootAllowsIn(ctx, st, rel) {
		refuseOutsideRoot(w, r)
		return nil, "", false
	}
	return st, rel, true
}

// owns reports whether u is the recorded owner of what is at rel.
func (h *Manager) owns(ctx context.Context, storageID int64, rel string, u *model.User) bool {
	if u == nil {
		return false
	}
	n, err := h.Store.GetNodeByPath(ctx, storageID, pathkey.Hash(storageID, normalizeDBPath(rel)))
	if err != nil || n == nil {
		return false
	}
	owner, err := h.Store.GetNodeOwner(ctx, n.ID)
	return err == nil && owner != nil && *owner == u.ID
}

// on answers 501 while the locks are off.
func (h *FileLocks) on(w http.ResponseWriter) bool {
	if h.Enabled && h.Locks != nil {
		return true
	}
	writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "file_locks_off"})
	return false
}

func lockBadRequest(w http.ResponseWriter, detail string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "detail": detail})
}

// unavailable is the answer when the lock table (or the grants) cannot be
// read. It is not a refusal: a client goes on without the lock.
func (h *FileLocks) unavailable(w http.ResponseWriter, err error) {
	slog.Warn("file locks", slog.String("err", err.Error()))
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "file_locks_unavailable"})
}

// at is placeOf plus what the caller may do there; a path the caller may not
// see answers 404, as one with nothing at it. set is nil where no resolver is
// wired (a handler built by hand in a test), and everything is allowed.
func (h *FileLocks) at(w http.ResponseWriter, r *http.Request, wire string) (st *model.Storage, rel string, set *acl.Set, ok bool) {
	st, rel, ok = h.M.placeOf(w, r, wire, func(detail string) { lockBadRequest(w, detail) })
	if !ok || h.M.ACL == nil {
		return st, rel, nil, ok
	}
	set, err := h.M.ACL.LoadSet(r.Context(), auth.UserFrom(r.Context()), st)
	if err != nil {
		h.unavailable(w, err)
		return nil, "", nil, false
	}
	if set == nil || !set.CanSee(rel) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return nil, "", nil, false
	}
	return st, rel, set, true
}

// maxLockDevice is the width of file_locks.device.
const maxLockDevice = 64

type fileLockReq struct {
	Path   string   `json:"path"`
	Client string   `json:"client"`
	Label  string   `json:"label"`
	Device string   `json:"device"`
	Tokens []string `json:"tokens"`
}

func (h *FileLocks) body(w http.ResponseWriter, r *http.Request) (fileLockReq, bool) {
	var req fileLockReq
	raw, ok := confinedBody(w, r, 1<<17)
	if !ok {
		return req, false
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		lockBadRequest(w, "bad json")
		return req, false
	}
	if len(req.Tokens) > maxLockTokens {
		lockBadRequest(w, "too many tokens")
		return req, false
	}
	return req, true
}

// lockSeen is a lock as it is shown to somebody who may see the file: who,
// since when, and whether it is their own - only then with what it was taken
// from (the name of one's computer is nobody else's business).
func lockSeen(l *model.FileLock, u *model.User) map[string]any {
	mine := u != nil && l.HolderUserID == u.ID
	v := map[string]any{"name": l.HolderName, "since": time.UnixMilli(l.TakenMs).UTC().Format(time.RFC3339), "mine": mine}
	if mine {
		v["client"], v["label"], v["device"] = l.Client, l.Label, l.Device
	}
	return v
}

// lockSentence is who has the file, said to u in the reader's language.
func lockSentence(r *http.Request, l *model.FileLock, u *model.User) string {
	key, vars := "server.file_lock.locked", srvtext.Vars{"name": l.HolderName}
	switch {
	case u != nil && l.HolderUserID == u.ID && l.Label != "":
		key, vars = "server.file_lock.locked_mine_at", srvtext.Vars{"computer": l.Label}
	case u != nil && l.HolderUserID == u.ID:
		key, vars = "server.file_lock.locked_mine", nil
	case l.HolderName == "":
		key, vars = "server.file_lock.locked_unknown", nil
	}
	return srvtext.Text(langOf(r), key, vars)
}

// Take is POST /api/files/locks.
func (h *FileLocks) Take(w http.ResponseWriter, r *http.Request) {
	if !h.on(w) {
		return
	}
	ctx := r.Context()
	req, ok := h.body(w, r)
	if !ok {
		return
	}
	if req.Client != filelock.ClientMount {
		lockBadRequest(w, "client must be mount")
		return
	}
	if len(req.Device) > maxLockDevice {
		lockBadRequest(w, "device is too long")
		return
	}
	st, rel, set, ok := h.at(w, r, req.Path)
	if !ok {
		return
	}
	need, isDir := h.whatIsThere(ctx, st, rel)
	if rel == "" || isDir {
		lockBadRequest(w, "a lock is on a file")
		return
	}
	if set != nil && !requireCan(w, r, set, rel, need, "insufficient permission") {
		return
	}
	if st.ReadOnly {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "storage is read-only"})
		return
	}
	if gate(w, r, h.M.ACL, st.ID, writegate.Writes(rel)) {
		return
	}
	u := auth.UserFrom(ctx)
	token, l, err := h.Locks.Take(ctx, time.Now(), filelock.Want{
		Place: filelock.At(st.ID, rel),
		For:   filelock.Lease,
		Holder: filelock.Holder{
			UserID: u.ID, Name: filelock.NameOf(u), Client: req.Client, Label: cutLabel(req.Label), Device: req.Device,
		},
	})
	var locked *filelock.LockedError
	switch {
	case errors.As(err, &locked):
		body := lockSeen(locked.Lock, u)
		writeJSON(w, http.StatusLocked, map[string]any{
			"error": "file_locked", "message": lockSentence(r, locked.Lock, u), "holder": body, "since": body["since"],
		})
		return
	case errors.Is(err, filelock.ErrLimit):
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too_many_file_locks", "message": srvtext.Text(langOf(r), "server.file_lock.too_many", nil)})
		return
	case errors.Is(err, filelock.ErrPathTooLong):
		lockBadRequest(w, err.Error())
		return
	case err != nil:
		h.unavailable(w, err)
		return
	}
	out := map[string]any{
		"token":         token,
		"lease_seconds": int(filelock.Lease / time.Second),
		"renew_seconds": int(filelock.RenewEvery / time.Second),
		"expires_at":    time.UnixMilli(l.LeaseMs).UTC().Format(time.RFC3339),
	}
	if h.ReleaseSeconds > 0 {
		out["release_seconds"] = h.ReleaseSeconds
	}
	writeJSON(w, http.StatusOK, out)
}

// whatIsThere answers what a lock on rel asks of its taker - to change the
// file, or to make it where there is none yet - and whether it is a folder.
func (h *FileLocks) whatIsThere(ctx context.Context, st *model.Storage, rel string) (perm.Perm, bool) {
	if n, err := h.M.Store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, normalizeDBPath(rel))); err == nil && n != nil {
		return perm.FilesModify, n.Type == model.NodeTypeDirectory
	}
	if h.M.StorageResolver == nil {
		return perm.FilesModify, false
	}
	drv, err := h.M.StorageResolver(st.ID)
	if err != nil || drv == nil {
		return perm.FilesModify, false
	}
	obj, err := drv.Stat(ctx, rel)
	if storage.Absent(err) {
		return perm.FilesCreate, false
	}
	return perm.FilesModify, err == nil && obj.Kind == storage.KindDirectory
}

// Renew is POST /api/files/locks/renew: {locks: [{token, expires_at} |
// {token, lost, by?, message}]}, one entry per token sent. A holder who may
// no longer change the file loses the lock here.
func (h *FileLocks) Renew(w http.ResponseWriter, r *http.Request) {
	if !h.on(w) {
		return
	}
	req, ok := h.body(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	u := auth.UserFrom(ctx)
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	mine, err := h.Locks.MineOf(ctx, u.ID, req.Tokens)
	if err != nil {
		h.unavailable(w, err)
		return
	}
	rights, may := editRights{}, map[string]bool{}
	var goOn []*model.FileLock
	for token, l := range mine {
		if may[token], err = h.mayStillEdit(ctx, u, l, rights); err != nil {
			h.unavailable(w, err)
			return
		}
		if may[token] {
			goOn = append(goOn, l)
		}
	}
	renewed, err := h.Locks.RenewSoon(ctx, goOn)
	if err != nil {
		h.unavailable(w, err)
		return
	}
	now := time.Now()
	out := make([]map[string]any, 0, len(req.Tokens))
	for _, token := range req.Tokens {
		l := mine[token]
		if l != nil && renewed[l.ID] {
			out = append(out, map[string]any{"token": token, "expires_at": now.Add(filelock.Lease).UTC().Format(time.RFC3339)})
			continue
		}
		if l != nil && may[token] && filelock.Live(l, now) {
			// Ended since it was read: the row says how.
			if l, err = h.Locks.Mine(ctx, u.ID, token); err != nil {
				h.unavailable(w, err)
				return
			}
		}
		reason, by := filelock.ReasonDenied, ""
		if l != nil && !may[token] {
			// Not said by whom, nor who has the file now: they may not know.
			if _, err := h.Locks.End(ctx, now, l, reason, ""); err != nil {
				h.unavailable(w, err)
				return
			}
		} else if reason, by, err = h.Locks.Lost(ctx, now, l); err != nil {
			h.unavailable(w, err)
			return
		}
		lost := map[string]any{"token": token, "lost": reason}
		key := "server.file_lock.lost." + reason
		if by != "" {
			lost["by"] = by
			key += "_by"
		}
		lost["message"] = srvtext.Text(langOf(r), key, srvtext.Vars{"name": by})
		out = append(out, lost)
	}
	writeJSON(w, http.StatusOK, map[string]any{"locks": out})
}

// editRights is what one renewal has asked about its storages, by id: st nil
// for one the caller cannot reach (any more).
type editRights map[int64]struct {
	st  *model.Storage
	set *acl.Set
}

// mayStillEdit asks for a lock's file what taking the lock asked.
func (h *FileLocks) mayStillEdit(ctx context.Context, u *model.User, l *model.FileLock, rights editRights) (bool, error) {
	at, asked := rights[l.StorageID]
	if !asked {
		if scopeOf(ctx).CanAccessStorage(l.StorageID) {
			st, err := h.M.Store.GetStorage(ctx, l.StorageID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return false, err
			}
			if err == nil && st != nil && st.Enabled && !st.ReadOnly {
				at.st = st
			}
		}
		if at.st != nil && h.M.ACL != nil {
			var err error
			if at.set, err = h.M.ACL.LoadSet(ctx, u, at.st); err != nil {
				return false, err
			}
		}
		rights[l.StorageID] = at
	}
	if at.st == nil || !rootAllowsIn(ctx, at.st, l.Rel) {
		return false, nil
	}
	return h.M.ACL == nil || at.set.Can(l.Rel, perm.FilesModify) || at.set.Can(l.Rel, perm.FilesCreate), nil
}

// Release is POST /api/files/locks/release. A token that names nothing is no
// error: the lock is gone, which is what was asked for.
func (h *FileLocks) Release(w http.ResponseWriter, r *http.Request) {
	if !h.on(w) {
		return
	}
	req, ok := h.body(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	u := auth.UserFrom(ctx)
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	for _, token := range req.Tokens {
		l, err := h.Locks.Mine(ctx, u.ID, token)
		if err == nil && l != nil {
			err = h.Locks.Release(ctx, l)
		}
		if err != nil {
			h.unavailable(w, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// Get is GET /api/files/locks?path=: the lock on a file (or a folder's above
// it), and for a folder the locks on what is in it, as far as the caller may
// see that.
func (h *FileLocks) Get(w http.ResponseWriter, r *http.Request) {
	if !h.on(w) {
		return
	}
	st, rel, set, ok := h.at(w, r, r.URL.Query().Get("path"))
	if !ok {
		return
	}
	ctx, now := r.Context(), time.Now()
	u := auth.UserFrom(ctx)
	at := filelock.At(st.ID, rel)
	on, err := h.Locks.On(ctx, now, at)
	if err != nil {
		h.unavailable(w, err)
		return
	}
	// Only for a folder: it reads every lock of the storage, and a mount asks
	// about a file before each delete and rename.
	var under []*model.FileLock
	if _, isDir := h.whatIsThere(ctx, st, rel); isDir || rel == "" {
		under, err = h.Locks.Under(ctx, now, at)
	}
	if err != nil {
		h.unavailable(w, err)
		return
	}
	body := map[string]any{"lock": nil}
	if on != nil && mayRead(h.M.ACL, set, rel) {
		v := lockSeen(on, u)
		v["message"] = lockSentence(r, on, u)
		v["may_break"] = h.mayBreak(ctx, u, st, rel, on)
		body["lock"] = v
	}
	inside := []map[string]any{}
	for _, l := range under {
		if l.Rel == at.Rel || len(inside) == maxLocksInside || !mayRead(h.M.ACL, set, l.Rel) {
			continue
		}
		v := lockSeen(l, u)
		v["path"] = joinAdapterPath(st.Name, l.Rel)
		inside = append(inside, v)
	}
	body["inside"] = inside
	writeJSON(w, http.StatusOK, body)
}

// mayBreak: who may end a lock that is met at rel. Its holder - also from
// another computer; an administrator of the tenant; the owner of what is
// locked; and, for a lock on something in the folder rel, the folder's owner.
// ⚠ Not the owner of one file under a lock that covers a whole folder: they
// would end it for every other file as well.
func (h *FileLocks) mayBreak(ctx context.Context, u *model.User, st *model.Storage, rel string, l *model.FileLock) bool {
	if u == nil {
		return false
	}
	if u.IsAdmin() || l.HolderUserID == u.ID || h.M.owns(ctx, st.ID, l.Rel, u) {
		return true
	}
	return model.PathBelow(l.Rel, rel) && h.M.owns(ctx, st.ID, rel, u)
}

// Break is POST /api/files/locks/break: ends the lock on path and, for a
// folder, those on what is in it. It answers how many it ended and how many
// are not the caller's to end; 403 when that is all of them.
func (h *FileLocks) Break(w http.ResponseWriter, r *http.Request) {
	if !h.on(w) {
		return
	}
	req, ok := h.body(w, r)
	if !ok {
		return
	}
	st, rel, set, ok := h.at(w, r, req.Path)
	if !ok {
		return
	}
	ctx, now := r.Context(), time.Now()
	u := auth.UserFrom(ctx)
	at := filelock.At(st.ID, rel)
	locks, err := h.Locks.Under(ctx, now, at)
	if err != nil {
		h.unavailable(w, err)
		return
	}
	on, err := h.Locks.On(ctx, now, at)
	if err != nil {
		h.unavailable(w, err)
		return
	}
	if on != nil && on.Rel != at.Rel {
		locks = append(locks, on)
	}
	broken, refused := 0, 0
	for _, l := range locks {
		if !mayRead(h.M.ACL, set, l.Rel) {
			continue // not even counted: they may not know of it
		}
		if !h.mayBreak(ctx, u, st, rel, l) {
			refused++
			continue
		}
		ended, err := h.Locks.End(ctx, now, l, filelock.ReasonBroken, filelock.NameOf(u))
		if err != nil {
			h.unavailable(w, err)
			return
		}
		if !ended {
			continue
		}
		broken++
		e := &model.AuditEntry{
			UserID: userIDOf(u), Action: "file.lock_break", TargetType: "file", TargetID: joinAdapterPath(st.Name, l.Rel), IP: clientIP(r),
			Metadata: map[string]any{"holder": l.HolderName, "holder_user_id": l.HolderUserID, "client": l.Client},
		}
		if err := h.M.Store.InsertAuditEntry(ctx, e); err != nil {
			slog.Warn("file locks: audit", slog.String("err", err.Error()))
		}
	}
	if broken == 0 && refused > 0 {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "permission_denied", "message": srvtext.Text(langOf(r), "server.file_lock.break_denied", nil),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"broken": broken, "refused": refused})
}

// ── listings ────────────────────────────────────────────────────────────

// editingOf answers, by path, the `editing` mark of the rows of a listing
// that somebody has open for editing. A lock table that cannot be read marks
// nothing: a listing is never lost to it.
//
// ⚠ Only what the caller may read is marked. A listing also has the folders
// on the way to something they were given, and who is at work there is not
// theirs to know.
func editingOf(ctx context.Context, locks *filelock.Service, storageID int64, rels []string, resolver *acl.Resolver, set *acl.Set) map[string]map[string]any {
	if locks == nil || storageID <= 0 || len(rels) == 0 {
		return nil
	}
	on, err := locks.OnMany(ctx, time.Now(), storageID, rels)
	if err != nil {
		slog.Debug("file locks: listing", slog.String("err", err.Error()))
		return nil
	}
	out := make(map[string]map[string]any, len(on))
	for rel, l := range on {
		if !mayRead(resolver, set, rel) {
			continue
		}
		out[rel] = lockSeen(l, auth.UserFrom(ctx))
	}
	return out
}

// mayRead reports whether the caller may open what is at rel, and not only
// pass through it. Without a resolver (tests) everybody may.
func mayRead(resolver *acl.Resolver, set *acl.Set, rel string) bool {
	return resolver == nil || set.Effective(rel) >= acl.LevelViewer
}

// annotateEditing stamps `editing` onto the rows of a folder listing or a
// search, which name their file by an adapter-qualified `path`.
func annotateEditing(ctx context.Context, locks *filelock.Service, storageID int64, entries []map[string]any, resolver *acl.Resolver, set *acl.Set) {
	rels := make([]string, len(entries))
	for i, e := range entries {
		p, _ := e["path"].(string)
		_, rel := splitAdapterPath(p)
		rels[i] = strings.Trim(rel, "/")
	}
	on := editingOf(ctx, locks, storageID, rels, resolver, set)
	for i, e := range entries {
		if v, ok := on[rels[i]]; ok {
			e["editing"] = v
		}
	}
}
