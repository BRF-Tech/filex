// Package rules runs what people want done with their files by themselves
// (GitHub #101, docs/RULES.md): "a PDF that arrives in Inbox goes to
// Accounting", "every night, what is older than 90 days goes to the trash".
//
// A rule is its owner's: every run is judged as they are at that moment, by
// the same doors a click of theirs goes through (Doer, handlers/rules_do.go).
//
// ⚠⚠ Four things this package is built around:
//
//   - Arrivals are read from the journal of changes (file_changes), the one
//     place every way in passes, the storage scan included. The journal is
//     written for a watched storage whatever the protection period says
//     (internal/history).
//   - The journal's numbers are no cursor: a line with a lower number may
//     become visible after one with a higher. The last ten minutes are read
//     again at every pass, and the runs' unique key drops what was seen.
//   - The queue asks nobody's permission. A rule never puts a job on it
//     itself; the owner asks, at the door.
//   - A change a rule made starts no rule, so two rules cannot chase a file.
package rules

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path"
	"strings"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
)

// What a rule may ask for.
const (
	ActTag    = "tag"
	ActNotify = "notify"
	ActCopy   = "copy"
	ActMove   = "move"
	ActTrash  = "trash"
)

// Limits.
const (
	// MaxRules is how many rules one person has.
	MaxRules = 50
	// MaxActions is how many things one rule does.
	MaxActions = 3
	// MaxTags is how many tags one action adds.
	MaxTags = 20
	// PerHour is how many files a rule takes up in an hour before it stops
	// itself: a condition that was meant for ten files and fits ten thousand.
	PerHour = 500
	// MaxFailures is how many runs fail one after the other before it does.
	MaxFailures = 10
	// PreviewRows is how many files a preview lists; it counts all of them.
	PreviewRows = 200
)

// Why a rule stopped, or did not do something with a file. The sentences are
// the catalogue's `server.error.file_rule_<code>`.
const (
	CodeFolderGone    = "folder_gone"
	CodeOwnerInactive = "owner_inactive"
	CodeNoAccess      = "no_access"
	CodeReadOnly      = "read_only"
	CodeQuota         = "quota"
	CodeEncrypted     = "encrypted"
	CodeLocked        = "locked"
	CodeDestInside    = "dest_inside_source"
	CodeTooMany       = "too_many"
	CodeTooManyErrors = "too_many_errors"
	CodeMovedAway     = "moved_away"
	CodeChanged       = "changed_meanwhile"
	CodeBadSchedule   = "bad_schedule"
	CodeOff           = "rules_off"
	CodeStopped       = "stopped"
	CodeAdminOff      = "admin_off"
	CodeApproval      = "awaiting_approval"
	CodeNotFinished   = "not_finished"
	CodeNoTrash       = "no_trash"
	CodeNothing       = "nothing_to_do"
	CodeCancelled     = "cancelled"
	CodeOpFailed      = "op_failed"
	CodeUnavailable   = "unavailable"
)

// Codes is every one of them, for the test that each has its sentence.
var Codes = []string{
	CodeFolderGone, CodeOwnerInactive, CodeNoAccess, CodeReadOnly, CodeQuota, CodeEncrypted, CodeLocked, CodeDestInside,
	CodeTooMany, CodeTooManyErrors, CodeMovedAway, CodeChanged, CodeBadSchedule, CodeOff, CodeStopped, CodeAdminOff,
	CodeApproval, CodeNotFinished, CodeNoTrash, CodeNothing, CodeCancelled, CodeOpFailed, CodeUnavailable,
}

// Conditions are which files a rule is about: all that are set must hold.
type Conditions struct {
	// Name is a pattern for the whole name: * for any run of characters, ?
	// for one. Upper and lower case are one.
	Name       string   `json:"name,omitempty"`
	Extensions []string `json:"extensions,omitempty"`
	MinSize    *int64   `json:"min_size,omitempty"`
	MaxSize    *int64   `json:"max_size,omitempty"`
	// OlderThanDays asks for a file last changed longer ago than this. A
	// schedule's only: what just arrived is not old.
	OlderThanDays *int `json:"older_than_days,omitempty"`
}

// Tag is a tag an action adds: model.TagPersonal or model.TagTeam.
type Tag struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// Action is one thing a rule does. Copy and move name a folder by its row, as
// the watched folder is (NodeID 0: the top of the storage); Path is where it
// was when the rule was saved.
type Action struct {
	Type      string `json:"type"`
	Tags      []Tag  `json:"tags,omitempty"`
	StorageID int64  `json:"storage_id,omitempty"`
	NodeID    int64  `json:"node_id,omitempty"`
	Path      string `json:"path,omitempty"`
}

// Parsed is a FileRule with its JSON read.
type Parsed struct {
	*model.FileRule
	Cond    Conditions
	Actions []Action
	When    Schedule
}

