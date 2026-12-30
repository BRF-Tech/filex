// Package handlers — app_plugins.go
//
// User surface for app plugins (internal/wasmplugin):
//
//	GET  /api/files/plugins/actions                          — what applies to this caller
//	POST /api/files/plugins/actions/{plugin}/{action}/run    — {storage_id, paths[], params} → 202 op | 200 surface
//	GET  /api/files/plugins/views/{plugin}/{view}            — ?storage_id=&path= → surface (event "open")
//	POST /api/files/plugins/views/{plugin}/{view}/event      — {storage_id, path, state, event, action_id, data} → surface | 202 op
//
// Every run is authorised HERE, at submit: tenant ownership of the storage,
// ACL on every path (viewer to read, editor when the action writes),
// read-only storages refused for writing actions, encrypted folders refused
// (the server has no key), and the action's applies rule re-checked against
// the real files — the menu's client-side filter is a convenience, not a
// gate. The ops worker that later runs the job has no user of its own.
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/assoc"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/coedit"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/e2epolicy"
	"github.com/brf-tech/filex/backend/internal/filebody"
	"github.com/brf-tech/filex/backend/internal/filesum"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/search"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/thumb"
	"github.com/brf-tech/filex/backend/internal/wasmplugin"
	"github.com/brf-tech/filex/backend/internal/writegate"
	"github.com/brf-tech/filex/backend/internal/writehook"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// AppPlugins is the user-facing handler set + the OutputSink the registry
// commits job outputs through.
type AppPlugins struct {
	Registry        *wasmplugin.Registry
	Store           db.Store
	ACL             *acl.Resolver
	Ops             *ops.Service
	StorageResolver func(int64) (storage.Driver, error)
	Index           *search.Index
	Thumbs          *thumb.Pipeline
	// Quota is the per-person ceiling an interface's save is held to, like
	// every other write (security review UI-7). Nil = no ceiling.
	Quota *quota.Service
	// E2EPolicy is who may encrypt (e2e_policy_gate.go): CommitSibling — an
	// interface's "save as" and a job's output — asks it before it creates a
	// key file or a `.fxe`. nil = not wired.
	E2EPolicy *e2epolicy.Service
	// Assoc keeps which handler opens which kind of file (internal/assoc):
	// the listing carries its rules, and an interface switched off for a
	// kind is refused on it (openAllowed). Nil: every viewer opens its kinds.
	Assoc *assoc.Service
	// Preview serves a file's bytes the way the explorer's preview does
	// (GET /api/files/manager?action=preview) - the read UIRead hands an
	// interface once the app's own checks pass. Nil: UIRead answers 404.
	Preview http.HandlerFunc
	// CoEditRelay is the editing-together relay (internal/coedit,
	// handlers/coedit.go): a save made in a session records what it holds.
	// Nil: editing together is off.
	CoEditRelay *coedit.Relay
	// Body serves a file's bytes the way the preview does (the staged copy
	// while an upload is still transferring): the .csv a save is written
	// the way of, and the head its dialect is read from (app_ui_csv.go).
	// Nil: the driver's bytes.
	Body *filebody.Resolver
	// EditorLang is the language the administrator fixed for document
	// editors (#214; onlyoffice.Service.FixedEditorLang), "" while each
	// person's own decides: the list hands it to the apps' interfaces
	// (markEditorLang). Nil: never fixed.
	EditorLang func(ctx context.Context) string
}

// NewAppPlugins constructs the handler and wires it as the registry's sink.
func NewAppPlugins(reg *wasmplugin.Registry, store db.Store, aclr *acl.Resolver, opsSvc *ops.Service,
	resolver func(int64) (storage.Driver, error), index *search.Index, thumbs *thumb.Pipeline) *AppPlugins {
	h := &AppPlugins{Registry: reg, Store: store, ACL: aclr, Ops: opsSvc, StorageResolver: resolver, Index: index, Thumbs: thumbs}
	if reg != nil {
		reg.SetOutputSink(h)
		reg.SetHomeResolver(h.homeOf)
		reg.SetHeldPermissions(h.heldAppPerms)
		SetLockReasons(reg.LockReason)
		SetAppLabels(reg.AppLabel)
	}
	return h
}

func (h *AppPlugins) off(w http.ResponseWriter, r *http.Request) bool {
	if h.Registry == nil {
		writeError(w, r, http.StatusNotFound, "app_plugins_disabled", nil)
		return true
	}
	return false
}

// offForCaller refuses an app that is off for the caller's tenant
// (wasmplugin/tenant.go), with the answer an app that does not run gets.
//
// ⚠ Every call into the app's module asks this by itself (Compiled.Call).
// Asked here too by the doors that call no module - an interface's reads and
// saves, the people list - and before a job is queued.
func (h *AppPlugins) offForCaller(w http.ResponseWriter, r *http.Request, p *wasmplugin.Installed) bool {
	if h.Registry.RunsFor(r.Context(), p, auth.UserFrom(r.Context())) {
		return false
	}
	writeErrorSaid(w, r, http.StatusNotFound, "unsupported", "app_off_for_tenant", nil)
	return true
}

func isAdmin(r *http.Request) bool {
	u := auth.UserFrom(r.Context())
	return u != nil && u.IsAdmin()
}

// callerID is the signed-in person's id, 0 for nobody.
func callerID(r *http.Request) int64 {
	if u := auth.UserFrom(r.Context()); u != nil {
		return u.ID
	}
	return 0
}

// Actions answers the menu list for this caller.
func (h *AppPlugins) Actions(w http.ResponseWriter, r *http.Request) {
	if h.off(w, r) {
		return
	}
	ans, err := h.Registry.ActionsForUser(r.Context(), auth.UserFrom(r.Context()))
	if err != nil {
		writeInternal(w, r, "Actions", err)
		return
	}
	// What needs one of an app's user permissions the caller does not hold
	// is left out (perm/app.go): the menu never offers what the run refuses.
	if h.ACL != nil {
		if res, perr := h.ACL.Perms(r.Context(), auth.UserFrom(r.Context())); perr == nil && res != nil {
			holds := func(key, def string) bool {
				if key == "" {
					return true
				}
				ok, _ := res.AppAllowed(key, perm.AppDefault(def))
				return ok
			}
			actions := ans.Actions[:0]
			for _, a := range ans.Actions {
				if holds(a.Requires, a.RequiresDefault) {
					actions = append(actions, a)
				}
			}
			ans.Actions = actions
			views := ans.Views[:0]
			for _, v := range ans.Views {
				if holds(v.Requires, v.RequiresDefault) {
					views = append(views, v)
				}
			}
			ans.Views = views
		}
	}
	if h.Assoc != nil {
		if rules := h.Assoc.Rules(r.Context(), assoc.CapOpen); len(rules) > 0 {
			ans.OpenRules = rules
		}
	}
	h.markEditorLang(r.Context(), ans)
	writeJSON(w, http.StatusOK, ans)
}

// markEditorLang puts the document editors' fixed language (#214) on every
// interface the list offers (UIRef.EditorLang): an app's editor opens in
// it as the Document Server's does. Nothing when each person's own language
// decides.
func (h *AppPlugins) markEditorLang(ctx context.Context, ans *wasmplugin.ActionsAnswer) {
	if h.EditorLang == nil {
		return
	}
	lang := h.EditorLang(ctx)
	if lang == "" {
		return
	}
	for i := range ans.Actions {
		if ui := ans.Actions[i].UI; ui != nil {
			ui.EditorLang = lang
		}
	}
	for i := range ans.Views {
		if ui := ans.Views[i].UI; ui != nil {
			ui.EditorLang = lang
		}
	}
}

