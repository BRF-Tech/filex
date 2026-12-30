// Package handlers — coedit_rekey.go
//
// What the page that changes an encrypted folder's key asks of the editing
// sessions of its files (#630; the order of it all: internal/coedit rekey.go).
//
//	GET  /api/files/coedit/rekey?path=              → {sessions}
//	POST /api/files/coedit/rekey/ask    {path}      → {sessions, until_ms}
//	POST /api/files/coedit/rekey/close  {path}      → {sessions}   those that wait for their key
//	POST /api/files/coedit/rekey/{sid}/reseal {was, sealed, file?, saved_to?} → {resealed: true}
//	POST /api/files/coedit/rekey/end    {path}      → {ended: true}
//
// For whoever may change the folder's files, as the change of its key is. The
// server hands out and takes in sealed keys only: they are of use to nobody
// without the folder key.
package handlers

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/coedit"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/model"
)

// rekeyFolder resolves the encrypted folder a request names; on failure the
// answer is written.
func (h *CoEdit) rekeyFolder(w http.ResponseWriter, r *http.Request, target string) (*model.Storage, string, bool) {
	if !h.on(w, r) {
		return nil, "", false
	}
	st, rel, ok := h.file(w, r, keptPath(target))
	if !ok || !h.mayChange(w, r, st, rel) {
		return nil, "", false
	}
	lk, _ := h.Apps.Store.(e2e.NodeByPathLookup)
	if _, encrypted := e2e.FindRoot(r.Context(), lk, st.ID, "/"+strings.Trim(rel, "/")); !encrypted {
		writeError(w, r, http.StatusUnprocessableEntity, "coedit_not_encrypted", nil)
		return nil, "", false
	}
	return st, rel, true
}

// rekeySessions are the sessions of the folder's files whose key the folder
// key seals.
func (h *CoEdit) rekeySessions(ctx context.Context, st *model.Storage, rel string) ([]*model.CoEditSession, error) {
	all, err := h.Relay.UnderFolder(ctx, st.ID, rel)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, s := range all {
		if s.KeyMode == coedit.KeyFolder {
			out = append(out, s)
		}
	}
	return out, nil
}

func rekeyWire(st *model.Storage, all []*model.CoEditSession) []map[string]any {
	out := make([]map[string]any, 0, len(all))
	for _, s := range all {
		v := map[string]any{
			"session": s.SID, "doc": s.Scope(), "path": joinAdapterPath(st.Name, s.Path), "app": s.App,
			"members": s.Members, "unsaved": coedit.Unsaved(s), "sealed_key": s.SealedKey,
		}
		if s.SavedTo != "" {
			v["saved_to"] = joinAdapterPath(st.Name, s.SavedTo)
		}
		out = append(out, v)
	}
	return out
}

// rekeyEach is a rekey request over every session of the folder.
func (h *CoEdit) rekeyEach(w http.ResponseWriter, r *http.Request, do func(ctx context.Context, s *model.CoEditSession) error) (*model.Storage, string, bool) {
	var body struct {
		Path string `json:"path"`
	}
	if !readCoEditBody(w, r, 16<<10, &body) {
		return nil, "", false
	}
	st, rel, ok := h.rekeyFolder(w, r, body.Path)
	if !ok {
		return nil, "", false
	}
	all, err := h.rekeySessions(r.Context(), st, rel)
	for _, s := range all {
		if err != nil {
			break
		}
		if err = do(r.Context(), s); errors.Is(err, coedit.ErrNoSession) {
			err = nil
		}
	}
	if err != nil {
		writeCoEditError(w, r, err)
		return nil, "", false
	}
	return st, rel, true
}

