package pluginkit

import "github.com/brf-tech/filex/backend/pkg/pluginkit/folderlook"

// ── How folders look (permission `folders:look`, filex 0.66) ────────────
//
// An app sets a folder's colour and icon; filex keeps it and draws it in
// every view, the same way on every device. Two appearances per folder: the
// person's own (`mine`, seen by them only, drawn over the team's) and the
// team's (`team`, seen by everybody who sees the folder; setting it needs
// edit permission on the folder, which filex checks at the call).
// docs/APP-PLUGINS-API.md → "Folder appearance (folders:look, 0.66)".

// The two appearances.
const (
	LookMine = "mine"
	LookTeam = "team"
)

// FolderLook is one appearance. Color is `#rrggbb` or ""; Icon is one of
// filex's emblems (FolderEmblems), `svg:<sha256>` of a picture uploaded
// earlier in this tenant, or "". IconURL is where filex serves its picture
// (read-only; set by the host).
type FolderLook struct {
	Color   string `json:"color"`
	Icon    string `json:"icon"`
	IconURL string `json:"icon_url,omitempty"`
}

// FolderLooks is what a folder carries now, for the person the call runs for.
type FolderLooks struct {
	Team *FolderLook `json:"team"`
	Mine *FolderLook `json:"mine"`
	// CanSetTeam: the person holds edit permission on the folder.
	CanSetTeam bool `json:"can_set_team"`
}

// FolderEmblems are the emblem names filex draws (folderlook.Emblems). An
// unknown name is refused by folder_look_set.
var FolderEmblems = folderlook.Emblems()

// FolderLookGet reads a folder input's appearances. In a job and in a
// screen's events.
func FolderLookGet(ref string) (*FolderLooks, error) {
	var out FolderLooks
	if err := callJSON(hostFolderLookGet, map[string]string{"ref": ref}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FolderLookChange is one write: which appearance, and what it becomes.
// An empty Color, Icon and SVG is "back to default" for that appearance.
// SVG, when set, is the markup of the person's own icon (at most 16 KiB): it
// must pass filex's allowlist (shapes, paint, geometry; no script, style,
// reference, image or foreign markup) or the call is refused with
// `invalid` and a message that starts with the reason's code
// (`svg_element: <script>`).
type FolderLookChange struct {
	Scope string `json:"scope"`
	Color string `json:"color"`
	Icon  string `json:"icon"`
	SVG   string `json:"svg,omitempty"`
}

// FolderLookSet writes one appearance of a folder input; jobs only. It
// answers the appearance as it is now (nil: back to default).
func FolderLookSet(ref string, c FolderLookChange) (*FolderLook, error) {
	var out struct {
		Look *FolderLook `json:"look"`
	}
	in := map[string]any{"ref": ref, "scope": c.Scope, "color": c.Color, "icon": c.Icon}
	if c.SVG != "" {
		in["svg"] = c.SVG
	}
	if err := callJSON(hostFolderLookSet, in, &out); err != nil {
		return nil, err
	}
	return out.Look, nil
}
