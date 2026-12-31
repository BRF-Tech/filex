package wasmplugin

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── An app's viewer on a share link (/s/<token>, filex 0.63) ─────────────
//
// A share link's visitor is nobody: no account, no session, often not even a
// person the sharer knows. An app's viewer may still open the shared file
// for them (a video player is the reason) under rules that are narrower than
// a signed-in screen's on every axis:
//
//   - ⚠⚠ The ADMINISTRATOR decides, per app: "Run on share links", OFF by
//     default, kept as an instance setting (shareLinksKey) and never read
//     from the manifest. An app cannot ask for it, an update that widens
//     what its viewers open is off on links until it is approved again
//     (shareApproval), and removing the app removes it - or the removal
//     stops before anything goes.
//   - Only `viewer` views with an interface of their own and no app user
//     permission (shareViewers): there is no person to hold one.
//   - Only the shared file, by the link's own rules - the handlers'
//     (handlers/public_app.go): the PIN, the expiry, the creator who may
//     still download it, a folder link's member rule - asked at every call.
//   - The scope is read-only and narrow (shareHostFns): read the file, probe
//     it, open and watch stream sessions, read the settings. No state, no
//     data, no files written, no locks, no notifications or mail, no network,
//     no jobs, no links, no engines run.
//   - Its stream sessions belong to the LINK (and the page visit that opened
//     them), not to a person: one transcode and mediaShareSessions sessions
//     per link at most, every link together in a pool of its own (half the
//     server's transcodes, mediaLinkSessions sessions) so visitors cannot
//     take what the people signed in need, and they end when the link stops
//     serving the file (asked every 30 seconds, and at once on a revoke or a
//     delete: EndShareMedia) or the file changes.
//   - ⚠ A link with a download limit does not stream at all (link_capped):
//     a stream address serves the file for hours, as often as it is asked,
//     and would make one download as many as a visitor likes.
//   - At most shareCallsPerLink calls of one link run at a time: a link handed
//     to a crowd does not take the app's every slot.
//
// docs/APP-PLUGINS-API.md → On share links.

// shareLinksKey is the instance setting holding an app's "Run on share
// links": what was approved (shareApproval, "on:{…}"), or absent / anything
// else for off. App names have no dot, so the key of one app is never the
// prefix of another's.
func shareLinksKey(app string) string { return "appplugin." + app + ".share_links" }

// shareHostFns are the host functions a share link's viewer may reach.
var shareHostFns = map[string]bool{
	"file_open": true, "file_read": true, "file_close": true, "file_read_at": true,
	"settings_get": true, "engine_available": true,
	"media_capabilities": true, "media_probe": true,
	"media_stream_open": true, "media_stream_state": true, "media_stream_close": true,
}

// shareDenied is the one sentence a share link's viewer is refused with.
const shareDenied = "on a share link an app reads the shared file and plays it, and nothing else"

// shareCallsPerLink is how many calls of one link's viewers run at once.
const shareCallsPerLink = 2

// ErrCodeNoShareViewer: "Run on share links" asked of an app that has no
// view that could run there.
const ErrCodeNoShareViewer = "no_share_viewer"

// shareScope is what a call on a share link knows about the link.
type shareScope struct {
	id    int64
	visit string
	alive func(ctx context.Context, rel string) bool
	claim func(ctx context.Context) bool
	// capped: the link hands the file out a set number of times (a download
	// limit). It does not stream (hfMediaStreamOpen: link_capped).
	capped bool
}

type shareCallState struct {
	mu       sync.Mutex
	inflight map[int64]int
}

// enter takes one of a link's call slots; false when they are all taken.
func (s *shareCallState) enter(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight == nil {
		s.inflight = map[int64]int{}
	}
	if s.inflight[id] >= shareCallsPerLink {
		return false
	}
	s.inflight[id]++
	return true
}

func (s *shareCallState) leave(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight[id] <= 1 {
		delete(s.inflight, id)
		return
	}
	s.inflight[id]--
}

