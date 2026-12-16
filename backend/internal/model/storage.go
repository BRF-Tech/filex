package model

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// SyncMode describes how a Storage is synced into the DB cache.
type SyncMode string

const (
	SyncModePoll     SyncMode = "poll"     // periodic remote scan
	SyncModeFSNotify SyncMode = "fsnotify" // local FS event-driven
	SyncModeOnDemand SyncMode = "ondemand" // explicit user-triggered
	// SyncModeLazy catalogues a LOCAL storage folder by folder: the folder
	// somebody opens is listed from disk at once and catalogued first, the
	// rest in the background (or only as people visit it). Issue #45; see
	// docs/LAZY-CATALOGUE.md and internal/sync/lazy.go.
	SyncModeLazy SyncMode = "lazy"

	// SyncModePush was declared for "the backend pushes changes at us"
	// (a webhook receiver) and NOTHING WAS EVER BUILT BEHIND IT. The sync
	// worker has no `push` branch, so such a storage falls through to the
	// poll loop: it works, but it does not do what its own setting says.
	//
	// The constant stays so that legacy rows can still be recognised and
	// named in a log line. It is rejected on write (ValidateSyncMode) and
	// the worker warns about any row that still carries it.
	SyncModePush SyncMode = "push"
)

// SyncModes lists the modes the sync worker actually implements — the set an
// operator may choose from. Order is the order they appear in the docs.
func SyncModes() []SyncMode {
	return []SyncMode{SyncModePoll, SyncModeFSNotify, SyncModeOnDemand, SyncModeLazy}
}

// Implemented reports whether the sync worker has a branch for this mode.
// An unimplemented mode is not a harmless label: the storage silently polls,
// so the operator reads their own configuration and believes something else
// is happening.
func (m SyncMode) Implemented() bool {
	switch m {
	case "", SyncModePoll, SyncModeFSNotify, SyncModeOnDemand, SyncModeLazy:
		return true
	default:
		return false
	}
}

// ValidateSyncMode rejects a sync_mode nothing implements — a typo (which
// used to store and silently poll) and `push` (declared, never built).
//
// The empty string is accepted: it means "unset", and the write path defaults
// it to the driver's default (DefaultSyncModeFor). The column default is poll.
func ValidateSyncMode(m SyncMode) error {
	if m.Implemented() {
		return nil
	}
	if m == SyncModePush {
		return fmt.Errorf(`sync_mode %q is not implemented: nothing in filex receives backend pushes, so the storage would silently poll instead. Use %q and trigger POST /api/admin/storages/{id}/sync from whatever writes to the backend, or %q`,
			string(SyncModePush), string(SyncModeOnDemand), string(SyncModePoll))
	}
	names := make([]string, 0, len(SyncModes()))
	for _, v := range SyncModes() {
		names = append(names, string(v))
	}
	return fmt.Errorf("invalid sync_mode %q (valid: %s)", string(m), strings.Join(names, ", "))
}

// LazyDrivers are the drivers a storage may be catalogued lazily on. The lazy
// catalogue lists one directory at a time and watches visited folders with
// fsnotify, both of which assume a local filesystem.
var LazyDrivers = []string{"local"}

// DefaultSyncIntervalS is the scan interval a new storage gets when nobody
// chose one: 15 minutes. On a lazily catalogued storage it is the age at which
// a folder nobody watches is read again (the safety net under the watches).
const DefaultSyncIntervalS = 900

// DefaultRBACEnabled is whether a NEW storage starts with per-item access
// control on when whoever creates it does not say (task #381, 0.63).
//
// It used to be off. A storage with RBAC off is open to every signed-in
// account with the access of its role (internal/acl), and a sign-in provider
// opens an account for anybody it lets in at the first sign-in unless told
// otherwise (auto_create on, no allowed_groups): together, everybody the
// identity provider knows could read and write a storage the administrator had
// just added. On, a new storage is seen by administrators only until it, or a
// folder in it, is given to someone.
//
// ⚠ A default for new storages only. No migration touches a saved row, so an
// upgrade changes nobody's access; the storage list warns about a storage with
// RBAC off that a first sign-in opens (handlers/open_first_sign_in.go).
const DefaultRBACEnabled = true

// RBACEnabledFor is the RBAC switch of a NEW storage: what whoever creates it
// said, or DefaultRBACEnabled when nothing was said (nil) - the one place that
// decides it. The admin API (and the admin MCP tool, which runs the same
// handler), the env seed, `filex storage add` and the new-storage form (through
// the driver descriptor's default_rbac_enabled) all read it, so no surface
// keeps a default of its own.
func RBACEnabledFor(said *bool) bool {
	if said == nil {
		return DefaultRBACEnabled
	}
	return *said
}