// openAllowed refuses an app's interface on a file of a kind the
// administrator switched that interface off for (Admin → Plugins → Default
// apps), answering 403 handler_off itself. Only a `viewer` view is an opener;
// any other view is not this rule's business.
//
// ⚠ The listing already leaves such a view out of every list the explorer
// draws. This is the server's own line: an old tab, or a crafted request,
// that saves through the interface or calls its module on that file anyway.
func (h *AppPlugins) openAllowed(w http.ResponseWriter, r *http.Request, p *wasmplugin.Installed, v *wire.View, name string) bool {
	if h.Assoc == nil || v == nil || v.Placement != "viewer" || name == "" {
		return true
	}
	if h.Assoc.OpenAllowed(r.Context(), name, assoc.OpenID(p.Row.Name, v.ID)) {
		return true
	}
	writeError(w, r, http.StatusForbidden, "handler_off", apierr.Params{"ext": assoc.ExtOf(name)})
	return false
}

type runRequest struct {
	StorageID int64          `json:"storage_id"`
	Paths     []string       `json:"paths"`
	Params    map[string]any `json:"params"`
}

// checked is what the submit-time authorisation established.
type checked struct {
	plugin  *wasmplugin.Installed
	action  *wire.Action
	storage *model.Storage
	rels    []string
	items   []wasmplugin.Item
	// output is the surface's per-job override (JobRequest.Output), nil for
	// the manifest default.
	output *wire.Output
	// dest is the folder a `folder` output was checked into, nil otherwise.
	dest *outputFolder
}

// outputFolder is a folder a person chose for a job's result, as checked.
type outputFolder struct {
	storage *model.Storage
	rel     string
}

// checkOutputFolder judges the folder a person chose for a job's result
// (JobRequest.Output{Mode: "folder", Dir}) the way any write there is judged:
// a storage this caller may reach and that takes writes, a folder that
// exists, the caller at least EDITOR on it, and no lock or filex-own folder
// in the way (writegate). On refusal the answer is written.
//
// ⚠⚠ The server's check, not the screen's. The picker only offers folders,
// but a crafted submit can name any path — a read-only archive, another
// tenant's storage, `.filex-trash` — and each of those is refused here.
//
// ⚠⚠ A `root:` token's root is asked FIRST, before the storage is looked up,
// its read-only flag read or the folder stat-ed. Asked after them (until
// 0.52.0), a folder outside the root answered 404 when it was not there and
// 403 when it was, an unknown storage 404 and a read-only one 409: a map of
// what lies outside the token's folder (filex #155).
func (h *AppPlugins) checkOutputFolder(w http.ResponseWriter, r *http.Request, qualified string, pluginID int64) (*outputFolder, bool) {
	adapter, rel := splitAdapterPath(strings.ReplaceAll(strings.TrimSpace(qualified), "\\", "/"))
	if adapter == "" {
		writeError(w, r, http.StatusBadRequest, "bad_folder", nil)
		return nil, false
	}
	rel = strings.Trim(path.Clean("/"+rel), "/")
	if rel == "." {
		rel = ""
	}
	if !rootAllowsNamed(r.Context(), adapter, rel) {
		refuseOutsideRoot(w, r)
		return nil, false
	}
	st, err := h.Store.GetStorageByName(r.Context(), adapter)
	if err != nil || st == nil || !st.Enabled {
		notFound(w, "folder")
		return nil, false
	}
	if !ownsStorage(w, r, st.ID, "folder") {
		return nil, false
	}
	if st.ReadOnly {
		writeReadOnly(w, r, http.StatusConflict)
		return nil, false
	}
	if rel != "" {
		drv, derr := h.StorageResolver(st.ID)
		if derr != nil {
			writeError(w, r, http.StatusServiceUnavailable, "storage_unavailable", nil)
			return nil, false
		}
		obj, serr := drv.Stat(r.Context(), rel)
		if serr != nil || obj.Kind != storage.KindDirectory {
			notFound(w, "folder")
			return nil, false
		}
	}
	if !aclAllowForPlugin(r.Context(), h.ACL, h.Store, st.ID, rel, acl.LevelEditor, pluginID) {
		writeErrorSaid(w, r, http.StatusForbidden, "permission_denied", "app_folder_denied", nil)
		return nil, false
	}
	if gate(w, r, h.ACL, st.ID, writegate.Writes(rel)) {
		return nil, false
	}
	// ⚠ An encrypted folder holds only what the person's browser encrypted:
	// the server has no key, so an app's plaintext never goes in (security
	// review UI-9 — for "save as" and a job's chosen folder alike).
	if lk, ok := h.Store.(e2e.NodeByPathLookup); ok {
		if _, enc := e2e.FindRoot(r.Context(), lk, st.ID, rel); enc {
			writeErrorSaid(w, r, http.StatusForbidden, "encrypted", "app_encrypted_write", nil)
			return nil, false
		}
	}
	return &outputFolder{storage: st, rel: rel}, true
}

// maxJobParamsBytes is the ceiling on the marshalled parameters ONE job row may
// carry. The row is a database column the worker reads back and an
// administrator reads in the panel, so a surface that stuffs a whole document
// into `params` is refused at the door rather than at the INSERT — and a
// plugin author gets 413 with a number instead of a driver error with none.
//
// ⚠⚠ ONE constant for BOTH doors, for the same reason jobOutputMode is one
// function: the authenticated submit (enqueue) and the public page's
// (PublicAPI.enqueueAsCreator) queue rows into the SAME table, and a limit
// spelled twice is a limit that drifts — the page path had no limit at all
// until 2026-09-20, so an outside visitor could queue a row the authenticated
// caller beside them was refused. Raise it here and both doors move together.
const maxJobParamsBytes = 64 << 10

// maxPluginPaths is the largest selection an app is handed: by the run that
// opens its screen (authorise) and by every event of that screen (viewEvent).
// One number for both, because the browser now sends the whole selection on
// each event (filex #64) and every path costs an ACL walk — an event door
// wider than the run door would sell a crafted body thousands of them.
const maxPluginPaths = 500

// pluginACLNeed is the ACL level a caller must hold on every input of a job:
// viewer to read, editor once the job puts bytes back on the storage, and
// whatever higher floor the action's own `min_role` declares (a manifest may
// insist on editor for a read-only action, or on owner outright).
//
// ⚠⚠ ONE reading of min_role for BOTH doors. The public page path used to
// make no ACL check at all, so an action an app author had marked
// `min_role: owner` ran on a link whose creator held viewer; folding the
// floor into one function is what keeps the two doors from disagreeing about
// what the manifest asked for.
func pluginACLNeed(action *wire.Action, writes bool) acl.Level {
	need := acl.LevelViewer
	if writes {
		need = acl.LevelEditor
	}
	if action == nil {
		return need
	}
	switch action.MinRole {
	case "editor":
		if need < acl.LevelEditor {
			need = acl.LevelEditor
		}
	case "owner":
		need = acl.LevelOwner
	}
	return need
}

