// Package folderlook is how a folder may be drawn (filex 0.66, GitHub #157;
// docs/thumbnails.md "Folder appearance"), the server's half: which
// appearance a reader is shown (Pick), where its picture is served (IconURL)
// and how a change is written (Apply). What a colour and an icon may be, the
// emblems and the SVG gate are the public half, pkg/pluginkit/folderlook.
//
// The rows live in folder_looks (migration 00144, db.FolderLookSQL); the
// readers are the listings (handlers/folder_looks.go) and the writers are
// apps holding `folders:look` (wasmplugin, folder_look_set). Nothing here
// touches a storage: an appearance is catalogue metadata, never a byte in the
// folder.
package folderlook

import (
	"strconv"

	"github.com/brf-tech/filex/backend/internal/model"
	fl "github.com/brf-tech/filex/backend/pkg/pluginkit/folderlook"
)

// What a colour and an icon may be, the emblems and the SVG gate are the
// public half (pkg/pluginkit/folderlook), so an app can check a value before
// it asks; they are named here too, so the server's callers read one package.
const (
	SVGPrefix    = fl.SVGPrefix
	MaxSVGBytes  = fl.MaxSVGBytes
	SVGTooLarge  = fl.SVGTooLarge
	SVGMalformed = fl.SVGMalformed
	IconNone     = fl.IconNone
	IconEmblem   = fl.IconEmblem
	IconSVG      = fl.IconSVG
)

var (
	NormalizeColor = fl.NormalizeColor
	ParseIcon      = fl.ParseIcon
	HashSVG        = fl.HashSVG
	ValidateSVG    = fl.ValidateSVG
	EmblemSVG      = fl.EmblemSVG
	EmblemVersion  = fl.EmblemVersion
	IsEmblem       = fl.IsEmblem
)

// SVGError is the public gate's refusal.
type SVGError = fl.SVGError

// The served paths, root-relative like `thumb_url` (the explorer resolves
// them under its API base and fetches them with its own credentials:
// packages/core composables/useLookIcons).
const (
	EmblemPathPrefix = "/api/folder-looks/emblems/"
	IconPathPrefix   = "/api/folder-looks/icons/"
)

// IconURL is where an icon's picture is served: an emblem by name (with its
// version, so a changed emblem is a new address), an uploaded one by tenant
// and sha256. "" for no icon, or an emblem a later release added that this
// one does not have: drawn as no emblem, never as an error.
func IconURL(tenant int64, icon string) string {
	kind, v, ok := ParseIcon(icon)
	if !ok {
		return ""
	}
	switch kind {
	case IconEmblem:
		return EmblemPathPrefix + v + ".svg?v=" + fl.EmblemVersion(v)
	case IconSVG:
		return IconPathPrefix + strconv.FormatInt(tenant, 10) + "/" + v + ".svg"
	}
	return ""
}

// Drawn is a row as a listing shows it.
func Drawn(r model.FolderLookRow) model.FolderLook {
	color, _ := NormalizeColor(r.Color)
	l := model.FolderLook{Color: color, Mine: r.OwnerID > 0}
	if _, _, ok := ParseIcon(r.Icon); ok && r.Icon != "" {
		l.Icon = r.Icon
		l.IconURL = IconURL(r.TenantID, r.Icon)
	}
	return l
}

// Pick chooses, for one reader, the appearance each folder is drawn with: the
// reader's own over the team's, and within each the preferred tenant's over
// tenant 0's. pref answers a storage's preferred tenant for this reader (a
// confined reader: their own; otherwise the storage's tenant, else 0); a row
// of any other tenant is not this reader's to see and is skipped, as is
// another person's own (the store does not hand those out; this is the same
// rule applied again to what arrives).
//
// ⚠ A person's own appearance REPLACES the team's whole, colour and icon
// together; it is not merged field by field. "Back to default" on one's own
// is how the team's comes back.
func Pick(rows []model.FolderLookRow, ownerID int64, pref func(storageID int64) int64) map[int64]model.FolderLook {
	type best struct {
		rank int
		row  model.FolderLookRow
	}
	chosen := map[int64]best{}
	for _, r := range rows {
		p := pref(r.StorageID)
		var rank int
		switch r.TenantID {
		case p:
			rank = 0
		case 0:
			rank = 1
		default:
			continue
		}
		if r.OwnerID > 0 {
			if ownerID <= 0 || r.OwnerID != ownerID {
				continue
			}
		} else {
			rank += 2
		}
		if b, ok := chosen[r.NodeID]; ok && b.rank <= rank {
			continue
		}
		chosen[r.NodeID] = best{rank: rank, row: r}
	}
	out := make(map[int64]model.FolderLook, len(chosen))
	for id, b := range chosen {
		l := Drawn(b.row)
		if l.Color == "" && l.Icon == "" {
			continue
		}
		out[id] = l
	}
	return out
}
