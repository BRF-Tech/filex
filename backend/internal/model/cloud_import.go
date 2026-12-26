package model

import "time"

// ImportSource is a person's connection to another cloud (migration 00156):
// where their files are, and what opens them. One row per provider, address
// and account; connecting again renews its credential.
type ImportSource struct {
	ID       int64  `json:"id"`
	UserID   int64  `json:"-"`
	Provider string `json:"provider"`
	// URL is the server's address, canonical and without a trailing slash.
	URL string `json:"url"`
	// Login is what the account signs in with; Account is the name its files
	// are kept under, which is not always the same.
	Login   string `json:"login"`
	Account string `json:"account"`
	// Secret is the sealed credential, "" once it is deleted. ⚠ Never in an
	// answer: json:"-", and nothing copies it out.
	Secret string `json:"-"`
	// Spent are the credentials newer ones replaced while an import was still
	// reading with them, sealed; "" for none. Not in an answer either.
	Spent string `json:"-"`
	// Minted: the credential was made for filex (the provider's sign-in
	// flow), so letting go of it may also take it back there.
	Minted bool `json:"-"`
	// Keep: the person wants to run the import again later. Without it the
	// credential goes when an import ends with nothing left to do.
	Keep      bool      `json:"keep"`
	CreatedAt time.Time `json:"created_at"`
	UsedAt    time.Time `json:"used_at"`
}

// ProviderNextcloud is the first import source.
const ProviderNextcloud = "nextcloud"

// ImportJob is one folder of a source and where it goes. Running it again is
// the same row: its records (ImportFile) are how the second run knows what is
// here already.
type ImportJob struct {
	ID       int64 `json:"id"`
	UserID   int64 `json:"-"`
	SourceID int64 `json:"source_id"`
	// SourcePath is the folder there, "" for everything.
	SourcePath string `json:"source_path"`
	StorageID  int64  `json:"-"`
	DestPath   string `json:"-"`
	// TenantID is the tenant the storage was in when the import was made
	// (db.StorageStamp, 0 for none); a run is refused once it has left it.
	TenantID int64  `json:"-"`
	Conflict string `json:"conflict"`
	// Run counts the times it was started.
	Run  int   `json:"run"`
	OpID int64 `json:"op_id"`
	// Status is an ops status: how the last run stands or ended.
	Status string `json:"status"`
	// ErrorCode is why it stopped, when it did (apierr).
	ErrorCode string       `json:"error_code,omitempty"`
	Counts    ImportCounts `json:"counts"`
	CreatedAt time.Time    `json:"created_at"`
	// FinishedAt is when the last run ended, nil while one is under way.
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// ImportCounts is what a run found at the source and what became of it.
// Found = Copied + Unchanged + Skipped + Failed when it ended.
type ImportCounts struct {
	Found      int64 `json:"found"`
	FoundBytes int64 `json:"found_bytes"`
	Folders    int64 `json:"folders"`
	Copied     int64 `json:"copied"`
	Unchanged  int64 `json:"unchanged"`
	Skipped    int64 `json:"skipped"`
	Failed     int64 `json:"failed"`
	// HereBytes is the size, at the destination, of everything Copied or
	// Unchanged.
	HereBytes int64 `json:"here_bytes"`
}

// What to do with a file whose name is taken at the destination by something
// this import did not put there.
const (
	ImportConflictSkip      = "skip"
	ImportConflictOverwrite = "overwrite"
	ImportConflictKeepBoth  = "keep_both"
)

// ValidImportConflict reports whether s is one of the three.
func ValidImportConflict(s string) bool {
	return s == ImportConflictSkip || s == ImportConflictOverwrite || s == ImportConflictKeepBoth
}

// Import record states.
const (
	// ImportFileCopying: its bytes are on their way. Found at the start of a
	// run, it is a file an interrupted run was writing.
	ImportFileCopying = "copying"
	ImportFileDone    = "done"
	ImportFileSkipped = "skipped"
	ImportFileFailed  = "failed"
)

// ImportFile is what an import knows about one entry of the source: a file,
// or a folder that failed or was given another name.
type ImportFile struct {
	ID       int64
	ImportID int64
	// SrcPath is relative to the import's source folder.
	SrcPath string
	IsDir   bool
	// The source file as it was when it was last dealt with.
	SrcEtag  string
	SrcSize  int64
	SrcMtime int64 // unix seconds
	// Where it is at the destination (storage-relative), and what the
	// storage said about it once it was there.
	DstPath  string
	DstEtag  string
	DstSize  int64
	DstMtime int64
	State    string
	// Reason is why it was skipped or failed: a code (handlers/imports_run.go).
	Reason string
	// Run is the run that dealt with it last.
	Run int
}
