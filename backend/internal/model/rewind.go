package model

// Rewind is one row of rewinds (migration 00171): what going back to an
// earlier moment would do, and its run. Times are unix milliseconds.
type Rewind struct {
	ID        int64
	StorageID int64
	Path      string // "" is the whole storage, else "/a/b"
	AtMs      int64
	// AccountIDs: only what these accounts did. Empty: what everybody did.
	AccountIDs []int64
	NewFiles   string // RewindToTrash, RewindToFolder, RewindKeep
	NewFolder  string
	State      string
	// Step and StepAt are how far the preview has got (internal/rewind).
	Step   string
	StepAt int64
	// RecordSince is when the journal's unbroken record begins, nil for none.
	RecordSince *int64
	CreatedBy   int64
	CreatedMs   int64
	ReadyMs     *int64
	StartedMs   *int64
	FinishedMs  *int64
	Error       string // a reason code
	BytesFree   *int64 // nil: the storage does not say
	OpID        int64
}

// The states of a Rewind.
const (
	RewindPreparing = "preparing"
	RewindReady     = "ready"
	RewindRunning   = "running"
	RewindStopped   = "stopped"
	RewindDone      = "done"
	RewindFailed    = "failed"
)

// What becomes of a file made after the moment.
const (
	RewindToTrash  = "trash"
	RewindToFolder = "folder"
	RewindKeep     = "keep"
)

// RewindItem is one row of rewind_items: a file of a Rewind.
type RewindItem struct {
	ID       int64
	RewindID int64
	NodeID   int64
	Kind     string // "file", or "folder" for one that is only told about
	Path     string // where it is; one in the trash: where it goes back to
	Status   string
	Action   string
	Reason   string
	// VersionID is the content it goes back to, VersionMs until when the file
	// had it.
	VersionID *int64
	VersionMs *int64
	SizeNow   int64
	SizeThen  *int64
	ChangedBy []int64
	LastMs    int64
	MovedFrom string // where it was at the moment, "" for the same place
	Selected  bool
	NewFiles  string
	Turn      int
	Result    string
	// ResultReason is a reason code too.
	ResultReason string
	// The file as the preview found it.
	SeenPath string
	SeenEtag string
	SeenSize int64
	// SeenChange is the journal's last line the preview read for the file.
	SeenChange int64
	// GoesTo is where the run is taking a new file, written before it moves.
	GoesTo string
}

// The statuses of a RewindItem.
const (
	RewindItemRestore    = "restore"
	RewindItemFromTrash  = "from_trash"
	RewindItemCreated    = "created"
	RewindItemUncertain  = "uncertain"
	RewindItemImpossible = "impossible"
	RewindItemSkipped    = "skipped"
	RewindItemConflict   = "conflict"
)

// What a run does with a RewindItem.
const (
	RewindContent        = "content"
	RewindUntrash        = "untrash"
	RewindUntrashContent = "untrash_content"
	RewindRemove         = "remove"
)

// The results of a RewindItem; "" before a run.
const (
	RewindItemPending = "pending"
	RewindItemStarted = "started"
	RewindItemDone    = "done"
	RewindItemLeft    = "skipped"
	RewindItemFailed  = "failed"
)

// RewindItemQuery picks items of a Rewind.
type RewindItemQuery struct {
	Status   string
	Result   string
	Q        string // part of the path
	Selected *bool
	IDs      []int64
	After    int64
	Limit    int
}

// RewindTally is how many items share these four values, and what the selected
// ones among them take.
type RewindTally struct {
	Status   string
	Selected bool
	NewFiles string
	Result   string
	Items    int64
	// Bytes is the room the run needs for them: the content it writes, or the
	// content it keeps as a version, whichever is more.
	Bytes int64
}

// RewindHour is what happened in one hour.
type RewindHour struct {
	AtMs                                int64
	Modified, Deleted, Created, Renamed int64
}

// RewindAccount is one account's changes since a moment.
type RewindAccount struct {
	UserID  int64
	Changes int64
	LastMs  int64
}

// Judge gives the item a status and why it is that.
func (i *RewindItem) Judge(status, reason string) { i.Status, i.Reason = status, reason }

// GoesBackTo makes v the content the item goes back to.
func (i *RewindItem) GoesBackTo(v *NodeVersion) {
	id, at, size := v.ID, v.CreatedAt.UnixMilli(), v.Size
	i.VersionID, i.VersionMs, i.SizeThen = &id, &at, &size
}