// DefaultSyncModeFor is the sync mode a NEW storage on driver gets when nobody
// chose one - the one place that decides it (task #351). The env seed, the
// admin API, `filex storage add` and the storage form (through the driver
// descriptor's default_sync_mode) all read it.
//
// A local storage is catalogued lazily (behaviour A, docs/LAZY-CATALOGUE.md):
// the folder somebody opens is read from the disk and watched, so a file
// written next to filex - from the NAS's own share, a download client, another
// container - shows up when its folder is opened, not at the next 15-minute
// scan. Every other driver polls: the lazy catalogue lists and watches a local
// filesystem only.
//
// ⚠ This is a default for new storages. An existing row keeps the mode it was
// saved with (no migration); SyncModeSuggestion offers the switch instead.
func DefaultSyncModeFor(driver string) SyncMode {
	for _, d := range LazyDrivers {
		if d == driver {
			return SyncModeLazy
		}
	}
	return SyncModePoll
}

// SyncModeSuggestion is the mode an administrator is offered to switch st to
// with one click, or "" for none: a storage that polls (or says nothing) on a
// driver whose new storages are catalogued lazily - an install from before
// lazy became the default for local storages (task #351). The storage form
// and the storage list read it from the admin storage answers
// (`sync_suggestion`).
func SyncModeSuggestion(st *Storage) SyncMode {
	if st == nil {
		return ""
	}
	if st.SyncMode != SyncModePoll && st.SyncMode != "" {
		return ""
	}
	if def := DefaultSyncModeFor(st.Driver); def != SyncModePoll {
		return def
	}
	return ""
}

// ValidateSyncModeFor is ValidateSyncMode plus the one rule that depends on the
// driver: `lazy` is for local storages only. The admin API calls it on create
// and update; a row written some other way falls back to polling at runtime,
// with a warning (sync.Worker).
func ValidateSyncModeFor(m SyncMode, driver string) error {
	if err := ValidateSyncMode(m); err != nil {
		return err
	}
	if m != SyncModeLazy {
		return nil
	}
	for _, d := range LazyDrivers {
		if d == driver {
			return nil
		}
	}
	return fmt.Errorf("sync_mode %q is only available on %s storages; a %q storage can use %q or %q",
		string(SyncModeLazy), strings.Join(LazyDrivers, ", "), driver, string(SyncModePoll), string(SyncModeOnDemand))
}

// PublicAccess is the anonymous S3 policy of a storage. Empty is private:
// every request must be signed. "read" lets an unsigned client GET or HEAD an
// object in this storage, with no access rule (RBAC) asked; listing and every
// write or delete remain refused. A public-write policy is deliberately not
// implemented. Who may change it: handlers/storages_public_access.go.
const (
	PublicAccessPrivate = ""
	PublicAccessRead    = "read"
)

// ValidatePublicAccess rejects an unknown policy value before it is stored.
func ValidatePublicAccess(access string) error {
	switch access {
	case PublicAccessPrivate, PublicAccessRead:
		return nil
	default:
		return fmt.Errorf(`invalid public_access %q (valid: "read" or empty for private)`, access)
	}
}