// jobOutputMode is what an about-to-be-queued job will DO with its result: the
// action's manifest output, unless the surface asked for another one for this
// one job (`wire.JobRequest.Output` — the wizard's "a new version of the file
// / a new file beside it, called X"). `writes` says whether that mode puts
// bytes on the storage, which is what decides the read-only refusal and the
// ACL level the caller needs; `ok` is false only for a mode outside the closed
// set, which is a plugin bug and answered 400.
//
// ⚠⚠ ONE reading of an override, for BOTH enqueue paths — the authenticated
// one (authorise → enqueue) and the public page's
// (PublicAPI.enqueueAsCreator). The page path is the one that keeps being
// written second: it shipped without `page_token_hash`, and then without the
// override at all, so an outside signer's "put it in a new file called X"
// silently landed as a new VERSION of the original — the person's own file
// overwritten by the choice they made against it. Anything about WHAT a job
// does with its result belongs here, where neither path can have its own
// opinion.
func jobOutputMode(action *wire.Action, out *wire.Output) (mode string, writes bool, ok bool) {
	if action != nil {
		mode = action.Output.Mode
	}
	if out != nil {
		if !wasmplugin.ValidOutputMode(out.Mode) {
			return "", false, false
		}
		mode = out.Mode
	}
	return mode, mode == "sibling" || mode == "version", true
}

// applyJobOutput stamps the surface's own output choice into the params the
// job row carries, which is where the worker reads it back from
// (wasmplugin.OutputOverride). nil params become a map, because a job with no
// parameters may still have made a choice; a nil choice leaves the manifest's
// output to speak.
func applyJobOutput(params map[string]any, out *wire.Output) map[string]any {
	// ⚠⚠ The host's own parameter names (__output, the page door's stamps)
	// are dropped from whatever came in with the caller's or the surface's
	// params; only the choice validated at submit (authorise) is stamped.
	params = wasmplugin.StripHostParams(params)
	if out != nil {
		wasmplugin.SetOutputOverride(params, out)
	}
	return params
}

// authorise runs every submit-time check; on failure it has already written
// the answer. `opening` is a menu click that will OPEN the action's screen
// rather than queue a job (Run with no params): an action whose result may go
// into a folder the person chooses (output.elsewhere) is opened on a
// read-only storage, and only a job that would write THERE is refused.
func (h *AppPlugins) authorise(w http.ResponseWriter, r *http.Request, pluginName, actionID string, storageID int64, paths []string, fromSurface, opening bool, out *wire.Output) (*checked, bool) {
	storageID, paths, err := h.resolvePaths(r.Context(), storageID, paths)
	if err != nil {
		writePathsRefused(w, r, err)
		return nil, false
	}
	if len(paths) == 0 {
		writeError(w, r, http.StatusBadRequest, "paths_required", nil)
		return nil, false
	}
	if len(paths) > maxPluginPaths {
		writeError(w, r, http.StatusBadRequest, "too_many_paths", apierr.Params{"max": strconv.Itoa(maxPluginPaths)}, "max", maxPluginPaths)
		return nil, false
	}
	if !ownsStorage(w, r, storageID, "storage") {
		return nil, false
	}
	// A root-confined token (the app token a host hands an embed) reaches
	// only its folder, here as on every other door; the ACL below is the
	// PERSON's, which an admin-bound token clears everywhere. Asked before
	// the storage row is read: a storage id that is not there answered 404
	// and one outside the root 403 (filex #155). rootAllows fails closed on
	// an id it cannot resolve.
	for _, rel := range paths {
		if !rootAllows(r.Context(), h.Store, storageID, rel) {
			refuseOutsideRoot(w, r)
			return nil, false
		}
	}
	st, err := h.Store.GetStorage(r.Context(), storageID)
	if err != nil || st == nil {
		notFound(w, "storage")
		return nil, false
	}
	p, action, applies, err := h.Registry.ResolveAction(r.Context(), pluginName, actionID, isAdmin(r))
	if err != nil {
		// The reader's sentence; Go's own words ("no such action", "plugin
		// is not running: ...") stay beside it as `detail`, for a log. A
		// CallError's own words are its Message: its Error() leads with the
		// export, which ResolveAction leaves empty (" (unsupported): ...").
		detail := err.Error()
		var ce *wasmplugin.CallError
		if errors.As(err, &ce) && ce.Message != "" {
			detail = ce.Message
		}
		if wasmplugin.IsCode(err, wasmplugin.CodeRefused) {
			writeErrorSaid(w, r, http.StatusForbidden, "permission_denied", "action_admin_only", nil, "detail", detail)
		} else {
			writeErrorSaid(w, r, http.StatusNotFound, "not_found", "action_unavailable", nil, "detail", detail)
		}
		return nil, false
	}
	// Off for the caller's tenant: refused before anything is queued, so no
	// job, no queue row and no audit row of a run is left behind.
	if h.offForCaller(w, r, p) {
		return nil, false
	}
	if action.Hidden && !fromSurface {
		writeErrorSaid(w, r, http.StatusNotFound, "not_found", "action_from_app", nil)
		return nil, false
	}
	// The app's own user permission (manifest `requires`, perm/app.go):
	// "Request signatures" the administrator has not let this account use.
	if !h.appUserPermOK(w, r, p, action.Requires) {
		return nil, false
	}
	mode, writes, okMode := jobOutputMode(action, out)
	if !okMode {
		writeError(w, r, http.StatusBadRequest, "bad_output_mode", apierr.Params{"mode": out.Mode})
		return nil, false
	}
	var dest *outputFolder
	if mode == "folder" {
		// The person chose where the result goes. Only an action that says
		// its result may go elsewhere is let do it, and the folder is judged
		// like any other write: its storage, the person's level there, locks
		// and filex's own folders.
		if !action.Output.Elsewhere {
			writeError(w, r, http.StatusBadRequest, "folder_not_offered", nil)
			return nil, false
		}
		d, ok := h.checkOutputFolder(w, r, out.Dir, p.Row.ID)
		if !ok {
			return nil, false
		}
		dest = d
	}
	// What the job writes on the SOURCE's storage: its own result (sibling,
	// version), or — for a flow that ends in a write (applies.writable, the
	// signing request) — the file itself later on.
	writesSource := writes || applies.Writable
	// ⚠ A menu click (opening) is let through exactly where the menu offers
	// the row (wasmplugin.OffersOnReadOnly, sent as `read_only_ok`): one
	// rule, so the menu never shows what this refuses.
	if writesSource && st.ReadOnly && !(opening && wasmplugin.OffersOnReadOnly(action, applies)) {
		writeReadOnly(w, r, http.StatusConflict)
		return nil, false
	}
	need := pluginACLNeed(action, writesSource)
	// A token does what its verbs name (auth/token_verbs.go). An action a
	// viewer may run needs only `read`, like the viewer; one that needs edit
	// rights — it writes its result, into the file or into a chosen folder —
	// needs `write`. The run route asks only `read`, so this is the door.
	if (need > acl.LevelViewer || dest != nil) && !auth.AllowVerb(w, r, auth.VerbWrite) {
		return nil, false
	}
	drv, err := h.StorageResolver(storageID)
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, "storage_unavailable", nil)
		return nil, false
	}
	c := &checked{plugin: p, action: action, storage: st, output: out, dest: dest}
	states := map[string][]string{}
	if len(applies.State) > 0 || len(applies.NoState) > 0 {
		hashes := make([]string, 0, len(paths))
		for _, raw := range paths {
			rel := strings.Trim(path.Clean("/"+strings.ReplaceAll(raw, "\\", "/")), "/")
			hashes = append(hashes, pathkey.Hash(storageID, "/"+rel))
		}
		if m, err := h.Store.ListAppPluginStateKeys(r.Context(), storageID, hashes); err == nil {
			states = m
		}
	}
	for _, raw := range paths {
		rel := strings.Trim(path.Clean("/"+strings.ReplaceAll(raw, "\\", "/")), "/")
		if rel == "" || rel == "." {
			writeError(w, r, http.StatusBadRequest, "root_not_input", nil)
			return nil, false
		}
		if !aclAllowForPlugin(r.Context(), h.ACL, h.Store, storageID, rel, need, p.Row.ID) {
			writeErrorSaid(w, r, http.StatusForbidden, "permission_denied", "app_input_denied", apierr.Params{"name": rel})
			return nil, false
		}
		// A new version of the input is a change to it. (A new file's name is
		// the app's to choose: the sink asks files.create where it lands,
		// CommitSibling.)
		if mode == "version" && !h.actorMay(r.Context(), auth.UserFrom(r.Context()), st, rel, perm.FilesModify) {
			writeErrorSaid(w, r, http.StatusForbidden, "permission_denied", "app_input_denied", apierr.Params{"name": rel})
			return nil, false
		}
		// A result that lands as a NEW file (beside the input, or in the
		// folder the person chose) carries what the input holds: an input
		// the person may not download yields no file where they could
		// (downloadLift, the rule copies and moves ask). Judged at the
		// folder, since the result's name is the app's to choose. A new
		// version of the input stays at its path.
		if outStorage, outDir, ok := resultFolder(mode, dest, storageID, rel); ok &&
			refuseDownloadLift(w, r, h.ACL, h.Store, nil, storageID, rel, outStorage, outDir) {
			return nil, false
		}
		if refuseEncryptedAtDoor(w, r, encryptedAtDoor(r.Context(), h.Store, storageID, rel), rel, false) {
			return nil, false
		}
		obj, err := drv.Stat(r.Context(), rel)
		if err != nil {
			writeErrorSaid(w, r, http.StatusNotFound, "not_found", "path_missing", nil, "path", rel)
			return nil, false
		}
		it := appItemOf(rel, obj, states[pathkey.Hash(storageID, "/"+rel)], callerID(r), p.Row.Name)
		c.rels = append(c.rels, rel)
		c.items = append(c.items, it)
	}
	if !wasmplugin.Matches(applies, c.items) {
		// The one envelope (apierr): the explorer used to word this itself,
		// since the sentence here was English for every reader.
		writeError(w, r, http.StatusUnprocessableEntity, "not_applicable", nil)
		return nil, false
	}
	return c, true
}

