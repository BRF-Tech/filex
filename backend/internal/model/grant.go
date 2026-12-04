package model

import "time"

// Grant levels for a per-file/per-folder ACL entry (file_grants table).
// Ordered by privilege: viewer < editor < owner.
//
//   - GrantViewer — view + download only (no mutation, no convert/edit).
//   - GrantEditor — read + write + rename/move/delete + convert.
//   - GrantOwner  — everything an editor can do PLUS manage the item's
//     permission set (grant/revoke to other users on that item & its subtree).
const (
	GrantViewer = "viewer"
	GrantEditor = "editor"
	GrantOwner  = "owner"
)

// ValidGrantLevel reports whether s is a known grant level.
func ValidGrantLevel(s string) bool {
	switch s {
	case GrantViewer, GrantEditor, GrantOwner:
		return true
	default:
		return false
	}
}

// FileGrant is one row of the per-file/per-folder ACL. It grants a single
// user — or, from group_file_grants, a group — a level on a path within one
// storage. PathPrefix is stored in
// confine-form (cleaned, no leading/trailing slash; "" == storage root); for
// a directory grant the level cascades to every descendant, for a file grant
// it applies to that exact path only. Grants are only consulted on storages
// with RBACEnabled=true. See internal/acl for resolution.
type FileGrant struct {
	ID         int64  `json:"id"`
	StorageID  int64  `json:"storage_id"`
	PathPrefix string `json:"path_prefix"`
	IsDir      bool   `json:"is_dir"`
	UserID     int64  `json:"user_id,omitempty"`
	// GroupID is set instead of UserID on a group's grant
	// (group_file_grants, migration 00074): every member of the group holds
	// it. The two tables have their own ids — a grant is named by its id AND
	// which of the two it is.
	GroupID   int64     `json:"group_id,omitempty"`
	Level     string    `json:"level"`
	CreatedBy *int64    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`

	// Enrichment fields (not persisted; filled by the permissions handler for
	// the UI panel). Left empty by the store scanners.
	UserEmail       string `json:"user_email,omitempty"`
	UserDisplayName string `json:"user_display_name,omitempty"`
	// UserName is the person as every screen names them (PersonLabel):
	// display name, else username, else e-mail. The panels print this; the
	// e-mail stays for the tooltip.
	UserName  string `json:"user_name,omitempty"`
	GroupName string `json:"group_name,omitempty"`
	Inherited bool   `json:"inherited,omitempty"`
	// InTrash: the grant is on something in the trash (task #403). Its
	// PathPrefix is then the path the item came from, never its place in
	// the trash, and TrashEntryID the trash entry it is on (0 when the trash
	// no longer lists one). Set only by trash.GrantPlaces.Show, for a screen
	// or a log line: such a grant can only be removed.
	InTrash      bool  `json:"in_trash,omitempty"`
	TrashEntryID int64 `json:"trash_entry_id,omitempty"`
}
