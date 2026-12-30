package model

import "time"

// QuotaBreakdown is what a quota counts, by what it is. UsedBytes and
// PendingBytes are the figures a write is held to; the rest says what they are
// made of: UsedBytes = LiveBytes + TrashBytes + UnmatchedBytes, always.
type QuotaBreakdown struct {
	UsedBytes    int64 `json:"used_bytes"`
	PendingBytes int64 `json:"pending_bytes"`
	LiveBytes    int64 `json:"live_bytes"`
	TrashBytes   int64 `json:"trash_bytes"`
	// UnmatchedBytes is what the accounts' usage counters say beyond the
	// files they own (below zero: less than them). A recompute brings it to 0.
	UnmatchedBytes int64 `json:"unmatched_bytes"`
	// SharedStorageBytes are the tenant's people's files on storages several
	// tenants share: in no tenant's figure. 0 for the whole server.
	SharedStorageBytes int64 `json:"shared_storage_bytes"`
	// UnownedBytes are files no account owns, so in no account's figure.
	// Measured for the whole server only.
	UnownedBytes int64 `json:"unowned_bytes"`
}

// VersionUsage is the space of the version history, which no quota counts.
type VersionUsage struct {
	Bytes, Count int64
	// GoneBytes and GoneCount are the part of them kept of files deleted or
	// renamed on the storage itself, for the protection period.
	GoneBytes, GoneCount int64
}

// OpenUploadFilter is one page of the open uploads.
type OpenUploadFilter struct {
	// ProviderID limits it to one tenant's accounts. 0: every account.
	ProviderID    int64
	Limit, Offset int
	// Sort is last_activity (the default), total_bytes or received_bytes.
	Sort string
	Desc bool
}

// OpenUpload is an upload that still holds space on the server.
type OpenUpload struct {
	ID          string `json:"id"`
	StorageID   int64  `json:"storage_id"`
	StorageName string `json:"storage_name"`
	Path        string `json:"path"`
	OwnerID     int64  `json:"owner_id"`
	OwnerName   string `json:"owner_name"`
	// TotalBytes is the size the client declared, ReceivedBytes what has
	// arrived of it in one piece.
	TotalBytes    int64 `json:"total_bytes"`
	ReceivedBytes int64 `json:"received_bytes"`
	// ReservedBytes is what of it the quota shown beside it counts as
	// pending. 0 once the upload is a file: the file is counted then.
	ReservedBytes  int64     `json:"reserved_bytes"`
	State          string    `json:"state"`
	StartedAt      time.Time `json:"started_at"`
	LastActivityAt time.Time `json:"last_activity_at"`
	// Cancellable: still arriving. One being stored, or already listed as a
	// file, is not.
	Cancellable bool `json:"cancellable"`
}
