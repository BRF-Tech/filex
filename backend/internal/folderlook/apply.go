package folderlook

import (
	"context"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
)

// WriteStore is the slice of db.Store a write needs.
type WriteStore interface {
	PutFolderLook(ctx context.Context, r model.FolderLookRow) (string, error)
	DeleteFolderLook(ctx context.Context, nodeID, tenantID, ownerID int64) (string, error)
	PutFolderLookIcon(ctx context.Context, tenantID int64, sha string, svg []byte, now int64) error
	FolderLookIcon(ctx context.Context, tenantID int64, sha string) ([]byte, bool, error)
	DropFolderLookIcon(ctx context.Context, tenantID int64, sha string) (bool, error)
	PruneFolderLookIcons(ctx context.Context, before int64) (int64, error)
}

// Write is one change to one folder's appearance.
type Write struct {
	NodeID int64
	// Tenant is whose appearance it is (the writer's, or the storage's; see
	// the callers) and Owner the person whose own it is, 0 for the team's.
	Tenant int64
	Owner  int64
	Color  string
	// Icon is an emblem name, `svg:<sha256>` of an icon already kept in this
	// tenant, or "". SVG, when given, is a new picture: it is judged
	// (ValidateSVG), kept, and becomes the icon.
	Icon string
	SVG  []byte
	// App is the app that wrote it; SetBy the person who asked (0: nobody).
	App   string
	SetBy int64
}

// Problem is a refused value. Code is machine-readable: bad_color,
// bad_icon, or one of ValidateSVG's codes.
type Problem struct {
	Code   string
	Detail string
}

func (p *Problem) Error() string {
	if p.Detail == "" {
		return p.Code
	}
	return p.Code + ": " + p.Detail
}

// The codes a Write may be refused with besides ValidateSVG's.
const (
	BadColor = "bad_color"
	BadIcon  = "bad_icon"
)

// iconGrace keeps an icon just uploaded out of the sweep's reach while the
// appearance that names it is written.
const iconGrace = time.Hour

// Apply validates w and writes it, and answers the appearance as it is now
// drawn ("" colour and icon: it was cleared). A colour, icon and SVG all
// empty is "back to default": the row goes.
//
// The uploaded picture a row stops naming (replaced or cleared) is let go at
// once when no other folder of the tenant names it, and every write sweeps
// the tenant-wide leftovers of folders that were purged or people who were
// deleted since (the cascade removes the row, not the picture).
func Apply(ctx context.Context, st WriteStore, w Write, now time.Time) (model.FolderLook, error) {
	color, ok := NormalizeColor(w.Color)
	if !ok {
		return model.FolderLook{}, &Problem{Code: BadColor, Detail: "a colour is #rrggbb"}
	}
	icon, sha := "", ""
	if len(w.SVG) > 0 {
		if err := ValidateSVG(w.SVG); err != nil {
			se, _ := err.(*SVGError)
			if se == nil {
				se = &SVGError{Code: SVGMalformed, Detail: err.Error()}
			}
			return model.FolderLook{}, &Problem{Code: se.Code, Detail: se.Detail}
		}
		sha = HashSVG(w.SVG)
		if err := st.PutFolderLookIcon(ctx, w.Tenant, sha, w.SVG, now.Unix()); err != nil {
			return model.FolderLook{}, err
		}
		icon = SVGPrefix + sha
	} else {
		kind, v, ok := ParseIcon(w.Icon)
		if !ok {
			return model.FolderLook{}, &Problem{Code: BadIcon, Detail: "an icon is one of filex's emblems or an uploaded SVG"}
		}
		if kind != IconNone {
			icon = w.Icon
		}
		if kind == IconSVG {
			// An earlier upload, named again (the same picture on more
			// folders): it must be one this tenant keeps.
			if _, found, err := st.FolderLookIcon(ctx, w.Tenant, v); err != nil {
				return model.FolderLook{}, err
			} else if !found {
				return model.FolderLook{}, &Problem{Code: BadIcon, Detail: "no such uploaded icon here"}
			}
			sha = v
		}
	}

	var prev string
	var err error
	if color == "" && icon == "" {
		prev, err = st.DeleteFolderLook(ctx, w.NodeID, w.Tenant, w.Owner)
	} else {
		prev, err = st.PutFolderLook(ctx, model.FolderLookRow{
			NodeID: w.NodeID, TenantID: w.Tenant, OwnerID: w.Owner,
			Color: color, Icon: icon, IconSHA: sha,
			App: w.App, SetBy: w.SetBy, UpdatedAt: now.Unix(),
		})
	}
	if err != nil {
		return model.FolderLook{}, err
	}
	if prev != "" && prev != sha {
		_, _ = st.DropFolderLookIcon(ctx, w.Tenant, prev)
	}
	_, _ = st.PruneFolderLookIcons(ctx, now.Add(-iconGrace).Unix())
	if color == "" && icon == "" {
		return model.FolderLook{}, nil
	}
	return Drawn(model.FolderLookRow{TenantID: w.Tenant, OwnerID: w.Owner, Color: color, Icon: icon}), nil
}
