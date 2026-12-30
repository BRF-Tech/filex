package model

// FileRule is one row of file_rules (migration 00190): what somebody wants
// done, by itself, with the files that arrive in a folder or are in it at a
// time of day. internal/rules reads the JSON columns and runs it. Times are
// unix milliseconds, 0 for never.
type FileRule struct {
	ID       int64
	TenantID *int64
	OwnerID  int64
	// OwnerUID tells the owner from a later account with the same number.
	OwnerUID  string
	OwnerName string
	Name      string
	Enabled   bool
	// Trigger is RuleArrive or RuleSchedule.
	Trigger   string
	StorageID int64
	// FolderNodeID is the watched folder's row, 0 for the top of the storage.
	FolderNodeID int64
	FolderPath   string
	Subfolders   bool

	ConditionsJSON string
	ActionsJSON    string
	ScheduleJSON   string
	TimeZone       string

	NextDueMs int64
	// SinceMs: nothing that arrived before it is looked at.
	SinceMs  int64
	Revision int

	// Approval is what an administrator said about a rule that puts files in
	// the trash, ApprovedDigest what exactly they said yes to.
	Approval       string
	ApprovedDigest string
	AskedMs        int64
	DecidedBy      *int64
	DecidedName    string
	DecidedMs      int64
	DecisionNote   string

	// PausedCode is why the rule was stopped by filex or an administrator.
	PausedCode string
	PausedMs   int64
	FailStreak int

	Runs      int64
	Files     int64
	Failed    int64
	LastRunMs int64
	LastState string
	LastCode  string

	CreatedMs int64
	UpdatedMs int64
}

// What starts a FileRule.
const (
	RuleArrive   = "arrive"
	RuleSchedule = "schedule"
)

// The approvals of a FileRule.
const (
	RuleApprovalNone     = "none"
	RuleApprovalPending  = "pending"
	RuleApprovalApproved = "approved"
	RuleApprovalRejected = "rejected"
)

// FileRuleRun is one row of file_rule_runs: one file a rule took up.
type FileRuleRun struct {
	ID           int64
	RuleID       int64
	RuleRevision int
	TriggerKey   string
	NodeID       int64
	Path         string
	State        string
	Step         int
	OpID         int64
	Code         string
	DestPath     string
	Seen         string
	Attempts     int
	Notice       int
	NotBeforeMs  int64
	CreatedMs    int64
	EndedMs      int64
}

// The states of a FileRuleRun.
const (
	RuleRunWaiting = "waiting"
	RuleRunRunning = "running"
	RuleRunDone    = "done"
	RuleRunFailed  = "failed"
	RuleRunSkipped = "skipped"
)

// RuleNoMatch is the code of a run whose file did not meet the conditions
// once it could be read. It is no part of the history: the row only keeps the
// arrival from being taken up again.
const RuleNoMatch = "no_match"

// FileRuleFilter narrows ListFileRules; zero fields do not.
type FileRuleFilter struct {
	OwnerID   int64
	TenantID  *int64
	StorageID int64
}