// resultFolder is where a job's result lands as a new file, for input rel on
// storageID: the input's own folder for a sibling, the chosen folder for
// `folder`. ok is false for every mode that writes no new file (a version
// of the input, or no output at all).
func resultFolder(mode string, dest *outputFolder, storageID int64, rel string) (int64, string, bool) {
	switch {
	case mode == "sibling":
		return storageID, aiParent(rel), true
	case mode == "folder" && dest != nil && dest.storage != nil:
		return dest.storage.ID, dest.rel, true
	}
	return 0, "", false
}

// appItemOf is one input as an app's `applies` rule sees it: its kind, mime
// type and extension, and the app's own state keys on it. The run's check
// (authorise) and the AI surface's "what applies to this file" (app_actions)
// both build it here, so the two cannot disagree about what an action
// matches.
//
// ⚠ Personal keys (`todo@7`) answer for the person asking only, as `todo@me`:
// the same view of them the listing gives (app badges).
func appItemOf(rel string, obj storage.Object, stateKeys []string, caller int64, plugin string) wasmplugin.Item {
	it := wasmplugin.Item{Kind: "file", Mime: obj.Mime, Ext: strings.TrimPrefix(strings.ToLower(path.Ext(rel)), ".")}
	if obj.Kind == storage.KindDirectory {
		it.Kind = "dir"
		it.Ext, it.Mime = "", ""
	}
	for _, k := range wasmplugin.PersonalStateKeys(stateKeys, caller) {
		if strings.HasPrefix(k, plugin+":") {
			it.State = append(it.State, strings.TrimPrefix(k, plugin+":"))
		}
	}
	return it
}

// resolvePaths accepts the two spellings a caller may use: a storage_id with
// storage-relative paths, or adapter-qualified paths (`docs://reports/x.pdf`,
// the explorer's own form) with no storage_id. Mixed adapters are refused —
// one job reads one storage.
//
// ⚠ An adapter-qualified path outside a `root:` token's root is refused
// (errOutsideRoot) before its storage is looked up. Asked after, an unknown
// storage answered 400 and a known one 403 - which storages exist, to a body
// the confinement middleware does not read (text/plain, or no Content-Type;
// filex #155).
func (h *AppPlugins) resolvePaths(ctx context.Context, storageID int64, paths []string) (int64, []string, error) {
	root, rooted := callerRoot(ctx)
	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		adapter, rel := splitAdapterPath(strings.ReplaceAll(raw, "\\", "/"))
		if adapter != "" {
			if rooted && !root.Within(adapter, rel) {
				return 0, nil, errOutsideRoot
			}
			st, err := h.Store.GetStorageByName(ctx, adapter)
			if err != nil || st == nil {
				return 0, nil, errUnknownAdapter(adapter)
			}
			if storageID == 0 {
				storageID = st.ID
			} else if st.ID != storageID {
				return 0, nil, errMixedAdapters
			}
		}
		rel = strings.Trim(path.Clean("/"+rel), "/")
		// ⚠ filex's own folders are not an app's input: the trash, the
		// version history, the thumbnail cache and the drafts area (other
		// than the caller's own draft, which their editor works on) have
		// their own APIs, keyed by something other than a path, and the
		// explorer never offers an app on them. A crafted run, screen or
		// interface call naming `.filex-trash/…` or `.versions/…` gets the
		// answer every by-path door gives a sealed path: not found. Asked
		// AFTER the root check, so a `root:` token still gets one answer for
		// everything outside its root.
		if sealedFor(ctx, rel) {
			return 0, nil, errSealedPath
		}
		if rel != "" && rel != "." {
			out = append(out, rel)
		}
	}
	if storageID <= 0 {
		return 0, nil, errsString("storage_id or adapter-qualified paths are required")
	}
	return storageID, out, nil
}

// errOutsideRoot is resolvePaths' refusal of a path outside the caller's
// `root:`, answered 403 by writePathsRefused.
var errOutsideRoot = errors.New("outside this token's root")

// errSealedPath is resolvePaths' refusal of a path inside one of filex's own
// folders (syspath.Sealed), answered 404 by writePathsRefused.
var errSealedPath = errors.New("not found")

// writePathsRefused answers a resolvePaths error: 403 for a path outside the
// token's root, 404 for one inside filex's own folders, 400 for a request
// that names its paths wrongly.
func writePathsRefused(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errOutsideRoot) {
		refuseOutsideRoot(w, r)
		return
	}
	if errors.Is(err, errSealedPath) {
		writeErrorSaid(w, r, http.StatusNotFound, "not_found", "path_missing", nil)
		return
	}
	// A request that names its paths wrongly: one storage per job, a
	// storage that is there, and a storage named at all.
	switch {
	case errors.Is(err, errMixedAdapters):
		writeError(w, r, http.StatusBadRequest, "mixed_storages", nil, "detail", err.Error())
	case strings.HasPrefix(err.Error(), "unknown adapter: "):
		writeError(w, r, http.StatusBadRequest, "unknown_storage", apierr.Params{"name": strings.TrimPrefix(err.Error(), "unknown adapter: ")}, "detail", err.Error())
	default:
		writeError(w, r, http.StatusBadRequest, "storage_required", nil, "detail", err.Error())
	}
}

