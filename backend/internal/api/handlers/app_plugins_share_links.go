// Package handlers — app_plugins_share_links.go
//
// An app's "Run on share links" (filex 0.63, wasmplugin/share_view.go): the
// administrator's switch that lets the app's viewer open a shared file on
// /s/<token> for a visitor nobody signed in. Off by default, never set by the
// manifest.
//
//	GET /api/admin/app-plugins/{id}/share-links  → {enabled, viewers}
//	PUT /api/admin/app-plugins/{id}/share-links  {enabled} → the same
package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/wasmplugin"
)

// GetShareLinks answers an app's "Run on share links".
func (h *AppPluginsAdmin) GetShareLinks(w http.ResponseWriter, r *http.Request) {
	if !h.gate(w, r) {
		return
	}
	p, ok := h.plugin(w, r)
	if !ok {
		return
	}
	ans, err := h.Registry.ShareLinks(r.Context(), p.Row.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ans)
}

// PutShareLinks turns it on or off: who may see what an app shows, so a
// signed-in administrator's, and an audit row with the before and after.
// An app with no viewer that could run on a link is refused with 409
// `no_share_viewer`.
func (h *AppPluginsAdmin) PutShareLinks(w http.ResponseWriter, r *http.Request) {
	if !h.gate(w, r) || !requireSession(w, r, "letting an app run on share links") {
		return
	}
	p, ok := h.plugin(w, r)
	if !ok {
		return
	}
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&req); err != nil || req.Enabled == nil {
		writeError(w, r, http.StatusBadRequest, "bad_json", nil)
		return
	}
	before, _ := h.Registry.ShareLinks(r.Context(), p.Row.ID)
	ans, err := h.Registry.PutShareLinks(r.Context(), p.Row.ID, *req.Enabled)
	if err != nil {
		var ie *wasmplugin.InstallError
		if errors.As(err, &ie) && ie.Code == wasmplugin.ErrCodeNoShareViewer {
			writeError(w, r, http.StatusConflict, ie.Code, nil, "detail", ie.Message)
			return
		}
		h.fail(w, r, err)
		return
	}
	auth.SetAuditTarget(r.Context(), strconv.FormatInt(p.Row.ID, 10), p.Row.Name)
	if before != nil {
		auth.AddAuditDetail(r.Context(), "before", before.Enabled)
	}
	auth.AddAuditDetail(r.Context(), "after", ans.Enabled)
	writeJSON(w, http.StatusOK, ans)
}
