package model

import "time"

// FileChange is one row of file_changes (migration 00170): what happened to a
// file or a folder, whoever did it. internal/history writes them.
type FileChange struct {
	ID        int64
	AtMs      int64 // unix milliseconds
	StorageID int64
	NodeID    int64 // the row at that time; it may be gone since
	Kind      string
	NodeType  NodeType
	Path      string
	DestPath  string // where it went: ChangeMove, ChangeTrash, ChangeUntrash
	// Size and Etag are the content BEFORE the change; for ChangeCreate the
	// content the file began with.
	Size    int64
	Etag    string
	Source  string
	ActorID *int64
	// RuleID and RuleRunID say that a rule made the change (migration 00190).
	// Such a change starts no rule.
	RuleID    *int64
	RuleRunID *int64
}

// The kinds of a FileChange. A folder that is moved, put in the trash or taken
// out of it is one change, not one for each file in it.
const (
	ChangeCreate  = "create"
	ChangeContent = "content"
	ChangeMove    = "move"
	ChangeTrash   = "trash"
	ChangeUntrash = "untrash"
	// ChangeGone: the row was removed for good with its file, without the
	// trash: deleted on the storage itself, or by a delete that could not use
	// the trash.
	ChangeGone = "gone"
	// ChangeGap: changes of the storage before this row may be missing.
	ChangeGap = "gap"
)

// Who made a FileChange known: filex made it, or the storage scan found it.
const (
	ChangeByFilex = "filex"
	ChangeByScan  = "scan"
)

// KeptVersion is one row of kept_versions (migration 00170): a version of a
// file that is no longer on its storage, kept for the protection period.
type KeptVersion struct {
	ID         int64
	StorageID  int64
	NodeID     int64 // the row the file had
	OwnerID    *int64
	Path       string
	VersionN   int
	StorageKey string
	Size       int64
	CreatedAt  time.Time
	DroppedAt  int64 // unix seconds
}