// Users is the people-picker's directory search:
// GET /api/files/plugins/users?plugin=<name>&q=. It answers only for a running
// plugin that holds users:lookup (403 otherwise), through the tenant-scoped
// store — a tenant's picker never lists another tenant's people.
func (h *AppPlugins) Users(w http.ResponseWriter, r *http.Request) {
	if h.off(w, r) {
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("plugin"))
	p, ok := h.Registry.ByName(name)
	if !ok {
		writeErrorSaid(w, r, http.StatusNotFound, "not_found", "app_missing", nil)
		return
	}
	if state, _ := p.State(); state != wasmplugin.StateRunning || !p.Grants.Has(wasmplugin.PermUsersLookup) {
		writeErrorSaid(w, r, http.StatusForbidden, "permission_denied", "app_no_lookup", nil)
		return
	}
	if h.offForCaller(w, r, p) {
		return
	}
	rows, err := h.Registry.LookupUsers(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		writeInternal(w, r, "Users", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": rows})
}

// Run submits an action. An action that declares a view answers the view's
// opening surface instead of queueing; the surface's submit comes back
// through ViewEvent, which queues.
func (h *AppPlugins) Run(w http.ResponseWriter, r *http.Request) {
	if h.off(w, r) {
		return
	}
	var req runRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_json", nil)
		return
	}
	pluginName, actionID := chi.URLParam(r, "plugin"), chi.URLParam(r, "action")
	c, ok := h.authorise(w, r, pluginName, actionID, req.StorageID, req.Paths, false, req.Params == nil, nil)
	if !ok {
		return
	}
	if c.action.View != "" && req.Params == nil {
		// c.storage, not req.StorageID: with adapter-qualified paths the
		// request carries no id, and a view opened on storage 0 would see
		// no files and no qualified paths.
		s, err := h.Registry.ViewEvent(withMediaGrant(r, h.Store), pluginName, c.action.View, c.storage.ID, c.rels, auth.UserFrom(r.Context()), pluginLang(r),
			wire.ViewEventInput{Event: "open"})
		if err != nil {
			h.callFail(w, r, err)
			return
		}
		if s.Job != nil {
			// The view wants the job queued right away (no form needed).
			// Re-authorise against the action the SURFACE named — it may be
			// another one than the row that was clicked (a wizard that opens
			// and immediately queues its hidden second half), and it may
			// carry its own output choice. fromSurface, so a hidden action
			// is allowed here and only here.
			if c, ok = h.authorise(w, r, pluginName, s.Job.ActionID, req.StorageID, req.Paths, true, false, s.Job.Output); !ok {
				return
			}
			h.enqueue(w, r, c, s.Job.Params)
			return
		}
		h.checkSurfaceOpen(r, s)
		writeJSON(w, http.StatusOK, map[string]any{"surface": s})
		return
	}
	h.enqueue(w, r, c, req.Params)
}

// enqueue writes the job row and the ops row, answering 202.
func (h *AppPlugins) enqueue(w http.ResponseWriter, r *http.Request, c *checked, params map[string]any) {
	if h.Ops == nil {
		writeError(w, r, http.StatusServiceUnavailable, "queue_unavailable", nil)
		return
	}
	u := auth.UserFrom(r.Context())
	var actorID *int64
	// ⚠ pluginLang, not the account field alone: somebody who never chose a
	// language in their profile still has one in the browser, and the
	// wizard they just walked through answered in it. Reading u.Locale
	// only made the queued job answer in English underneath a Turkish
	// screen — one flow, two languages, which is exactly the complaint.
	// The screen that queued the job may name its own language (`?lang=`,
	// an embed drawing Turkish over an English account): that one wins.
	locale := pluginLang(r)
	if u != nil {
		id := u.ID
		actorID = &id
	}
	params = applyJobOutput(params, c.output)
	// The chosen folder by the id of the storage it was checked on, not by
	// the name in its `dir`: the job waits in the queue, and the name may be
	// another storage's by the time it runs (wasmplugin outputFolder).
	if c.dest != nil && c.dest.storage != nil {
		wasmplugin.SetOutputFolderStorage(params, c.dest.storage.ID)
	}
	// A `root:` token's job is held to its root when it runs, on the ops
	// worker with no request behind it: the root travels on the row
	// (wasmplugin.JobRoot), like the output choice above.
	if root, rooted := callerRoot(r.Context()); rooted {
		wasmplugin.SetJobRoot(params, root)
	}
	pb, _ := json.Marshal(params)
	if len(pb) > maxJobParamsBytes {
		writeError(w, r, http.StatusRequestEntityTooLarge, "params_too_large", apierr.Params{"max": srvtext.Bytes(langOf(r), maxJobParamsBytes)})
		return
	}
	job := &model.AppPluginJob{
		ID: wasmplugin.NewJobID(), PluginID: c.plugin.Row.ID, PluginName: c.plugin.Row.Name, ActionID: c.action.ID,
		StorageID: c.storage.ID, PathsJSON: jsonString(c.rels), ParamsJSON: string(pb), ActorID: actorID, Locale: locale,
		Label: wasmplugin.EncodeJobText(c.action.Label), Status: model.AppPluginJobPending,
	}
	if err := h.Store.CreateAppPluginJob(r.Context(), job); err != nil {
		writeInternal(w, r, "app run: job", err)
		return
	}
	op, err := h.Ops.SubmitTo(r.Context(), ops.OpPluginAction, c.storage.ID, c.storage.ID, c.rels, job.ID)
	if err != nil {
		writeInternal(w, r, "app run: queue", err)
		return
	}
	// ⚠ One column, not the row: the worker may already have finished this
	// job and written its result (see SetAppPluginJobOp).
	opID := op.ID
	job.OpID = &opID
	_ = h.Store.SetAppPluginJobOp(r.Context(), job.ID, opID)
	runMeta := map[string]any{"action": c.action.ID, "storage_id": c.storage.ID, "paths": c.rels, "job": job.ID, "op": opID}
	if auth.Audited(r.Context()) {
		// A door that records this request's row (POST /api/ai/apps/run,
		// /api/ai/convert, the app_run / file_convert MCP tools) gets THIS
		// name and these facts: one row per run, with the token and the door
		// stamped on it, not the door's generic row plus a second one here.
		auth.SetAuditAction(r.Context(), "app_plugin.action_run", "app_plugin")
		auth.SetAuditTarget(r.Context(), c.plugin.Row.Name, "")
		for k, v := range runMeta {
			auth.AddAuditDetail(r.Context(), k, v)
		}
	} else {
		_ = h.Store.InsertAuditEntry(r.Context(), &model.AuditEntry{
			UserID: actorID, Action: "app_plugin.action_run", TargetType: "app_plugin", TargetID: c.plugin.Row.Name,
			Metadata: runMeta,
			IP:       clientIP(r),
		})
	}
	op.Plugin, op.Action, op.Label = c.plugin.Row.Name, c.action.ID, wasmplugin.JobText(job.Label, locale)
	writeJSON(w, http.StatusAccepted, map[string]any{"op": op, "job_id": job.ID})
}

func (h *AppPlugins) callFail(w http.ResponseWriter, r *http.Request, err error) {
	writeAppCallFailure(w, r, err)
}

// writeAppCallFailure answers a failed app call (wasmplugin.CallError) for
// every door that calls an app: a screen, the setup wizard's step, the
// shortener.
func writeAppCallFailure(w http.ResponseWriter, r *http.Request, err error) {
	var ce *wasmplugin.CallError
	if errors.As(err, &ce) {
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
		// The host's own refusals are said by the server in the reader's
		// language, the host's English as `detail`; plugin_error is the
		// APP's own words (it answered in the language it was handed) and
		// passes as it came.
		if said, ok := callFailSaid[ce.Code]; ok {
			writeErrorSaid(w, r, code, ce.Code, said, apierr.Params{"detail": ce.Message}, "detail", ce.Message)
			return
		}
		writeJSON(w, code, map[string]string{"error": ce.Code, "message": ce.Message})
		return
	}
	writeInternal(w, r, "writeAppCallFailure", err)
}

// callFailSaid is the sentence (server.error.*) of each refusal the HOST
// makes in an app call (wasmplugin.CallError).
var callFailSaid = map[string]string{
	wasmplugin.CodeUnsupported: "app_unavailable",
	wasmplugin.CodeRefused:     "app_refused",
	wasmplugin.CodeTimeout:     "timeout",
	wasmplugin.CodeBusy:        "app_busy",
	wasmplugin.CodePluginOOM:   "out_of_memory",
	wasmplugin.CodePluginTrap:  "crashed",
}

type viewRequest struct {
	StorageID int64          `json:"storage_id"`
	Path      string         `json:"path"`
	Paths     []string       `json:"paths"`
	State     map[string]any `json:"state"`
	Event     string         `json:"event"`
	ActionID  string         `json:"action_id"`
	Data      map[string]any `json:"data"`
}

// View answers a view's opening surface (event "open").
func (h *AppPlugins) View(w http.ResponseWriter, r *http.Request) {
	if h.off(w, r) {
		return
	}
	var req viewRequest
	req.StorageID, _ = parseInt64(r.URL.Query().Get("storage_id"))
	req.Path = r.URL.Query().Get("path")
	req.Event = "open"
	// A home page opened at one of its sections (wire.Surface.Sections): the
	// frame keeps the section in its own address, so Back and a link land
	// where they were, and hands it to the plugin here.
	if sec := strings.TrimSpace(r.URL.Query().Get("section")); sec != "" {
		if len(sec) > 64 {
			sec = sec[:64]
		}
		req.Data = map[string]any{"section": sec}
	}
	h.viewEvent(w, r, &req)
}

// ViewEvent answers a change/submit/action event. A surface carrying a job
// request is queued with the same checks as Run.
func (h *AppPlugins) ViewEvent(w http.ResponseWriter, r *http.Request) {
	if h.off(w, r) {
		return
	}
	var req viewRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_json", nil)
		return
	}
	if req.Event == "" {
		req.Event = "change"
	}
	h.viewEvent(w, r, &req)
}