// shareViewers are p's views that may run on a share link.
func shareViewers(p *Installed) []*wire.View {
	if p == nil {
		return nil
	}
	var out []*wire.View
	for i := range p.Manifest.Views {
		v := &p.Manifest.Views[i]
		if v.Placement == "viewer" && v.UI != "" && v.Requires == "" {
			out = append(out, v)
		}
	}
	return out
}

// shareLinksOn reports whether p's administrator let it run on share links
// for what its viewers open now. Any error reading the setting is "off".
//
// ⚠ The setting keeps what the administrator approved: every share viewer
// and the kinds of file it opened then (shareApproval). A version whose
// viewers open more - a new viewer, a new extension or media type - is off
// on links until an administrator turns it on again for it; one that opens
// less stays on. Up to the first 0.63 candidates the setting was "1", and an
// update that widened `applies` handed visitors' files of every new kind to
// the app without anybody approving it.
func (r *Registry) shareLinksOn(ctx context.Context, p *Installed) bool {
	if p == nil || p.Row == nil || r.opts.Store == nil || len(shareViewers(p)) == 0 {
		return false
	}
	v, err := r.opts.Store.GetSetting(ctx, shareLinksKey(p.Row.Name))
	if err != nil {
		return false
	}
	approved, ok := parseShareApproval(v)
	return ok && approved.covers(shareApprovalOf(p))
}

// shareApproval is what "Run on share links" was approved for: per share
// viewer, the kinds of file it opens ("ext:mp4", "mime:video/*").
type shareApproval map[string][]string

// shareApprovalPrefix starts a stored approval; anything else is off.
const shareApprovalPrefix = "on:"

// shareApprovalOf is what p's share viewers open now.
func shareApprovalOf(p *Installed) shareApproval {
	a := shareApproval{}
	for _, v := range shareViewers(p) {
		kinds := []string{}
		for _, e := range v.Applies.Ext {
			kinds = append(kinds, "ext:"+strings.ToLower(strings.TrimSpace(e)))
		}
		for _, m := range v.Applies.Mime {
			kinds = append(kinds, "mime:"+strings.ToLower(strings.TrimSpace(m)))
		}
		sort.Strings(kinds)
		a[v.ID] = kinds
	}
	return a
}

func (a shareApproval) String() string {
	b, _ := json.Marshal(map[string][]string(a))
	return shareApprovalPrefix + string(b)
}

func parseShareApproval(v string) (shareApproval, bool) {
	raw, ok := strings.CutPrefix(v, shareApprovalPrefix)
	if !ok {
		return nil, false
	}
	var a shareApproval
	if err := json.Unmarshal([]byte(raw), &a); err != nil || a == nil {
		return nil, false
	}
	return a, true
}

// covers reports whether every viewer of now, and every kind it opens, was
// approved.
func (a shareApproval) covers(now shareApproval) bool {
	for id, kinds := range now {
		had, ok := a[id]
		if !ok {
			return false
		}
		set := map[string]bool{}
		for _, k := range had {
			set[k] = true
		}
		for _, k := range kinds {
			if !set[k] {
				return false
			}
		}
	}
	return true
}

// shareLinksOnName is shareLinksOn for the app of that name, if it runs.
func (r *Registry) shareLinksOnName(ctx context.Context, app string) bool {
	p, ok := r.ByName(app)
	return ok && r.shareLinksOn(ctx, p)
}

// ShareLinksAnswer is GET/PUT /api/admin/app-plugins/{id}/share-links.
type ShareLinksAnswer struct {
	Enabled bool `json:"enabled"`
	// Viewers are the ids of the views that would run on a link. Empty: the
	// app has none, and the switch cannot be turned on.
	Viewers []string `json:"viewers"`
}

// ShareLinks answers an app's "Run on share links".
func (r *Registry) ShareLinks(ctx context.Context, id int64) (*ShareLinksAnswer, error) {
	p, ok := r.ByID(id)
	if !ok {
		return nil, installErr(ErrCodeNotFound, "no such plugin")
	}
	ans := &ShareLinksAnswer{Enabled: r.shareLinksOn(ctx, p), Viewers: []string{}}
	for _, v := range shareViewers(p) {
		ans.Viewers = append(ans.Viewers, v.ID)
	}
	return ans, nil
}

