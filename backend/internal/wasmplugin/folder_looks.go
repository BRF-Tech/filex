package wasmplugin

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/folderlook"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── How folders look (folder_look_get / folder_look_set, `folders:look`) ─
//
// docs/APP-PLUGINS-API.md → "Folder appearance"; docs/thumbnails.md. An app
// sets a folder's colour and icon; filex keeps it (folder_looks, migration
// 00144) and draws it in every view. Two appearances per folder:
//
//   - `mine`: the person's own, seen by them only and drawn over the team's.
//     Anybody who sees the folder may set their own.
//   - `team`: the tenant's, seen by everybody there who sees the folder.
//     Setting it needs EDITOR on the folder, asked again here at the call,
//     not only at the door: the action's min_role says what is offered, this
//     says what is done.
//
// A read-only storage is no obstacle: nothing is written to it (the team-tag
// rule, handlers/tags.go). The input must be a FOLDER the job (or the screen)
// was opened on; an encrypted folder never reaches here (the app door refuses
// encrypted inputs, refuseEncryptedAtDoor).

// The two appearances an app names.
const (
	lookMine = "mine"
	lookTeam = "team"
)

// lookAnswer is one appearance as the app is told it.
type lookAnswer struct {
	Color   string `json:"color"`
	Icon    string `json:"icon"`
	IconURL string `json:"icon_url,omitempty"`
}

// lookFolder resolves ref to the folder's catalogue row, or the in-band
// refusal: not this call's, not a folder, or not catalogued yet.
func (s *Scope) lookFolder(ctx context.Context, ref string) (*scopeFile, *model.Node, error) {
	if s.actor == nil || s.actor.ID <= 0 {
		return nil, nil, hostErr(wire.ErrPermissionDenied, "a folder's appearance is set for a person; this call has none")
	}
	f, ok := s.file(ref)
	if !ok || f.Rel == "" {
		return nil, nil, hostErr(wire.ErrNotFound, "no such input ref")
	}
	rel := strings.Trim(f.Rel, "/")
	if rel == "" {
		return nil, nil, hostErr(wire.ErrInvalid, "the storage itself has no appearance")
	}
	if s.reg.opts.Store == nil {
		return nil, nil, hostErr(wire.ErrUnavailable, "no catalogue")
	}
	n, err := s.reg.opts.Store.GetNodeByPath(ctx, s.storageID, pathkey.Hash(s.storageID, "/"+rel))
	if err != nil || n == nil {
		return nil, nil, hostErr(wire.ErrNotFound, "the folder is not in the catalogue yet; open it once and try again")
	}
	if n.Type != model.NodeTypeDirectory {
		return nil, nil, hostErr(wire.ErrInvalid, "only a folder has an appearance")
	}
	// Seen, asked again now (a grant may have gone since the door).
	set := s.reg.actorSet(ctx, s.actor, s.storageID)
	if set == nil || !set.CanSee(rel) {
		return nil, nil, hostErr(wire.ErrPermissionDenied, "this person cannot see the folder")
	}
	return f, n, nil
}

// lookTenant is the tenant an appearance written by this call belongs to, the
// team-tag rule (handlers/tags.go teamTenantFor): the person's own tenant when
// they are in one; otherwise the storage's tenant, else 0.
func (s *Scope) lookTenant(ctx context.Context) int64 {
	if t, err := s.dataTenant(ctx); err == nil && t > 0 {
		return t
	}
	if id, ok, err := s.reg.opts.Store.GetProviderIDForStorage(ctx, s.storageID); err == nil && ok {
		return id
	}
	return 0
}