func (h *AppPlugins) viewEvent(w http.ResponseWriter, r *http.Request, req *viewRequest) {
	pluginName, viewID := chi.URLParam(r, "plugin"), chi.URLParam(r, "view")
	// A screen that `requires` one of the app's user permissions is refused
	// to an account without it — opened or answered (perm/app.go).
	if p, ok := h.Registry.ByName(pluginName); ok {
		if h.offForCaller(w, r, p) {
			return
		}
		if v, ok := p.Manifest.View(viewID); ok && !h.appUserPermOK(w, r, p, v.Requires) {
			return
		}
	}
	// The person's own address, for `context.actor.ip` — the same reading
	// (trusted proxies included) a public page gets as `visitor_ip`.
	// And what they signed in with, for a stream the screen opens
	// (app_media_access.go).
	r = r.WithContext(wasmplugin.WithActorIP(withMediaGrant(r, h.Store), clientIP(r)))
	// `paths` is the selection the screen was opened on, echoed by the browser
	// on every event; `path` is the older single-row spelling, still honoured
	// for a client that sends nothing else. ⚠ `paths` wins when both come: a
	// screen opened on three files that is answered about the first one only
	// is filex #64 (the second screen said "a.txt", the job ran on one file).
	// Every path is judged again below for the person asking — the browser
	// echoing a selection proves nothing about it.
	paths := req.Paths
	if len(paths) == 0 && req.Path != "" {
		paths = []string{req.Path}
	}
	if len(paths) > maxPluginPaths {
		writeError(w, r, http.StatusBadRequest, "too_many_paths", apierr.Params{"max": strconv.Itoa(maxPluginPaths)}, "max", maxPluginPaths)
		return
	}
	var rels []string
	if len(paths) > 0 {
		sid, resolved, err := h.resolvePaths(r.Context(), req.StorageID, paths)
		if err != nil {
			writePathsRefused(w, r, err)
			return
		}
		req.StorageID = sid
		if !ownsStorage(w, r, req.StorageID, "storage") {
			return
		}
		for _, rel := range resolved {
			if !rootAllows(r.Context(), h.Store, req.StorageID, rel) {
				refuseOutsideRoot(w, r)
				return
			}
			if !aclAllowID(r.Context(), h.ACL, h.Store, req.StorageID, rel, acl.LevelViewer) {
				writeErrorSaid(w, r, http.StatusForbidden, "permission_denied", "app_input_denied", apierr.Params{"name": rel})
				return
			}
			if refuseEncryptedAtDoor(w, r, encryptedAtDoor(r.Context(), h.Store, req.StorageID, rel), rel, false) {
				return
			}
			rels = append(rels, rel)
		}
	} else if req.StorageID > 0 {
		// A screen opened on no file (a home page) still names a storage, and
		// the call's scope opens its driver and tells the app its name: the
		// same tenant check the path branch makes.
		//
		// ⚠ And a `root:` token opens one only on its root's own storage. Any
		// other storage gets the answer every app door gives a path outside
		// the root, whether or not that storage exists (0.52.0): it opened,
		// with that storage's name and driver in the call's scope.
		if root, rooted := callerRoot(r.Context()); rooted && rootStorageName(r.Context(), h.Store, req.StorageID) != root.Adapter {
			refuseOutsideRoot(w, r)
			return
		}
		if !ownsStorage(w, r, req.StorageID, "storage") {
			return
		}
	}
	// ⚠⚠ The HOST half of show_when / required_when (surface_conditions.go).
	// Before the plugin is told what was pressed, the values are measured
	// against the screen they came from: a hidden field's value is dropped and
	// an empty `required_when` field refuses the event outright, so no job can
	// be queued out of it. The browser does the same on its way out, but that
	// is a convenience for the person at the screen — THIS is the boundary,
	// and a crafted request meets it here.
	// ⚠ The same gate judges every ANSWER against the screen it came from
	// (surface_values.go): a type, an option, min/max, a PIN's length, a PDF
	// text box's rule. An answer that does not fit refuses the event in the
	// reader's words — the screen's own declarations are the rule, not the
	// browser that drew them.
	if verdict, gerr := gateSurfaceValues(req.Event, req.State, req.Data, func(in wire.ViewEventInput) (*wire.Surface, error) {
		return h.Registry.ViewEvent(r.Context(), pluginName, viewID, req.StorageID, rels, auth.UserFrom(r.Context()), pluginLang(r), in)
	}); gerr != nil {
		h.callFail(w, r, gerr)
		return
	} else if verdict.refused() {
		writeSurfaceRefused(w, pluginLang(r), verdict)
		return
	}
	s, err := h.Registry.ViewEvent(r.Context(), pluginName, viewID, req.StorageID, rels, auth.UserFrom(r.Context()), pluginLang(r),
		wire.ViewEventInput{Event: req.Event, ActionID: req.ActionID, State: req.State, Data: req.Data})
	if err != nil {
		h.callFail(w, r, err)
		return
	}
	if s.Job != nil {
		c, ok := h.authorise(w, r, pluginName, s.Job.ActionID, req.StorageID, paths, true, false, s.Job.Output)
		if !ok {
			return
		}
		h.enqueue(w, r, c, s.Job.Params)
		return
	}
	h.checkSurfaceOpen(r, s)
	markSurfaceProblems(req.Event, s, req.Data, pluginLang(r))
	writeJSON(w, http.StatusOK, map[string]any{"surface": s})
}

