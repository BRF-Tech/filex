package handlers

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/folderlook"
	"github.com/brf-tech/filex/backend/internal/model"
)

// ── Folder appearance (filex 0.66, GitHub #157) ─────────────────────────
//
// docs/thumbnails.md "Folder appearance". Two halves live here:
//
//   - the READ on every listing (annotateFolderLooks): `look` on the folder
//     rows, the team's appearance and the reader's own, chosen in one query
//     (folderlook.Pick);
//   - the PICTURES (FolderLooks.Emblem / .Icon): an emblem or an uploaded SVG,
//     served same-origin and content-addressed, with headers that make the
//     file a picture and never a document.
//
// filex has no write route of its own: an app holding `folders:look` writes
// (wasmplugin folder_look_set).

// annotateFolderLooks puts `look` on the folder rows that have one for the
// caller. One query for the whole listing, whatever its size (500 a batch).
func annotateFolderLooks(ctx context.Context, store db.Store, files []map[string]any) {
	ids := make([]int64, 0, len(files))
	for _, e := range files {
		if e["type"] != "dir" {
			continue
		}
		if id, ok := e["id"].(int64); ok && id > 0 {
			ids = append(ids, id)
		}
	}
	looks := folderLooksFor(ctx, store, ids)
	if len(looks) == 0 {
		return
	}
	for _, e := range files {
		if e["type"] != "dir" {
			continue
		}
		if id, ok := e["id"].(int64); ok {
			if l, ok := looks[id]; ok {
				e["look"] = l
			}
		}
	}
}

// folderLooksFor answers the appearance each of ids is drawn with for the
// caller: their own over the team's (folderlook.Pick). Tenants follow the
// team-tag rule (tags.go teamTenantFor): a confined caller reads its own
// tenant's rows and tenant 0's, and only those leave the database; anyone
// else reads the storage's tenant's, else 0's. An error answers "none": an
// appearance is decoration, never a reason for a listing to fail.
func folderLooksFor(ctx context.Context, store db.Store, ids []int64) map[int64]model.FolderLook {
	if store == nil || len(ids) == 0 {
		return nil
	}
	var owner int64
	if u := auth.UserFrom(ctx); u != nil {
		owner = u.ID
	}
	var tenants []int64
	scope, confined := confinedScope(ctx)
	if confined {
		tenants = []int64{scope.ProviderID, 0}
	}
	rows, err := store.FolderLooksOf(ctx, ids, owner, tenants)
	if err != nil || len(rows) == 0 {
		return nil
	}
	storageTenant := map[int64]int64{}
	pref := func(storageID int64) int64 {
		if confined {
			return scope.ProviderID
		}
		if t, ok := storageTenant[storageID]; ok {
			return t
		}
		var t int64
		if id, ok, err := store.GetProviderIDForStorage(ctx, storageID); err == nil && ok {
			t = id
		}
		storageTenant[storageID] = t
		return t
	}
	return folderlook.Pick(rows, owner, pref)
}

// FolderLooks serves the pictures an appearance names.
type FolderLooks struct {
	Store db.Store
}

// NewFolderLooks builds the picture endpoints.
func NewFolderLooks(store db.Store) *FolderLooks { return &FolderLooks{Store: store} }

// lookPictureHeaders make the response a picture and nothing else: an SVG
// opened by itself (a new tab, a link) is a DOCUMENT in the address's origin,
// and these keep it inert there too - no script, no plugin, no form, no
// navigation (`sandbox`), nothing fetched (`default-src 'none'`), its type
// not guessed (`nosniff`). The explorer never opens it that way: it paints it
// as a CSS mask.
func lookPictureHeaders(w http.ResponseWriter, cache string) {
	h := w.Header()
	h.Set("Content-Type", "image/svg+xml")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	h.Set("Content-Disposition", "inline")
	h.Set("Cache-Control", cache)
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
}

// Emblem serves one of filex's emblems: GET /api/folder-looks/emblems/{name}.svg.
// A folder's address carries the emblem's version (folderlook.IconURL,
// `?v=`), and that one is cached for a year; the picker asks by name alone
// (packages/core lib/folderLook emblemUrl) and is answered with a short cache,
// so an emblem redrawn in a later release is not stuck in a browser for good.
func (h *FolderLooks) Emblem(w http.ResponseWriter, r *http.Request) {
	name, ok := strings.CutSuffix(chi.URLParam(r, "file"), ".svg")
	if !ok {
		http.NotFound(w, r)
		return
	}
	svg, ok := folderlook.EmblemSVG(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	cache := "private, max-age=3600"
	if v := r.URL.Query().Get("v"); v != "" && v == folderlook.EmblemVersion(name) {
		cache = "private, max-age=31536000, immutable"
	}
	lookPictureHeaders(w, cache)
	_, _ = w.Write(svg)
}

// Icon serves an uploaded icon: GET /api/folder-looks/icons/{tenant}/{sha256}.svg.
//
// The address is the content's sha256, so it is a picture that never changes
// (cached for a year) and that nobody finds without having been shown it.
// It is bound to its tenant: a caller confined to a tenant is served only
// its own tenant's pictures and tenant 0's, whatever sha it names; the answer
// for any other is the same 404 as for a picture that does not exist.
func (h *FolderLooks) Icon(w http.ResponseWriter, r *http.Request) {
	if auth.UserFrom(r.Context()) == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	tenant, err := strconv.ParseInt(chi.URLParam(r, "tenant"), 10, 64)
	sha, ok := strings.CutSuffix(chi.URLParam(r, "file"), ".svg")
	if err != nil || tenant < 0 || !ok {
		http.NotFound(w, r)
		return
	}
	if kind, _, valid := folderlook.ParseIcon(folderlook.SVGPrefix + sha); !valid || kind != folderlook.IconSVG {
		http.NotFound(w, r)
		return
	}
	if scope, confined := confinedScope(r.Context()); confined && tenant != scope.ProviderID && tenant != 0 {
		http.NotFound(w, r)
		return
	}
	svg, found, err := h.Store.FolderLookIcon(r.Context(), tenant, sha)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	lookPictureHeaders(w, "private, max-age=31536000, immutable")
	_, _ = w.Write(svg)
}
