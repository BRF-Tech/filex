package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
)

// "Show recent files" (GitHub #227): whether Home and the side menu show the files
// the person opened last.
//
//	PUT /api/me/recent   (auth) ← {"hidden": true|false} → {"hidden": …}
//
// One answer per ACCOUNT, like the "open with" choices and for the same reason
// (openwith.go): the browser, the desktop app and every embed read it. It is a
// key of the account row, GET /api/me/prefs puts it into every surface's
// document (`hideRecent`: "on", or absent) and PUT /api/me/prefs drops it.
//
// ⚠ What is shown, nothing else: filex remembers what was opened as before, and
// GET /api/files/manager/recent answers as before.

// hideRecentKey is the setting's key, in the account row and in the surface
// document a client reads.
const hideRecentKey = "hideRecent"

// RecentPref serves the setting.
type RecentPref struct {
	Store db.Store
}

// NewRecentPref constructs the handler.
func NewRecentPref(store db.Store) *RecentPref { return &RecentPref{Store: store} }

// loadHideRecent reads the setting from the account row.
func loadHideRecent(ctx context.Context, store db.Store, userID int64) (bool, error) {
	top, err := accountDoc(ctx, store, userID)
	if err != nil {
		return false, err
	}
	var v string
	_ = json.Unmarshal(top[hideRecentKey], &v)
	return v == "on", nil
}

// Put keeps the setting, and the account row's other keys with it.
func (h *RecentPref) Put(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	var body struct {
		Hidden *bool `json:"hidden"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&body); err != nil || body.Hidden == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	top, err := accountDoc(r.Context(), h.Store, u.ID)
	if err != nil {
		writeInternal(w, r, "Put", err)
		return
	}
	if *body.Hidden {
		top[hideRecentKey] = json.RawMessage(`"on"`)
	} else {
		delete(top, hideRecentKey)
	}
	out, _ := json.Marshal(top)
	if err := h.Store.SetUserPrefs(r.Context(), u.ID, SurfaceAccount, string(out)); err != nil {
		writeInternal(w, r, "Put", err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, map[string]bool{"hidden": *body.Hidden})
}

// withHideRecent is a surface document as a client reads it: with the
// account's answer, whatever the document itself says.
func withHideRecent(doc string, hidden bool) string {
	var top map[string]json.RawMessage
	if json.Unmarshal([]byte(doc), &top) != nil || top == nil {
		top = map[string]json.RawMessage{}
	}
	if _, had := top[hideRecentKey]; !had && !hidden {
		return doc
	}
	delete(top, hideRecentKey)
	if hidden {
		top[hideRecentKey] = json.RawMessage(`"on"`)
	}
	out, _ := json.Marshal(top)
	return string(out)
}
