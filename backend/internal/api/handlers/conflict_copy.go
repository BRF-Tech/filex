package handlers

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/filelock"
	"github.com/brf-tech/filex/backend/internal/filesync"
	"github.com/brf-tech/filex/backend/internal/localname"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/officesave"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

// POST /api/files/conflict-copy {path, copy, theirs}
//
// A client that saves files itself (`filex mount`, a folder sync, Files
// On-Demand) met somebody else's save of
// the document path and kept both: one under the name, the other beside it as
// `plan (conflict 2026-12-20 15.04).docx`. It tells its own person. This tells
// the other one, who saved first and has no window open that could.
//
// theirs says which of the two is the other person's: "name" when theirs kept
// the document's name, "copy" when theirs is the copy.
//
// ⚠ The caller names no recipient and hears nothing about one: who saved the
// document is the server's own record (activity.LastWriter), and the answer is
// 204 whether somebody was told or not. And it is no way to write into
// somebody's bell: the copy has to be there, called what such a copy is
// called, made by the caller a moment ago, it is told once, and one person hears
// of one document once a minute at the most, and of five documents.

// conflictCopyFresh is how long after it was made a copy may be told about.
const conflictCopyFresh = 10 * time.Minute

// conflictTellEvery is how often one person hears of one document.
const conflictTellEvery = time.Minute

// conflictTellMost is how many documents one person hears of in a minute. A
// folder sync that lost its history can keep hundreds twice in one pass; the
// copies are in the folders, and the rest is not said.
const conflictTellMost = 5

// ConflictCopy serves POST /api/files/conflict-copy.
type ConflictCopy struct {
	M           *Manager
	MultiTenant bool

	mu   sync.Mutex
	told map[string]time.Time  // what was told, and until when it is not again
	sent map[int64][]time.Time // to whom, and when
}

// isConflictCopy reports whether name is exactly what the mount and Files
// On-Demand (localname.Conflict) or a folder sync call a second version of the
// document doc.
func isConflictCopy(doc, name string) bool {
	return localname.IsConflict(doc, name) || filesync.IsServerCopy(doc, name)
}

func (h *ConflictCopy) Tell(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	raw, ok := confinedBody(w, r, 1<<16)
	if !ok {
		return
	}
	var req struct {
		Path   string `json:"path"`
		Copy   string `json:"copy"`
		Theirs string `json:"theirs"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		lockBadRequest(w, "bad json")
		return
	}
	if req.Theirs != "name" && req.Theirs != "copy" {
		lockBadRequest(w, "theirs must be name or copy")
		return
	}
	st, rel, ok := h.M.placeOf(w, r, req.Path, func(detail string) { lockBadRequest(w, detail) })
	if !ok {
		return
	}
	doc := path.Base(rel)
	if rel == "" || strings.Contains(req.Copy, "/") || !isConflictCopy(doc, req.Copy) {
		lockBadRequest(w, "copy must be the name of a conflict copy of path")
		return
	}
	copied := strings.TrimPrefix(path.Join(path.Dir(rel), req.Copy), "./")
	u := auth.UserFrom(ctx)
	if h.M.ACL != nil {
		set, err := h.M.ACL.LoadSet(ctx, u, st)
		if err != nil || set == nil || !set.CanSee(copied) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
			return
		}
		if !requireCan(w, r, set, copied, perm.FilesCreate, "insufficient permission") {
			return
		}
	}
	n, err := h.M.Store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, normalizeDBPath(copied)))
	if err != nil || n == nil || n.Type != model.NodeTypeFile || n.OwnerID == nil || *n.OwnerID != u.ID ||
		time.Since(n.CreatedAt) > conflictCopyFresh {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	if h.first(fmt.Sprint("copy ", n.ID), conflictCopyFresh) {
		h.tell(r, st, rel, copied, n, u, req.Theirs == "name")
	}
	w.WriteHeader(http.StatusNoContent)
}

// first reports whether what has not been told within the last while.
func (h *ConflictCopy) first(what string, while time.Duration) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	for k, until := range h.told {
		if !now.Before(until) {
			delete(h.told, k)
		}
	}
	if _, done := h.told[what]; done {
		return false
	}
	if h.told == nil {
		h.told = map[string]time.Time{}
	}
	h.told[what] = now.Add(while)
	return true
}

// mayHear reports whether uid has not heard of conflictTellMost documents
// within the last minute, and counts this one.
func (h *ConflictCopy) mayHear(uid int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	for id, at := range h.sent {
		if at = slices.DeleteFunc(at, func(t time.Time) bool { return now.Sub(t) >= time.Minute }); len(at) == 0 {
			delete(h.sent, id)
		} else {
			h.sent[id] = at
		}
	}
	if len(h.sent[uid]) >= conflictTellMost {
		return false
	}
	if h.sent == nil {
		h.sent = map[int64][]time.Time{}
	}
	h.sent[uid] = append(h.sent[uid], now)
	return true
}

func (h *ConflictCopy) tell(r *http.Request, st *model.Storage, rel, copied string, n *model.Node, by *model.User, keptName bool) {
	ctx := r.Context()
	size := n.Size
	if keptName {
		now, err := h.M.Store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, normalizeDBPath(rel)))
		if err != nil || now == nil {
			return
		}
		size = now.Size
	}
	uid, err := activity.LastWriter(ctx, st.ID, rel, size)
	if err != nil {
		slog.Warn("conflict copy: who saved the document", slog.String("err", err.Error()))
		return
	}
	// The same person at two computers has been told at this one.
	if uid <= 0 || uid == by.ID {
		return
	}
	// ⚠ They may have lost the folder since: then it is not theirs to know.
	to, err := h.M.Store.GetUser(ctx, uid)
	if err != nil || to == nil || !to.Enabled {
		return
	}
	if h.MultiTenant && !auth.ScopeForUser(ctx, h.M.Store, to).CanAccessStorage(st.ID) {
		return
	}
	if h.M.ACL != nil {
		set, err := h.M.ACL.LoadSet(ctx, to, st)
		if err != nil || set == nil || !mayRead(h.M.ACL, set, rel) || !mayRead(h.M.ACL, set, copied) {
			return
		}
	}
	if !h.first(fmt.Sprintf("%d %d %s", uid, st.ID, rel), conflictTellEvery) || !h.mayHear(uid) {
		return
	}
	body := "server.conflict_copy.body_copy"
	if keptName {
		body = "server.conflict_copy.body_name"
	}
	meta, title, text := officesave.NoticeMeta("server.conflict_copy.title", body, srvtext.Vars{
		"name": path.Base(rel), "saved": path.Base(copied), "who": filelock.NameOf(by),
	})
	meta["conflict_of"] = rel
	emitFileEvent(ctx, notify.Event{
		Event: notify.EventFileUploaded,
		Title: title, Body: text, Meta: meta,
		Node:   &notify.NodeRef{StorageID: st.ID, Path: n.Path, Name: n.Name, Size: n.Size},
		Target: notify.FileTarget(n.Path),
		UserID: &uid,
		// The copy itself was announced to the webhooks when it was written.
		NoWebhook: true,
	})
}
