// Package handlers — public_app.go
//
// An app's viewer on a share link (/s/<token>, filex 0.63): the share page
// opens the shared file in a viewer the administrator let run on links
// (wasmplugin/share_view.go says what such a viewer may do). Three doors,
// every one behind the link's own gates - the expiry, the creator who may
// still hand the file out, the PIN, a folder link's member rule - asked at
// every request:
//
//	GET  /api/public/s/{token}/viewers                     which viewers may open what
//	GET  /api/public/s/{token}/app/{plugin}/{view}/read    the file's bytes (file.read)
//	POST /api/public/s/{token}/app/{plugin}/{view}/call    the viewer's module (ui_call)
//
// ⚠⚠ They are asked by filex's own share page, never by the app's frame: the
// frame is sandboxed, has no network and no cookie (the WebKit lesson,
// #634), and its bridge reaches these doors only through that page. The PIN
// is the unlock cookie the page holds (shareUnlocked, the one reader of it);
// a stream session's address carries its own token and reads no cookie.
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/assoc"
	"github.com/brf-tech/filex/backend/internal/httpx"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/wasmplugin"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// PublicViewers is GET /api/public/s/{token}/viewers: the viewers that may
// open a file of this link, and the administrator's open rules, which the
// page applies exactly as the explorer does (packages/core lib/appViewer).
type PublicViewers struct {
	Views     []wasmplugin.ViewRow  `json:"views"`
	OpenRules map[string]assoc.Rule `json:"open_rules,omitempty"`
}

// visitRe is a page visit's id: the share page's own random one.
var visitRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

// linkedFile is a file of a share link a viewer was asked about.
type linkedFile struct {
	storageID int64
	// rel is storage-relative (the host's); shown is the file's place in the
	// link (its name, for a one-file link) - what the app is told.
	rel, shown, name, mime string
	size                   int64
}

func (h *PublicAPI) multiTenant() bool { return h.Drop != nil && h.Drop.Tenants.MultiTenant }

// Viewers answers which viewers may open a file of this link. Empty for an
// app's page, for a link before its PIN, and when no app may run on links.
func (h *PublicAPI) Viewers(w http.ResponseWriter, r *http.Request) {
	h.headers(w)
	sh, ok := h.loadShare(w, r, model.DoorRead)
	if !ok {
		return
	}
	if !h.unlocked(r, sh) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "pin_required"})
		return
	}
	out := PublicViewers{Views: []wasmplugin.ViewRow{}}
	if sh.IsApp() || h.Apps == nil || h.Apps.Registry == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	out.Views = h.Apps.Registry.ShareViewers(r.Context(), sh)
	if h.Apps.Assoc != nil && len(out.Views) > 0 {
		if rules := h.Apps.Assoc.Rules(r.Context(), assoc.CapOpen); len(rules) > 0 {
			out.OpenRules = rules
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// linkViewer passes every gate of a viewer's request on a link: the link
// (expiry, creator), its PIN, the app's "Run on share links", the view, the
// file by the link's own rules, a kind the view names, and the
// administrator's open rule for that kind. It has answered when ok is false.
func (h *PublicAPI) linkViewer(w http.ResponseWriter, r *http.Request, rel string) (*model.Share, *wasmplugin.Installed, *wire.View, *linkedFile, bool) {
	sh, ok := h.loadShare(w, r, model.DoorRead)
	if !ok {
		return nil, nil, nil, nil, false
	}
	if !h.unlocked(r, sh) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "pin_required"})
		return nil, nil, nil, nil, false
	}
	// One answer for an app's page, an app that may not run on links, a view
	// that is not one, and a file the link does not serve: a visitor learns
	// nothing about which.
	notFound := func() (*model.Share, *wasmplugin.Installed, *wire.View, *linkedFile, bool) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return nil, nil, nil, nil, false
	}
	if sh.IsApp() || h.Apps == nil || h.Apps.Registry == nil {
		return notFound()
	}
	p, v, err := h.Apps.Registry.ShareView(r.Context(), sh, chi.URLParam(r, "plugin"), chi.URLParam(r, "view"))
	if err != nil {
		return notFound()
	}
	f, ok := h.linkedFile(r.Context(), sh, rel)
	if !ok || !wasmplugin.ShareViewOpens(v, f.name, f.mime) {
		return notFound()
	}
	if !h.Apps.openAllowed(w, r, p, v, f.name) {
		return nil, nil, nil, nil, false
	}
	return sh, p, v, f, true
}