// ── OutputSink ─────────────────────────────────────────────────────────

func (h *AppPlugins) syncer() *protocolsync.Syncer {
	// ⚠ With the resolver: without it the row gets this moment for a date, a
	// little after the storage's own, and a page that moves the file's editing
	// session to a new folder key names a version the session does not know.
	return protocolsync.New(h.Store, h.Index, h.Thumbs, writehook.OriginPlugin).WithResolver(h.StorageResolver)
}

// Catalogue records a file the storage has and the catalogue has not seen yet
// (wasmplugin.Cataloguer): share_create's answer when a job's own input has no
// node for the link to point at.
func (h *AppPlugins) Catalogue(ctx context.Context, storageID int64, rel string) (*model.Node, error) {
	return catalogueOnDemand(ctx, h.Store, h.StorageResolver, h.syncer(), storageID, rel)
}

// errJobTenant refuses a job's result on a storage the tenant of the person
// it runs for no longer has (actorReaches).
var errJobTenant = errors.New("the storage is no longer in the tenant of the person this job runs for")

// actorReaches asks, when a job's result is written, whether the person the
// job runs for still reaches the storage it is written to (db.AccountReaches):
// the job was judged at the submit, and waits in the queue for as long as it
// waits, while the platform operator may move the storage to another tenant.
// A job with no person behind it (an app's own scheduled run) is not asked.
func (h *AppPlugins) actorReaches(ctx context.Context, actor *int64, storageID int64) bool {
	if actor == nil || *actor <= 0 {
		return true
	}
	u, err := h.Store.GetUser(ctx, *actor)
	if err != nil || u == nil {
		return false
	}
	return db.AccountReaches(ctx, h.Store, u, storageID)
}

// actorMay asks whether u may take action p on rel for an app writing there.
// App locks are writegate's to ask (the app that froze a file writes it), and
// a draft of u's own is theirs.
func (h *AppPlugins) actorMay(ctx context.Context, u *model.User, st *model.Storage, rel string, p perm.Perm) bool {
	if h.ACL == nil || (u != nil && syspath.IsDraftOf(rel, u.ID)) {
		return true
	}
	set, err := h.ACL.LoadSet(ctx, u, st)
	return err == nil && set.CanIgnoringLocks(rel, p)
}

// appBytesFor hands back what an app writes at rel. In an encrypted folder that
// is only what the person's browser encrypted: the folder may have become one
// after the job was queued or the app was opened.
func (h *AppPlugins) appBytesFor(ctx context.Context, storageID int64, rel string, r io.Reader) (io.Reader, error) {
	refusal := plaintextWriteErr(ctx, h.Store, h.StorageResolver, storageID, path.Dir(rel))
	if !errors.Is(refusal, errPlaintextIntoEncrypted) {
		return r, refusal
	}
	whole, err := plaindoor.Door{Store: h.Store, Resolve: h.StorageResolver}.Take(ctx, storageID, rel, r)
	if errors.Is(err, errUploadNotEncrypted) {
		return nil, refusal
	}
	return whole, err
}

// CommitSibling writes a new file into dir, picking a free name, and runs
// the shared post-write bookkeeping.
func (h *AppPlugins) CommitSibling(ctx context.Context, storageID int64, dir, name string, r io.Reader, size int64, actor *int64) (string, error) {
	drv, err := h.StorageResolver(storageID)
	if err != nil {
		return "", err
	}
	wr, ok := drv.(storage.Writer)
	if !ok {
		return "", errors.New("storage is not writable")
	}
	st, err := h.Store.GetStorage(ctx, storageID)
	if err != nil || st == nil {
		return "", errors.New("storage row missing")
	}
	if !h.actorReaches(ctx, actor, st.ID) {
		return "", errJobTenant
	}
	// Checked at submit; checked again here, because a job runs later and an
	// administrator may have made the storage read-only in between.
	if st.ReadOnly {
		return "", errors.New("read_only: the storage is read-only")
	}
	if dir == "." || dir == "/" {
		dir = ""
	}
	rel := strings.Trim(path.Join(dir, name), "/")
	// An app names its own output; it does not get to name it `.keepdir`,
	// put it under `.versions/`, or land it on a document another app has
	// frozen (writegate; the app holding the lock is let through).
	if err := writegate.Check(h.ACL.Locks(ctx, storageID), writegate.AppFrom(ctx), writegate.Writes(rel)); err != nil {
		return "", err
	}
	// The name is this output's from the question whether it is free until its
	// row is written: two outputs, or an output and an upload, are never given
	// the same one.
	want := rel
	rel, done, err := ops.PickName(ctx, storageID, "", func(taken ops.Taken) (string, error) {
		return ops.UniqueDest(ctx, drv, want, taken, liveRowTaken(ctx, h.Store, storageID))
	})
	if err != nil {
		return "", err
	}
	defer done()
	if err := storage.EnsureFileTarget(ctx, drv, rel); err != nil {
		return "", err
	}
	// The app chose the name, after the submit asked about the folder: the
	// person it writes for must be let add this very file (files.create here,
	// a file type their role blocks included).
	if err := h.mayCommit(ctx, actor, st, rel, perm.FilesCreate); err != nil {
		return "", err
	}
	// The name is free (UniqueDest), so this CREATES rel: an output named like
	// an encrypted folder's key file or a `.fxe` is a new encryption, judged
	// for the person the app writes for (e2e_policy_gate.go) — an interface's
	// "save as" (uiSaveNew) and a job's output alike.
	if e2epolicy.IsEncryptionName(rel) && h.E2EPolicy != nil {
		u, err := e2eActor(ctx, h.Store, st, actor)
		if err == nil {
			err = checkE2ECreate(ctx, h.E2EPolicy, u, st, rel)
		}
		if err != nil {
			return "", err
		}
	}
	if r, err = h.appBytesFor(ctx, storageID, rel, r); err != nil {
		return "", err
	}
	ctx, err = filesum.Write(ctx, wr, rel, r, size)
	if err != nil {
		return "", err
	}
	mime := ""
	if obj, err := drv.Stat(ctx, rel); err == nil {
		size, mime = obj.Size, obj.Mime
	}
	h.syncer().Write(ctx, st, rel, size, mime)
	return rel, nil
}

// mayCommit asks p on rel for the account an app's result is written for, as
// the result is written.
func (h *AppPlugins) mayCommit(ctx context.Context, actor *int64, st *model.Storage, rel string, p perm.Perm) error {
	if actor == nil || *actor <= 0 {
		return nil
	}
	u, err := h.Store.GetUser(ctx, *actor)
	if err != nil {
		return err
	}
	if !h.actorMay(ctx, u, st, rel, p) {
		return apierr.New("app_output_denied", apierr.Params{"name": path.Base(rel)}, nil)
	}
	return nil
}

// CommitVersion overwrites rel in place; the previous bytes become a version
// when versioning is on (writehook.BeforeOverwrite).
func (h *AppPlugins) CommitVersion(ctx context.Context, storageID int64, rel string, r io.Reader, size int64, actor *int64) error {
	return h.commitVersion(ctx, storageID, rel, r, size, actor, nil, nil)
}

