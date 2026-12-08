package model

// FolderLook is how a folder is drawn on a listing row (`look`, filex 0.66,
// GitHub #157; docs/thumbnails.md "Folder appearance"): a colour, an icon, or
// both. Absent when the folder has none for the reader.
//
// Color is `#rrggbb`, lower-case. Icon is what is stored: an emblem name or
// `svg:<sha256>`. IconURL is where its picture is served, same-origin and
// content-addressed (handlers/folder_looks.go); the explorer draws it as a
// mask, never as markup. Mine is true when the reader's own appearance is the
// one drawn (it is laid over the team's).
type FolderLook struct {
	Color   string `json:"color,omitempty"`
	Icon    string `json:"icon,omitempty"`
	IconURL string `json:"icon_url,omitempty"`
	Mine    bool   `json:"mine,omitempty"`
}

// FolderLookRow is one row of folder_looks (migration 00144).
//
// OwnerID 0 is the TEAM's appearance in TenantID (seen by everybody there who
// sees the folder); OwnerID > 0 is that person's own. StorageID is read with
// the row (the folder's storage), never written.
type FolderLookRow struct {
	NodeID    int64
	StorageID int64
	TenantID  int64
	OwnerID   int64
	Color     string
	Icon      string
	// IconSHA is the sha256 of an uploaded SVG icon (`svg:<IconSHA>`), "" for
	// an emblem or no icon.
	IconSHA   string
	App       string
	SetBy     int64
	UpdatedAt int64
}