// linkedFile is the file of sh at rel by the link's own rules: a one-file
// link's file (rel is not asked), or a file under a folder link that the
// link serves (LinkMembers, as HandleBrowseFile serves it). Nothing inside
// filex's own trees, nothing the storage cannot answer for.
func (h *PublicAPI) linkedFile(ctx context.Context, sh *model.Share, rel string) (*linkedFile, bool) {
	node, err := h.Store.GetNode(ctx, sh.NodeID)
	if err != nil || node == nil || syspath.Hidden(node.Path) {
		return nil, false
	}
	if node.Type != model.NodeTypeDirectory {
		if linkTargetUnavailable(ctx, h.Store, node.StorageID, node.Path) {
			return nil, false
		}
		return &linkedFile{storageID: node.StorageID, rel: node.Path, shown: node.Name, name: node.Name, mime: node.Mime, size: node.Size}, true
	}
	clean, ok := cleanShareRel(rel)
	if !ok || clean == "" {
		return nil, false
	}
	full := joinShareRel(node.Path, clean)
	if syspath.Hidden(full) || browseSkip(path.Base(clean)) {
		return nil, false
	}
	if !linkMemberServed(LinkMembers(ctx, h.ACL, h.Store, sh, node.StorageID), full) {
		return nil, false
	}
	if linkTargetUnavailable(ctx, h.Store, node.StorageID, full) || h.Apps == nil || h.Apps.StorageResolver == nil {
		return nil, false
	}
	drv, err := h.Apps.StorageResolver(node.StorageID)
	if err != nil {
		return nil, false
	}
	obj, err := drv.Stat(ctx, full)
	if err != nil || obj.Kind != storage.KindFile {
		return nil, false
	}
	return &linkedFile{storageID: node.StorageID, rel: full, shown: clean, name: path.Base(clean), mime: obj.Mime, size: obj.Size}, true
}

// linkStillServes is a stream session's question, asked again every 30
// seconds (wasmplugin mediaManager.checkAccess): does the link still serve
// the file at rel? The link is read afresh each time.
//
//   - Its expiry, and a revoke (which moves the expiry).
//   - No download limit: a link with one does not stream (link_capped), and
//     a limit set since ends its sessions.
//   - Its PIN, as it was when the session opened: a PIN set or changed since
//     ends the sessions the old one let in.
//   - Its creator, who must still be able to hand the file out.
//   - The file: still the link's, at the same place. That it is still the
//     same file - not written over or replaced - the session asks itself
//     (mediaManager.sameFile).
func (h *PublicAPI) linkStillServes(token, pinHash, at string) func(ctx context.Context, rel string) bool {
	return func(ctx context.Context, rel string) bool {
		sh, err := linkAt(ctx, h.Store, token, model.DoorRead)
		if err != nil || sh.IsApp() || sh.PinHash != pinHash || sh.MaxDownloads != nil {
			return false
		}
		if sh.ExpiresAt != nil && time.Now().After(*sh.ExpiresAt) {
			return false
		}
		if !linkCreatorAllows(ctx, h.ACL, h.Store, sh, h.multiTenant()) {
			return false
		}
		f, ok := h.linkedFile(ctx, sh, at)
		return ok && f.rel == rel
	}
}