// Parse reads a rule's JSON columns.
func Parse(r *model.FileRule) (*Parsed, error) {
	p := &Parsed{FileRule: r}
	if err := json.Unmarshal([]byte(r.ConditionsJSON), &p.Cond); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(r.ActionsJSON), &p.Actions); err != nil {
		return nil, err
	}
	if r.Trigger == model.RuleSchedule {
		if err := json.Unmarshal([]byte(r.ScheduleJSON), &p.When); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// Store writes the parsed half back into the JSON columns.
func (p *Parsed) Store() error {
	c, err := json.Marshal(p.Cond)
	if err != nil {
		return err
	}
	a, err := json.Marshal(p.Actions)
	if err != nil {
		return err
	}
	w, err := json.Marshal(p.When)
	if err != nil {
		return err
	}
	p.ConditionsJSON, p.ActionsJSON, p.ScheduleJSON = string(c), string(a), string(w)
	return nil
}

// Deletes reports whether the rule puts files in the trash: such a rule runs
// only with an administrator's approval.
func (p *Parsed) Deletes() bool { return p.has(ActTrash) }

// Takes reports whether the rule takes files out of the folder.
func (p *Parsed) Takes() bool { return p.has(ActTrash) || p.has(ActMove) }

func (p *Parsed) has(what string) bool {
	for _, a := range p.Actions {
		if a.Type == what {
			return true
		}
	}
	return false
}

// Digest is what an administrator approves: the folder, the time, the
// conditions and the actions. The name is not in it, nor are the folders'
// paths: a folder that is renamed is the same folder.
func (p *Parsed) Digest() string {
	acts := make([]Action, len(p.Actions))
	for i, a := range p.Actions {
		a.Path = ""
		acts[i] = a
	}
	tenant := int64(0)
	if p.TenantID != nil {
		tenant = *p.TenantID // its administrators are who said yes
	}
	b, _ := json.Marshal(struct {
		Tenant     int64
		Trigger    string
		StorageID  int64
		Folder     int64
		Subfolders bool
		Cond       Conditions
		Actions    []Action
		When       Schedule
		Zone       string
	}{tenant, p.Trigger, p.StorageID, p.FolderNodeID, p.Subfolders, p.Cond, acts, p.When, p.TimeZone})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// MayRun reports whether nothing about the rule itself keeps it from running:
// it is on, not stopped, and if it deletes, approved exactly as it is now.
//
// ⚠⚠ The ONE question about the approval. Nothing else decides it: whoever
// writes a rule, by whatever door, writes a digest that does not fit and the
// rule does not run.
func (p *Parsed) MayRun() (code string, ok bool) {
	switch {
	case !p.Enabled:
		return CodeStopped, false
	case p.PausedCode != "" && p.PausedCode != CodeTooMany:
		return p.PausedCode, false
	case !p.Approved():
		return CodeApproval, false
	}
	return "", true
}

// Approved reports whether the rule needs no approval, or has it for what it
// does now.
func (p *Parsed) Approved() bool {
	return !p.Deletes() || (p.Approval == model.RuleApprovalApproved && p.ApprovedDigest == p.Digest())
}

// NameFits reports whether a name meets the name and the extensions.
func (c Conditions) NameFits(name string) bool {
	low := strings.ToLower(name)
	if c.Name != "" && !glob(strings.ToLower(c.Name), low) {
		return false
	}
	if len(c.Extensions) == 0 {
		return true
	}
	for _, e := range c.Extensions {
		if strings.HasSuffix(low, "."+strings.ToLower(strings.TrimPrefix(e, "."))) {
			return true
		}
	}
	return false
}

// Fits reports whether a file meets every condition.
func (c Conditions) Fits(n *model.Node, now time.Time) bool {
	switch {
	case !c.NameFits(n.Name),
		c.MinSize != nil && n.Size < *c.MinSize,
		c.MaxSize != nil && n.Size > *c.MaxSize:
		return false
	case c.OlderThanDays != nil && *c.OlderThanDays > 0:
		at := Modified(n)
		return !at.IsZero() && at.Before(now.AddDate(0, 0, -*c.OlderThanDays))
	}
	return true
}

// Modified is when a file last changed, as the lists show it.
func Modified(n *model.Node) time.Time {
	if n.BackendMtime != nil && !n.BackendMtime.IsZero() {
		return *n.BackendMtime
	}
	return n.UpdatedAt
}

// glob matches the whole of name: * any run of characters, ? one.
func glob(pattern, name string) bool {
	p, n := []rune(pattern), []rune(name)
	pi, ni, star, mark := 0, 0, -1, 0
	for ni < len(n) {
		switch {
		case pi < len(p) && p[pi] == '*':
			star, mark = pi, ni
			pi++
		case pi < len(p) && (p[pi] == '?' || p[pi] == n[ni]):
			pi++
			ni++
		case star >= 0:
			mark++
			pi, ni = star+1, mark
		default:
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

// Rel is a catalogue path without its slashes at the ends.
func Rel(p string) string { return strings.Trim(p, "/") }

// Inside reports whether the file at rel is in the folder dir, or with deep
// anywhere below it.
func Inside(dir, rel string, deep bool) bool {
	dir, rel = Rel(dir), Rel(rel)
	parent := path.Dir(rel)
	if parent == "." {
		parent = ""
	}
	if parent == dir {
		return rel != ""
	}
	return deep && rel != "" && (dir == "" || strings.HasPrefix(rel, dir+"/"))
}

// Covers reports whether files that land in the folder dest would be watched
// by a rule on dir.
func Covers(dir, dest string, deep bool) bool {
	dir, dest = Rel(dir), Rel(dest)
	return dir == dest || (deep && (dir == "" || strings.HasPrefix(dest, dir+"/")))
}

// Switches is the administrator's setting about rules, in force at once when
// it is saved (instancesettings rules.enabled).
type Switches struct{ off atomic.Bool }

// SetEnabled turns rules on or off for everybody.
func (s *Switches) SetEnabled(on bool) { s.off.Store(!on) }

// Enabled is true until something says otherwise.
func (s *Switches) Enabled() bool { return s == nil || !s.off.Load() }