// Storage is a configured backend (local FS / S3 / SFTP / WebDAV / …).
type Storage struct {
	ID int64 `json:"id"`
	// UID is the address that does not move. The Name is what people read and
	// what the file protocols accept as the first path segment, which means
	// renaming a storage re-addresses it and every mount written against the
	// old name answers 404 (issue #21). The uid is assigned once, at creation,
	// and the protocols resolve it too — so a mount written against it
	// survives every rename. Empty only on a row from before the column
	// existed that the migration somehow did not reach.
	UID           string          `json:"uid,omitempty"`
	Name          string          `json:"name"`
	Driver        string          `json:"driver"`
	MountPath     string          `json:"mount_path"`
	ConfigJSON    json.RawMessage `json:"config"`
	SyncMode      SyncMode        `json:"sync_mode"`
	SyncIntervalS int             `json:"sync_interval_s"`
	LastSyncAt    *time.Time      `json:"last_sync_at,omitempty"`
	LastSyncToken string          `json:"last_sync_token,omitempty"`
	Enabled       bool            `json:"enabled"`
	ReadOnly      bool            `json:"read_only"`
	// PublicAccess is the anonymous S3 policy: "" (private) or "read"
	// (anonymous GET/HEAD of objects only, no listing or writes).
	PublicAccess string `json:"public_access,omitempty"`
	// RBACEnabled turns on per-user/per-item access control for this storage.
	// When false the storage is visible to every authenticated user and
	// capability is governed purely by account role (RBAC-off passthrough,
	// preserving pre-00012 behavior). When true the storage is hidden by
	// default and only paths explicitly granted (directly or via an ancestor
	// folder) are visible; see internal/acl. Added in migration 00012.
	//
	// A NEW storage gets it from RBACEnabledFor (on unless whoever creates it
	// says otherwise, 0.63); the zero value of the field is NOT that default,
	// so a create path must ask RBACEnabledFor. An existing row keeps what it
	// was saved with.
	RBACEnabled bool      `json:"rbac_enabled"`
	CreatedAt   time.Time `json:"created_at"`
	// Replica pairing — `role` and `replica_of_id` are LEGACY columns
	// retained for backwards compatibility with v0.1.16 deployments
	// (SQLite can't DROP COLUMN cleanly). The current model lives in
	// `replica_target_id` — a foreign key into the new
	// `replication_targets` table. Set it via the Replikasyon page;
	// the wrapper Driver fan-outs writes to the linked target.
	Role            string `json:"role,omitempty"`
	ReplicaOfID     *int64 `json:"replica_of_id,omitempty"`
	ReplicaMode     string `json:"replica_mode,omitempty"`
	ReplicaTargetID *int64 `json:"replica_target_id,omitempty"`

	// SortOrder is the position the admin gave this storage (1 = first;
	// migration 00060, issue #57). NULL = not placed: listed after every
	// placed storage, in creation order. Written only by
	// Store.SetStorageOrder — CreateStorage leaves it NULL and UpdateStorage
	// never touches it. No omitempty: the admin list says null explicitly.
	SortOrder *int64 `json:"sort_order"`
}

// ReplicationTarget is a backup-only sink that the replica engine
// fans writes out to. It is NOT a regular storage — operators never
// write to it directly, and it never appears in the Depolar list or
// the file explorer. Defined in v0.1.18 (migration 00009).
type ReplicationTarget struct {
	ID         int64           `json:"id"`
	Name       string          `json:"name"`
	Driver     string          `json:"driver"`
	ConfigJSON json.RawMessage `json:"config"`
	Mode       string          `json:"mode"` // "async" | "sync"
	Enabled    bool            `json:"enabled"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

// SyncRun is a row in sync_runs.
type SyncRun struct {
	ID           int64      `json:"id"`
	StorageID    int64      `json:"storage_id"`
	StartedAt    time.Time  `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
	CursorBefore string     `json:"cursor_before,omitempty"`
	CursorAfter  string     `json:"cursor_after,omitempty"`
	SeenCount    int        `json:"seen_count"`
	Added        int        `json:"added"`
	Updated      int        `json:"updated"`
	Deleted      int        `json:"deleted"`
	Status       string     `json:"status"` // running, ok, partial, failed, aborted
	Error        string     `json:"error,omitempty"`
	// PeakMemBytes is the most memory the filex process held while the run
	// walked the storage (sysmem.InUse, sampled; migration 00139, issue
	// #353). The whole process, not this scan alone. 0: not measured (a run
	// from before the column). Read only through the stores' SyncRunPeaks and
	// LastMeasuredSyncRun - the common run columns leave it out.
	PeakMemBytes int64 `json:"peak_mem_bytes,omitempty"`
}

// SyncConflict captures backend/DB drift requiring human attention.
type SyncConflict struct {
	ID           int64      `json:"id"`
	NodeID       *int64     `json:"node_id,omitempty"`
	StorageID    int64      `json:"storage_id"`
	StorageKey   string     `json:"storage_key,omitempty"`
	DBEtag       string     `json:"db_etag,omitempty"`
	BackendEtag  string     `json:"backend_etag,omitempty"`
	DBMtime      *time.Time `json:"db_mtime,omitempty"`
	BackendMtime *time.Time `json:"backend_mtime,omitempty"`
	DetectedAt   time.Time  `json:"detected_at"`
	ResolvedAt   *time.Time `json:"resolved_at,omitempty"`
	Resolution   string     `json:"resolution,omitempty"` // backend_wins, db_wins, manual
}

// NewStorageUID mints the identifier a storage keeps for life.
//
// A v4 uuid rather than a slug derived from the name: a slug looks like a name
// and invites the assumption that it follows the name, which is the whole
// problem this exists to solve. This one is visibly not a label.
func NewStorageUID() string { return uuid.NewString() }