// AppRead hands a viewer on a link the shared file's bytes (the bridge's
// `file.read`): the app must hold files:read, and every read spends one of a
// capped link's downloads, as the page's own `?inline=1` does.
func (h *PublicAPI) AppRead(w http.ResponseWriter, r *http.Request) {
	h.headers(w)
	sh, p, _, f, ok := h.linkViewer(w, r, r.URL.Query().Get("path"))
	if !ok {
		return
	}
	if !p.Grants.Has(wasmplugin.PermFilesRead) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "not_granted"})
		return
	}
	drv, err := h.Apps.StorageResolver(f.storageID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "storage_unavailable"})
		return
	}
	if ok, err := h.Service.ReserveDownload(r.Context(), sh.ID); err != nil || !ok {
		writeJSON(w, http.StatusGone, map[string]string{"error": "gone"})
		return
	}
	rc, err := drv.Read(r.Context(), f.rel)
	if err != nil {
		_ = h.Service.ReleaseDownload(r.Context(), sh.ID)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "storage_unavailable"})
		return
	}
	defer rc.Close()
	httpx.ProtectServedFile(w.Header(), httpx.ServedType(f.mime, f.name))
	w.Header().Set("Content-Disposition", httpx.ContentDisposition("attachment", f.name))
	if f.size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(f.size, 10))
	}
	_, _ = io.Copy(w, rc)
}

// publicCallRequest is a viewer's `engine.call` as the share page posts it.
type publicCallRequest struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	// Path is the file's place in a folder link ("" for a one-file link).
	Path string `json:"path"`
	// Visit is the page visit's id (visitRe); anything else is no visit.
	Visit string `json:"visit"`
}

// AppCall runs a viewer's module on a link (`ui_call`), in the share scope:
// the shared file, read-only, media_* and nothing that writes or reaches out
// (wasmplugin.ShareUICall).
func (h *PublicAPI) AppCall(w http.ResponseWriter, r *http.Request) {
	h.headers(w)
	var req publicCallRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_json"})
		return
	}
	sh, p, v, f, ok := h.linkViewer(w, r, req.Path)
	if !ok {
		return
	}
	visit := req.Visit
	if !visitRe.MatchString(visit) {
		visit = ""
	}
	shareID := sh.ID
	sc := wasmplugin.ShareCall{
		ShareID: shareID, Visit: visit, TenantID: sh.TenantID, StorageID: f.storageID, Locale: pluginLang(r),
		File:  wasmplugin.ShareFile{Rel: f.rel, Shown: f.shown, Size: f.size, Mime: f.mime},
		Alive: h.linkStillServes(sh.Token, sh.PinHash, req.Path),
		Claim: func(ctx context.Context) bool {
			ok, err := h.Service.ReserveDownload(ctx, shareID)
			return err == nil && ok
		},
		Capped: sh.MaxDownloads != nil,
	}
	out, err := h.Apps.Registry.ShareUICall(r.Context(), p.Row.Name, v.ID, sc, req.Method, req.Params)
	if err != nil {
		writePublicCallFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]json.RawMessage{"result": out})
}

// writePublicCallFailure answers a failed call for a visitor: the status a
// signed-in screen gets for it (writeAppCallFailure), the app's own words
// for its own error, and no detail of the host's - an anonymous caller is
// told what kind of refusal it was and nothing about the server.
func writePublicCallFailure(w http.ResponseWriter, err error) {
	var ce *wasmplugin.CallError
	if !errors.As(err, &ce) {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
		return
	}
	code := http.StatusBadGateway
	switch ce.Code {
	case wasmplugin.CodeUnsupported:
		code = http.StatusNotFound
	case wasmplugin.CodeRefused:
		code = http.StatusForbidden
	case wasmplugin.CodeTimeout:
		code = http.StatusGatewayTimeout
	case wasmplugin.CodeBusy:
		code = http.StatusServiceUnavailable
		w.Header().Set("Retry-After", "2")
	}
	body := map[string]string{"error": ce.Code}
	if ce.Code == wasmplugin.CodePluginError {
		body["message"] = ce.Message
	}
	writeJSON(w, code, body)
}