// PutShareLinks turns an app's "Run on share links" on or off. Off ends at
// once every stream session its viewers hold on links.
func (r *Registry) PutShareLinks(ctx context.Context, id int64, on bool) (*ShareLinksAnswer, error) {
	p, ok := r.ByID(id)
	if !ok {
		return nil, installErr(ErrCodeNotFound, "no such plugin")
	}
	if r.opts.Demo {
		return nil, installErr(ErrCodeDemo, "app plugins cannot be changed on the demo instance")
	}
	if on && len(shareViewers(p)) == 0 {
		return nil, installErr(ErrCodeNoShareViewer, "this app has no viewer that could open a file on a share link")
	}
	v := ""
	if on {
		v = shareApprovalOf(p).String()
	}
	if err := r.opts.Store.UpsertSetting(ctx, shareLinksKey(p.Row.Name), v); err != nil {
		return nil, err
	}
	if on {
		p.log("info", "may open shared files on share links (an administrator turned it on)")
	} else {
		p.log("info", "no longer opens files on share links")
		r.media().endShare(0, p.Row.Name)
	}
	r.appsChanged()
	return r.ShareLinks(ctx, id)
}

// ShareViewers are the viewers that may open a file on a share link: of the
// running apps whose administrator turned "Run on share links" on, the views
// shareViewers names, in the order ActionsFor lists views.
func (r *Registry) ShareViewers(ctx context.Context, sh *model.Share) []ViewRow {
	out := []ViewRow{}
	for _, p := range r.All() {
		if state, _ := p.State(); state != StateRunning || !r.shareLinksOn(ctx, p) || !r.RunsOnLink(ctx, p, sh) {
			continue
		}
		for _, v := range shareViewers(p) {
			ui := r.uiRef(p, v)
			if ui == nil {
				continue
			}
			out = append(out, ViewRow{Plugin: p.Row.Name, ID: v.ID, Placement: v.Placement, Label: v.Label, Icon: p.Manifest.Icon, Applies: v.Applies, UI: ui})
		}
	}
	return out
}

// ShareView is the app and view a share link's viewer names, when it may run
// there: the app runs - for sh's tenant too, when sh is given - the
// administrator let it, the view is one of shareViewers. One answer (CodeUnsupported) for every other case.
func (r *Registry) ShareView(ctx context.Context, sh *model.Share, plugin, view string) (*Installed, *wire.View, error) {
	p, ok := r.ByName(plugin)
	if ok {
		if state, _ := p.State(); state == StateRunning && r.shareLinksOn(ctx, p) && r.RunsOnLink(ctx, p, sh) {
			for _, v := range shareViewers(p) {
				if v.ID == view {
					return p, v, nil
				}
			}
		}
	}
	return nil, nil, &CallError{Code: CodeUnsupported, Message: "no such viewer on share links"}
}

// ShareViewOpens reports whether viewer v opens a file of this name and
// media type: one of its extensions, or its media types (exact, or a family
// such as video/*). A link's viewer is handed only the kinds it names - the
// explorer offers it nothing else, and a crafted request on another file of
// a folder link is no different.
func ShareViewOpens(v *wire.View, name, mime string) bool {
	if v == nil {
		return false
	}
	if i := strings.LastIndexByte(name, '.'); i > 0 && i < len(name)-1 {
		ext := strings.ToLower(name[i+1:])
		for _, e := range v.Applies.Ext {
			if strings.ToLower(e) == ext {
				return true
			}
		}
	}
	mime = strings.ToLower(strings.TrimSpace(strings.SplitN(mime, ";", 2)[0]))
	if mime == "" {
		return false
	}
	for _, m := range v.Applies.Mime {
		m = strings.ToLower(m)
		if m == mime || (strings.HasSuffix(m, "/*") && strings.HasPrefix(mime, strings.TrimSuffix(m, "*"))) {
			return true
		}
	}
	return false
}

