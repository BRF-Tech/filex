package plugintest

import (
	"strconv"

	"github.com/brf-tech/filex/backend/pkg/pluginkit"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/folderlook"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── How folders look (folders:look) ────────────────────────────────────
//
// The fake keeps each folder input's two appearances (`mine`, `team`) and
// answers folder_look_get/set with the real rules: the permission, jobs only
// for a write, a folder input only, edit permission for the team's
// (FolderViewer turns it off), and the same colour, icon and SVG checks the
// server makes (pkg/pluginkit/folderlook), so a value the kit accepts is one
// filex accepts.

type lookBook struct {
	looks   map[string]map[string]pluginkit.FolderLook // ref → scope → look
	uploads map[string]bool                            // sha256 of SVGs kept
	viewer  bool
}

func (h *Host) lookBookLocked() *lookBook {
	if h.lookBook == nil {
		h.lookBook = &lookBook{looks: map[string]map[string]pluginkit.FolderLook{}, uploads: map[string]bool{}}
	}
	return h.lookBook
}

// FolderViewer makes the person a VIEWER of every folder input: their own
// appearance may still be set, the team's is refused and can_set_team is
// false. The default is an editor.
func (h *Host) FolderViewer(viewer bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lookBookLocked().viewer = viewer
}

// FolderLookOf answers what a folder input carries now for one scope
// (pluginkit.LookMine / LookTeam), nil for none: what a test asserts on.
func (h *Host) FolderLookOf(ref, scope string) *pluginkit.FolderLook {
	h.mu.Lock()
	defer h.mu.Unlock()
	l, ok := h.lookBookLocked().looks[ref][scope]
	if !ok {
		return nil
	}
	return &l
}

func (h *Host) lookFolderLocked(ref string) error {
	if err := h.need("folders:look"); err != nil {
		return err
	}
	f, ok := h.files[ref]
	if !ok || f.output || f.asset {
		return hostErr(wire.ErrNotFound, "no such input ref")
	}
	if !f.dir {
		return hostErr(wire.ErrInvalid, "only a folder has an appearance")
	}
	return nil
}

// FolderLookGet reads a folder input's appearances.
func (h *Host) FolderLookGet(ref string) (*pluginkit.FolderLooks, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.lookFolderLocked(ref); err != nil {
		return nil, err
	}
	b := h.lookBookLocked()
	out := &pluginkit.FolderLooks{CanSetTeam: !b.viewer}
	if l, ok := b.looks[ref][pluginkit.LookTeam]; ok {
		out.Team = &l
	}
	if l, ok := b.looks[ref][pluginkit.LookMine]; ok {
		out.Mine = &l
	}
	return out, nil
}

// FolderLookSet writes one appearance of a folder input; jobs only.
func (h *Host) FolderLookSet(ref string, c pluginkit.FolderLookChange) (*pluginkit.FolderLook, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.lookFolderLocked(ref); err != nil {
		return nil, err
	}
	if err := h.needJob("a folder's appearance is set"); err != nil {
		return nil, err
	}
	b := h.lookBookLocked()
	scope := c.Scope
	if scope == "" {
		scope = pluginkit.LookMine
	}
	if scope != pluginkit.LookMine && scope != pluginkit.LookTeam {
		return nil, hostErr(wire.ErrInvalid, "scope is mine or team")
	}
	if scope == pluginkit.LookTeam && b.viewer {
		return nil, hostErr(wire.ErrPermissionDenied, "changing the team's appearance needs edit permission on the folder")
	}
	color, ok := folderlook.NormalizeColor(c.Color)
	if !ok {
		return nil, hostErr(wire.ErrInvalid, "bad_color: a colour is #rrggbb")
	}
	icon := ""
	if c.SVG != "" {
		if len(c.SVG) > folderlook.MaxSVGBytes {
			return nil, hostErr(wire.ErrTooLarge, folderlook.SVGTooLarge+": the limit is "+strconv.Itoa(folderlook.MaxSVGBytes)+" bytes")
		}
		if err := folderlook.ValidateSVG([]byte(c.SVG)); err != nil {
			return nil, hostErr(wire.ErrInvalid, err.Error())
		}
		sha := folderlook.HashSVG([]byte(c.SVG))
		b.uploads[sha] = true
		icon = folderlook.SVGPrefix + sha
	} else {
		kind, v, ok := folderlook.ParseIcon(c.Icon)
		if !ok || (kind == folderlook.IconSVG && !b.uploads[v]) {
			return nil, hostErr(wire.ErrInvalid, "bad_icon: an icon is one of filex's emblems or an uploaded SVG")
		}
		icon = c.Icon
	}
	if b.looks[ref] == nil {
		b.looks[ref] = map[string]pluginkit.FolderLook{}
	}
	if color == "" && icon == "" {
		delete(b.looks[ref], scope)
		return nil, nil
	}
	l := pluginkit.FolderLook{Color: color, Icon: icon}
	b.looks[ref][scope] = l
	return &l, nil
}