// hfFolderLookGet: folder_look_get {ref} → {team, mine, can_set_team}. In a
// job and in a screen's events, so the app's dialog starts from what is there.
func hfFolderLookGet(ctx context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req struct {
		Ref string `json:"ref"`
	}
	if err := json.Unmarshal(in, &req); err != nil || req.Ref == "" {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	f, n, err := s.lookFolder(ctx, req.Ref)
	if err != nil {
		return nil, err
	}
	tenant := s.lookTenant(ctx)
	rows, err := s.reg.opts.Store.FolderLooksOf(ctx, []int64{n.ID}, s.actor.ID, []int64{tenant, 0})
	if err != nil {
		return nil, hostErr(wire.ErrUnavailable, "folder look: "+err.Error())
	}
	pick := func(owner int64) *lookAnswer {
		var best *model.FolderLookRow
		for i := range rows {
			r := &rows[i]
			if r.OwnerID != owner {
				continue
			}
			if best == nil || (r.TenantID == tenant && best.TenantID != tenant) {
				best = r
			}
		}
		if best == nil {
			return nil
		}
		d := folderlook.Drawn(*best)
		if d.Color == "" && d.Icon == "" {
			return nil
		}
		return &lookAnswer{Color: d.Color, Icon: d.Icon, IconURL: d.IconURL}
	}
	return map[string]any{
		"team":         pick(0),
		"mine":         pick(s.actor.ID),
		"can_set_team": s.reg.actorHoldsEditor(ctx, s.actor, s.storageID, f.Rel, s.plugin.Row.ID),
	}, nil
}

// hfFolderLookSet: folder_look_set {ref, scope: mine|team, color, icon, svg}
// → {look}. Jobs only. An empty colour, icon and svg is "back to default" for
// that one appearance. `svg` is the markup of the person's own icon; it is
// judged by folderlook.ValidateSVG and refused whole, with its code, when
// anything in it is outside the list.
func hfFolderLookSet(ctx context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req struct {
		Ref   string `json:"ref"`
		Scope string `json:"scope"`
		Color string `json:"color"`
		Icon  string `json:"icon"`
		SVG   string `json:"svg"`
	}
	if err := json.Unmarshal(in, &req); err != nil || req.Ref == "" {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	if !s.writable {
		return nil, hostErr(wire.ErrPermissionDenied, "a folder's appearance is set by a job")
	}
	scope := req.Scope
	if scope == "" {
		scope = lookMine
	}
	if scope != lookMine && scope != lookTeam {
		return nil, hostErr(wire.ErrInvalid, "scope is mine or team")
	}
	f, n, err := s.lookFolder(ctx, req.Ref)
	if err != nil {
		return nil, err
	}
	owner := s.actor.ID
	if scope == lookTeam {
		if !s.reg.actorHoldsEditor(ctx, s.actor, s.storageID, f.Rel, s.plugin.Row.ID) {
			return nil, hostErr(wire.ErrPermissionDenied, "changing the team's appearance needs edit permission on the folder")
		}
		owner = 0
	}
	if len(req.SVG) > folderlook.MaxSVGBytes {
		return nil, hostErr(wire.ErrTooLarge, folderlook.SVGTooLarge+": the limit is "+strconv.Itoa(folderlook.MaxSVGBytes)+" bytes")
	}
	tenant := s.lookTenant(ctx)
	look, err := folderlook.Apply(ctx, s.reg.opts.Store, folderlook.Write{
		NodeID: n.ID, Tenant: tenant, Owner: owner,
		Color: req.Color, Icon: req.Icon, SVG: []byte(req.SVG),
		App: s.plugin.Row.Name, SetBy: s.actor.ID,
	}, time.Now())
	if err != nil {
		var p *folderlook.Problem
		if errors.As(err, &p) {
			return nil, hostErr(wire.ErrInvalid, p.Error())
		}
		return nil, hostErr(wire.ErrUnavailable, "folder look: "+err.Error())
	}
	actorID := s.actor.ID
	_ = s.reg.opts.Store.InsertAuditEntry(context.WithoutCancel(ctx), &model.AuditEntry{
		UserID: &actorID, Action: "app_plugin.folder_look_set", TargetType: "node",
		TargetID: strconv.FormatInt(n.ID, 10),
		Metadata: map[string]any{
			"plugin": s.plugin.Row.Name, "scope": scope, "tenant": tenant,
			"color": look.Color, "icon": look.Icon,
		},
	})
	s.reg.folderLookChanged(s.storageID, f.Rel)
	var out *lookAnswer
	if look.Color != "" || look.Icon != "" {
		out = &lookAnswer{Color: look.Color, Icon: look.Icon, IconURL: look.IconURL}
	}
	return map[string]any{"scope": scope, "look": out}, nil
}

// lookHook is told of every appearance written, so open explorers reload
// the folder's parent (a derived change; wired in api/routes.go).
type lookHookFn = func(storageID int64, rel string)

// OnFolderLook sets the hook folderLookChanged calls.
func (r *Registry) OnFolderLook(fn func(storageID int64, rel string)) {
	if fn == nil {
		r.lookHook.Store(nil)
		return
	}
	h := lookHookFn(fn)
	r.lookHook.Store(&h)
}

func (r *Registry) folderLookChanged(storageID int64, rel string) {
	if h := r.lookHook.Load(); h != nil {
		(*h)(storageID, rel)
	}
}