// commitVersion is CommitVersion under a condition (writehook.Still), with
// landed called once the file is the new one and before the next write of it
// may begin. Both may be nil.
func (h *AppPlugins) commitVersion(ctx context.Context, storageID int64, rel string, r io.Reader, size int64, actor *int64, still writehook.Still, landed func()) error {
	drv, err := h.StorageResolver(storageID)
	if err != nil {
		return err
	}
	wr, ok := drv.(storage.Writer)
	if !ok {
		return errors.New("storage is not writable")
	}
	st, err := h.Store.GetStorage(ctx, storageID)
	if err != nil || st == nil {
		return errors.New("storage row missing")
	}
	if !h.actorReaches(ctx, actor, st.ID) {
		return errJobTenant
	}
	rel = strings.Trim(rel, "/")
	// ⚠⚠ The signing app writes the signed document over the file it froze —
	// that is what the freeze is for, and writegate lets the lock holder
	// through (the job runner tells it who is writing, WithApp). Another
	// app's output landing on it is refused, whoever queued the job.
	//
	// An app's editor may also be working on a DRAFT (issue #71): a new
	// document of a type the app edits lives in its owner's drafts area until
	// its first save, and a new version of it is that person's own save
	// (syspath.OwnDraft) — for the person who queued the job, nobody else.
	// And the desktop's "open with filex" working copy (filex 0.57: its
	// office documents open in the office editor app when no Document
	// Server is set): `.filex-open/<session>-<name>` takes an editor's save
	// as it takes the Document Server's (syspath.SaveVerb).
	var person int64
	if actor != nil {
		person = *actor
	}
	if err := writegate.Check(h.ACL.Locks(ctx, storageID), writegate.AppFrom(ctx),
		writegate.Writes(rel).As(syspath.SaveVerb(rel)).By(person)); err != nil {
		return err
	}
	if err := h.mayCommit(ctx, actor, st, rel, perm.FilesModify); err != nil {
		return err
	}
	if err := storage.EnsureFileTarget(ctx, drv, rel); err != nil {
		return err
	}
	if r, err = h.appBytesFor(ctx, storageID, rel, r); err != nil {
		return err
	}
	var conditions []writehook.Still
	if still != nil {
		conditions = append(conditions, still)
	}
	done, err := writehook.Overwrite(ctx, storageID, rel, conditions...)
	if err != nil {
		return err
	}
	defer done()
	ctx, err = filesum.Write(ctx, wr, rel, r, size)
	if err != nil {
		return err
	}
	mime := ""
	if obj, err := drv.Stat(ctx, rel); err == nil {
		size, mime = obj.Size, obj.Mime
	}
	h.syncer().Write(ctx, st, rel, size, mime)
	if landed != nil {
		landed()
	}
	return nil
}

func jsonString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func parseInt64(s string) (int64, error) {
	var n int64
	_, err := jsonNumber(s, &n)
	return n, err
}

func jsonNumber(s string, n *int64) (bool, error) {
	if strings.TrimSpace(s) == "" {
		return false, nil
	}
	return true, json.Unmarshal([]byte(strings.TrimSpace(s)), n)
}

// checkSurfaceOpen decides whether a surface's `open` may be shown to this
// caller. A screen can name any path it likes; a person may only be sent to
// a file they could have opened themselves, so the path is resolved and run
// through the ACL here, where the caller is known. A path that does not pass
// simply loses its link — the screen still draws, it just does not offer to
// go somewhere the person has no business being. A `root:` token opens
// nothing outside its root, so a link there is dropped too (filex #154).
func (h *AppPlugins) checkSurfaceOpen(r *http.Request, s *wire.Surface) {
	if s == nil || s.Open == nil {
		return
	}
	storageID, rels, err := h.resolvePaths(r.Context(), 0, []string{s.Open.Path})
	if err != nil || len(rels) != 1 {
		s.Open = nil
		return
	}
	if !rootAllows(r.Context(), h.Store, storageID, rels[0]) || !ownsStorageQuiet(r, storageID) ||
		!aclAllowID(r.Context(), h.ACL, h.Store, storageID, rels[0], acl.LevelViewer) {
		s.Open = nil
	}
}

// appUserPermOK asks one of the app's own user permissions (manifest
// `user_permissions`, named by an action's or a view's `requires`) for the
// caller — app.<app>.<id>, decided by perm.Result.AppAllowed: the person's
// exception, their custom role, the built-in role, then the app's default.
// On refusal it has written the 403, shaped like every permission refusal
// (error, permission, source, message).
//
// ⚠ Asked on EVERY door that starts the app's work for a person: a menu run,
// a screen opened, a screen's event, a job a screen queues. A door that
// forgets it is how "Request signatures" stays usable to a role it was taken
// from.
func (h *AppPlugins) appUserPermOK(w http.ResponseWriter, r *http.Request, p *wasmplugin.Installed, id string) bool {
	if id == "" || h.ACL == nil || p == nil || p.Manifest == nil {
		return true
	}
	up, ok := p.Manifest.UserPermission(id)
	if !ok {
		// Validated at install; a row that names an undeclared one refuses.
		writeError(w, r, http.StatusForbidden, "permission_denied", nil)
		return false
	}
	res, err := h.ACL.Perms(r.Context(), auth.UserFrom(r.Context()))
	if err != nil || res == nil {
		writeErrorSaid(w, r, http.StatusForbidden, "forbidden", "permission_denied", nil)
		return false
	}
	key, allowed, src := appPermHeld(res, p, up)
	if allowed {
		return true
	}
	lang := langOf(r)
	writeJSON(w, http.StatusForbidden, map[string]any{
		"error":      "permission_denied",
		"permission": key,
		"source":     src,
		"message": srvtext.Text(lang, "server.perm.app_denied", srvtext.Vars{
			"permission": up.Label.Get(lang),
			"app":        p.Manifest.Label.Get(lang),
		}),
	})
	return false
}

// appPermHeld is THE decision on one of an app's user permissions for the
// account whose resolved permissions are res: app.<app>.<id>, by
// perm.Result.AppAllowed with the manifest's default. The door
// (appUserPermOK) and what the app is told about the person (heldAppPerms,
// wire.Actor.Permissions) both ask it, so an app is never told "you may" by a
// list the door disagrees with.
func appPermHeld(res *perm.Result, p *wasmplugin.Installed, up wire.UserPermission) (key string, allowed bool, src perm.Source) {
	key = perm.AppKey(p.Manifest.Name, up.ID)
	allowed, src = res.AppAllowed(key, perm.AppDefault(up.Default))
	return key, allowed, src
}

// heldAppPerms answers wire.Actor.Permissions (Registry.SetHeldPermissions):
// the ids of p's user_permissions u holds, each decided by appPermHeld — the
// door's own question. It mirrors appUserPermOK where that one decides
// without asking: with no ACL wired every door lets them through, so all are
// held; when u's permissions cannot be read every door refuses, so none is.
func (h *AppPlugins) heldAppPerms(ctx context.Context, u *model.User, p *wasmplugin.Installed) []string {
	if u == nil || p == nil || p.Manifest == nil || len(p.Manifest.UserPermissions) == 0 {
		return nil
	}
	var res *perm.Result
	if h.ACL != nil {
		got, err := h.ACL.Perms(ctx, u)
		if err != nil || got == nil {
			return nil
		}
		res = got
	}
	out := make([]string, 0, len(p.Manifest.UserPermissions))
	for _, up := range p.Manifest.UserPermissions {
		if res != nil {
			if _, ok, _ := appPermHeld(res, p, up); !ok {
				continue
			}
		}
		out = append(out, up.ID)
	}
	return out
}