// ShareFile is the file a share link's viewer opens.
type ShareFile struct {
	// Rel is the storage-relative path: the host's, never told.
	Rel string
	// Shown is the path the app is told: relative to the link's root, the
	// file's name for a one-file link.
	Shown string
	Size  int64
	Mime  string
}

// ShareCall is one call of a share link's viewer, as the public door judged
// it (handlers/public_app.go).
type ShareCall struct {
	// ShareID is the link; Visit tells apart the page visits of one link
	// (filex's own share page makes it, at random): a stream session is
	// replaced only by one of the same visit, and is the visit's to watch
	// and close.
	ShareID int64
	Visit   string
	// TenantID is the link's tenant (model.Share.TenantID): whose settings
	// the viewer reads, and whose switch stops it. 0: its storage's.
	TenantID  int64
	StorageID int64
	File      ShareFile
	Locale    string
	// Alive asks again whether the link still serves the file at rel: its
	// expiry, its PIN, its creator, its member rule, no download limit set
	// since. A stream session asks it every 30 seconds and ends when it
	// answers false.
	Alive func(ctx context.Context, rel string) bool
	// Claim counts a stream session in the link's downloads; false when the
	// link has none left.
	Claim func(ctx context.Context) bool
	// Capped: the link hands the file out a set number of times. It does
	// not stream (wire.ErrLinkCapped).
	Capped bool
}

// ShareUICall runs `ui_call` for a share link's viewer, on the shared file,
// in the share scope (shareHostFns).
func (r *Registry) ShareUICall(ctx context.Context, plugin, view string, sc ShareCall, method string, params json.RawMessage) (json.RawMessage, error) {
	// The link's tenant is asked by the call itself (Compiled.Call).
	if _, _, err := r.ShareView(ctx, nil, plugin, view); err != nil {
		return nil, err
	}
	p, method, err := r.uiCallTarget(ctx, plugin, view, method)
	if err != nil {
		return nil, err
	}
	if sc.ShareID <= 0 {
		return nil, &CallError{Code: CodeRefused, Message: "no share link"}
	}
	if !r.shareCalls.enter(sc.ShareID) {
		return nil, &CallError{Code: CodeBusy, Message: "this link's viewer is answering other calls"}
	}
	defer r.shareCalls.leave(sc.ShareID)
	release, err := p.enterCall(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	c, err := p.running()
	if err != nil {
		return nil, err
	}
	// No actor, no storage name (an input is told by its place in the link),
	// read-only: a visitor's scope.
	scope, err := newScope(p, r, "", sc.StorageID, r.storageDriver(sc.StorageID), nil, sc.Locale, false)
	if err != nil {
		return nil, err
	}
	defer scope.Close()
	if sc.TenantID > 0 {
		scope.setTenant(r.tenantKey(ctx, sc.TenantID))
	}
	scope.share = &shareScope{id: sc.ShareID, visit: sc.Visit, alive: sc.Alive, claim: sc.Claim, capped: sc.Capped}
	ref := scope.AddInput(sc.File.Rel, sc.File.Size, sc.File.Mime)
	scope.mu.Lock()
	scope.files[ref.Ref].Shown = sc.File.Shown
	scope.mu.Unlock()
	in := wire.UICallInput{ViewID: view, Method: method, Params: params,
		Context: wire.CallContext{Inputs: scope.Inputs(), Locale: sc.Locale, Settings: scope.settings(ctx), Engines: r.enginesFor(ctx, p), Link: true}}
	return r.callUI(ctx, c, scope, in, sc.Locale)
}

// storageDriver is the driver of a storage, nil when there is none.
func (r *Registry) storageDriver(storageID int64) storage.Driver {
	if storageID <= 0 || r.opts.StorageResolver == nil {
		return nil
	}
	drv, err := r.opts.StorageResolver(storageID)
	if err != nil {
		return nil
	}
	return drv
}

// EndShareMedia ends the stream sessions a share link's visitors hold: the
// link was revoked, deleted or changed. Safe for any link, and when nothing
// streams; the 30-second check would end them too, this does it now.
func (r *Registry) EndShareMedia(shareID int64) {
	if r == nil || shareID <= 0 {
		return
	}
	r.media().endShare(shareID, "")
}