func (h *CoEdit) answerRekey(w http.ResponseWriter, r *http.Request, st *model.Storage, rel string, extra map[string]any) {
	all, err := h.rekeySessions(r.Context(), st, rel)
	if err != nil {
		writeInternal(w, r, "answerRekey", err)
		return
	}
	out := map[string]any{"sessions": rekeyWire(st, all)}
	for k, v := range extra {
		out[k] = v
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// RekeyState lists the sessions a key change concerns.
func (h *CoEdit) RekeyState(w http.ResponseWriter, r *http.Request) {
	if st, rel, ok := h.rekeyFolder(w, r, r.URL.Query().Get("path")); ok {
		h.answerRekey(w, r, st, rel, nil)
	}
}

// RekeyAsk asks the members to save; nobody joins from now until until_ms.
func (h *CoEdit) RekeyAsk(w http.ResponseWriter, r *http.Request) {
	until := time.Now().Add(coedit.RekeyAsk)
	st, rel, ok := h.rekeyEach(w, r, func(ctx context.Context, s *model.CoEditSession) error {
		return h.Relay.AskToSave(ctx, s.SID, until)
	})
	if ok {
		h.answerRekey(w, r, st, rel, map[string]any{"until_ms": until.UnixMilli()})
	}
}

// RekeyClose takes the members out. What it answers holds unsaved work and
// waits for its key.
func (h *CoEdit) RekeyClose(w http.ResponseWriter, r *http.Request) {
	st, rel, ok := h.rekeyEach(w, r, func(ctx context.Context, s *model.CoEditSession) error {
		_, err := h.Relay.CloseForRekey(ctx, s.SID)
		return err
	})
	if ok {
		h.answerRekey(w, r, st, rel, nil)
	}
}

// RekeyEnd lets people join again.
func (h *CoEdit) RekeyEnd(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.rekeyEach(w, r, func(ctx context.Context, s *model.CoEditSession) error {
		return h.Relay.EndRekey(ctx, s.SID)
	}); ok {
		writeJSON(w, http.StatusOK, map[string]bool{"ended": true})
	}
}

// rewrittenHeader is a file whose header the page wrote again, before and
// after, each as `<size>:<last_modified ms>` (the listing's, a save's
// `expect`).
type rewrittenHeader struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// RekeyReseal puts a session's key back, sealed with the new folder key.
// `file` (and `saved_to`, for the file beside it the saves go to) says that
// the page rewrote the header of the session's file meanwhile, and nothing
// else: without it the session would take the file for one changed outside.
func (h *CoEdit) RekeyReseal(w http.ResponseWriter, r *http.Request) {
	if !h.on(w, r) {
		return
	}
	var body struct {
		Was     string           `json:"was"`
		Sealed  string           `json:"sealed"`
		File    *rewrittenHeader `json:"file"`
		SavedTo *rewrittenHeader `json:"saved_to"`
	}
	if !readCoEditBody(w, r, 32<<10, &body) {
		return
	}
	sid := chi.URLParam(r, "sid")
	if !coedit.ValidSID(sid) {
		writeCoEditError(w, r, coedit.ErrNoSession)
		return
	}
	s, err := h.Relay.Session(r.Context(), sid)
	if err != nil {
		writeCoEditError(w, r, err)
		return
	}
	// A session of a file the caller cannot reach reads like none.
	if !ownsStorageQuiet(r, s.StorageID) || !rootAllows(r.Context(), h.Apps.Store, s.StorageID, s.Path) {
		writeCoEditError(w, r, coedit.ErrNoSession)
		return
	}
	st, ok := h.storage(w, r, s.StorageID, s.Path)
	if !ok || !h.mayChange(w, r, st, s.Path) {
		return
	}
	q := coedit.Reseal{Was: body.Was, Sealed: body.Sealed, File: h.rewritten(r.Context(), st.ID, s.Path, body.File)}
	if s.SavedTo != "" {
		q.SavedTo = h.rewritten(r.Context(), st.ID, s.SavedTo, body.SavedTo)
	}
	if err := h.Relay.Reseal(r.Context(), sid, q); err != nil {
		writeCoEditError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"resealed": true})
}

// rewritten reads the file at rel for a reseal: To stays empty, which refuses
// it, when the file is not the one the page wrote.
func (h *CoEdit) rewritten(ctx context.Context, storageID int64, rel string, f *rewrittenHeader) *coedit.Rewritten {
	if f == nil {
		return nil
	}
	out := &coedit.Rewritten{From: func(sig string) bool {
		size, ms, _, ok := parseCoEditSig(sig)
		return ok && f.From == strconv.FormatInt(size, 10)+":"+strconv.FormatInt(ms, 10)
	}}
	drv, err := h.Apps.StorageResolver(storageID)
	if err != nil {
		return out
	}
	if obj, err := drv.Stat(ctx, rel); err == nil && expectOf(obj.Size, obj.Mtime) == f.To {
		out.To = coeditSig(&obj)
	}
	return out
}
