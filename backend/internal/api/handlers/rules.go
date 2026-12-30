package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/rules"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/tagname"
)

// Rules is what somebody wants done with their files by itself (package rules
// has the design, rules_do.go does it, rules_admin.go is the administrator's
// half):
//
//	GET    /api/files/rules               → {rules, allowed, limits}
//	POST   /api/files/rules {rule}        → 201 {rule}
//	POST   /api/files/rules/preview {rule} → {matches, total, size, capped}
//	PUT    /api/files/rules/{id} {rule, with revision} → {rule}
//	DELETE /api/files/rules/{id}          → 204
//	POST   /api/files/rules/{id}/enable | pause | run → {rule}
//	GET    /api/files/rules/{id}/runs?before=         → {runs, next}
//
// A rule is one person's: anybody else's is answered like one that does not
// exist. An app's key has no person, and a caller confined to a folder is
// refused: a rule outlives the key that made it, and would act on the whole of
// what the person can reach.
//
// ⚠⚠ A rule that puts files in the trash is never switched on here, whatever
// the door: it asks (askApproval), and what it does not have it does not run
// with (rules.Parsed.MayRun, asked by the engine).
type Rules struct {
	ops      *aiOps
	switches *rules.Switches
	engine   *rules.Service
	// Notify tells administrators that a rule waits, and owners the answer.
	Notify notify.Service
	// MultiTenant: a rule works in its owner's tenant.
	MultiTenant bool
	// Off: this server runs no rules at all (demo mode).
	Off bool
}

// NewRules builds the surface.
func NewRules(store db.Store, resolver func(int64) (storage.Driver, error), sw *rules.Switches) *Rules {
	return &Rules{ops: newAIOps(store, resolver, nil, ""), switches: sw}
}

// AttachACL wires the permission resolver.
func (h *Rules) AttachACL(r *acl.Resolver) { h.ops.acl = r }

// AttachOps wires the explorer's copy, move and delete.
func (h *Rules) AttachOps(o *Ops) { h.ops.doors = &AIDoors{Ops: o, ACL: h.ops.acl} }

// AttachEngine wires what runs the rules, to be woken when one changes.
func (h *Rules) AttachEngine(s *rules.Service) { h.engine = s }

func (h *Rules) on() bool { return h.switches.Enabled() && !h.Off }

// Offered: the explorer shows rules to this caller.
func (h *Rules) Offered(ctx context.Context) bool {
	if auth.UserFrom(ctx) == nil || auth.TokenFrom(ctx).IsApp() || !h.on() {
		return false
	}
	_, confined := callerRoot(ctx)
	return !confined
}

// ── what the surface reads and answers ───────────────────────────────────────

type ruleTrigger struct {
	Type       string `json:"type" jsonschema:"arrive = a file comes into the folder; schedule = at a time"`
	Folder     string `json:"folder" jsonschema:"adapter:// path of the folder the rule is about"`
	Subfolders bool   `json:"subfolders,omitempty" jsonschema:"the folders below it too"`
	Every      string `json:"every,omitempty" jsonschema:"schedule: hour, day or week"`
	At         string `json:"at,omitempty" jsonschema:"schedule: the time as HH:MM (an hourly one uses the minutes)"`
	Weekday    int    `json:"weekday,omitempty" jsonschema:"schedule, weekly: 1 = Monday to 7 = Sunday"`
	TimeZone   string `json:"time_zone,omitempty" jsonschema:"schedule: an IANA time zone such as Europe/Istanbul (default: yours, else UTC)"`
}

type ruleAction struct {
	Type   string      `json:"type" jsonschema:"tag, notify, copy, move or trash"`
	Tags   []rules.Tag `json:"tags,omitempty" jsonschema:"tag: the tags to add, each {name, kind: personal or team}"`
	Folder string      `json:"folder,omitempty" jsonschema:"copy, move: adapter:// path of the folder it goes to"`
}

// ruleBody is a rule as a client writes it.
type ruleBody struct {
	Name       string           `json:"name" jsonschema:"what you call it, 1 to 100 characters"`
	Enabled    *bool            `json:"enabled,omitempty" jsonschema:"false keeps it without running it (default true)"`
	Revision   int              `json:"revision,omitempty" jsonschema:"changing a rule: the revision you read; another one in between answers CHANGED_MEANWHILE"`
	Trigger    ruleTrigger      `json:"trigger" jsonschema:"when it runs, and on which folder"`
	Conditions rules.Conditions `json:"conditions" jsonschema:"which files: name (a pattern with * and ?), extensions, min_size, max_size (bytes), older_than_days (schedule only). All that are given must hold; none = every file"`
	Actions    []ruleAction     `json:"actions" jsonschema:"1 to 3, in order; after move or trash only notify may follow"`
}

type ruleState struct {
	Code    string    `json:"code"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}

type ruleApproval struct {
	// State: pending, approved or rejected.
	State     string     `json:"state"`
	AskedAt   *time.Time `json:"asked_at,omitempty"`
	DecidedBy string     `json:"decided_by,omitempty"`
	DecidedAt *time.Time `json:"decided_at,omitempty"`
	Note      string     `json:"note,omitempty"`
}

type ruleLastRun struct {
	At      time.Time `json:"at"`
	State   string    `json:"state,omitempty"`
	Code    string    `json:"code,omitempty"`
	Message string    `json:"message,omitempty"`
}

type ruleOwner struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Tenant string `json:"tenant,omitempty"`
}

// ruleView is a rule as the surface answers it: to its owner and to an
// administrator alike.
type ruleView struct {
	ID         int64            `json:"id"`
	Name       string           `json:"name"`
	Enabled    bool             `json:"enabled"`
	Revision   int              `json:"revision"`
	Trigger    ruleTrigger      `json:"trigger"`
	Conditions rules.Conditions `json:"conditions"`
	Actions    []ruleAction     `json:"actions"`
	// Status is where it stands in one word: on, off, paused,
	// awaiting_approval or rejected.
	Status   string        `json:"status"`
	Paused   *ruleState    `json:"paused"`
	Deletes  bool          `json:"deletes"`
	Approval *ruleApproval `json:"approval"`
	Runs     int64         `json:"runs"`
	Files    int64         `json:"files"`
	Failed   int64         `json:"failed"`
	LastRun  *ruleLastRun  `json:"last_run"`
	NextRun  *time.Time    `json:"next_run"`
	Created  time.Time     `json:"created_at"`
	// The administrator's list only.
	Owner     *ruleOwner `json:"owner,omitempty"`
	Decidable *bool      `json:"decidable,omitempty"`
}

type ruleRunView struct {
	ID      int64      `json:"id"`
	Path    string     `json:"path"`
	State   string     `json:"state"`
	Code    string     `json:"code,omitempty"`
	Message string     `json:"message,omitempty"`
	Dest    string     `json:"dest,omitempty"`
	At      time.Time  `json:"at"`
	EndedAt *time.Time `json:"ended_at,omitempty"`
}

func ruleTime(ms int64) *time.Time {
	if ms <= 0 {
		return nil
	}
	t := time.UnixMilli(ms).UTC()
	return &t
}

func ruleSaid(lang, code string) string {
	if code == "" {
		return ""
	}
	return apierr.Text(lang, "file_rule_"+code, nil)
}

// folderNow is where a folder a rule names is now, "" when it is gone.
func (h *Rules) folderNow(ctx context.Context, storageID, nodeID int64, was string) string {
	st, err := h.ops.store.GetStorage(ctx, storageID)
	if err != nil || st == nil {
		return ""
	}
	if nodeID != 0 {
		if n, err := h.ops.store.GetNode(ctx, nodeID); err == nil && n != nil && n.DeletedAt == nil {
			was = n.Path
		}
	}
	return joinAdapterPath(st.Name, rules.Rel(was))
}

func (h *Rules) view(r *http.Request, row *model.FileRule) (*ruleView, error) {
	p, err := rules.Parse(row)
	if err != nil {
		return nil, err
	}
	ctx, lang := r.Context(), langOf(r)
	// Somebody who lost a folder is shown the name they knew it by.
	now := func(node int64) int64 {
		if p.PausedCode == rules.CodeNoAccess {
			return 0
		}
		return node
	}
	v := &ruleView{
		ID: p.ID, Name: p.Name, Enabled: p.Enabled, Revision: p.Revision, Conditions: p.Cond, Deletes: p.Deletes(),
		Trigger: ruleTrigger{Type: p.Trigger, Folder: h.folderNow(ctx, p.StorageID, now(p.FolderNodeID), p.FolderPath), Subfolders: p.Subfolders},
		Actions: make([]ruleAction, 0, len(p.Actions)),
		Runs:    p.Runs, Files: p.Files, Failed: p.Failed, Created: time.UnixMilli(p.CreatedMs).UTC(), Status: "on",
	}
	if p.Trigger == model.RuleSchedule {
		v.Trigger.Every, v.Trigger.At, v.Trigger.Weekday, v.Trigger.TimeZone = p.When.Every, p.When.At, p.When.Weekday, p.TimeZone
	}
	for _, a := range p.Actions {
		out := ruleAction{Type: a.Type, Tags: a.Tags}
		if a.Type == rules.ActCopy || a.Type == rules.ActMove {
			out.Folder = h.folderNow(ctx, a.StorageID, now(a.NodeID), a.Path)
		}
		v.Actions = append(v.Actions, out)
	}
	if p.PausedCode != "" {
		v.Paused = &ruleState{Code: p.PausedCode, Message: ruleSaid(lang, p.PausedCode), At: time.UnixMilli(p.PausedMs).UTC()}
	}
	if p.Deletes() && p.Approval != model.RuleApprovalNone {
		a := &ruleApproval{State: p.Approval, AskedAt: ruleTime(p.AskedMs), DecidedBy: p.DecidedName, DecidedAt: ruleTime(p.DecidedMs), Note: p.DecisionNote}
		if a.State == model.RuleApprovalApproved && !p.Approved() {
			a.State = model.RuleApprovalPending
		}
		v.Approval = a
	}
	switch {
	case !p.Enabled:
		v.Status = "off"
	case p.PausedCode != "":
		v.Status = "paused"
	case !p.Approved() && p.Approval == model.RuleApprovalRejected:
		v.Status = "rejected"
	case !p.Approved():
		v.Status = "awaiting_approval"
	case p.Trigger == model.RuleSchedule && h.on():
		v.NextRun = ruleTime(p.NextDueMs)
	}
	if p.LastRunMs > 0 {
		v.LastRun = &ruleLastRun{At: time.UnixMilli(p.LastRunMs).UTC(), State: p.LastState, Code: p.LastCode, Message: ruleSaid(lang, p.LastCode)}
	}
	return v, nil
}

func (h *Rules) answer(w http.ResponseWriter, r *http.Request, status int, id int64) {
	row, err := h.ops.store.GetFileRule(r.Context(), id)
	if err != nil {
		writeInternal(w, r, "read a rule", err)
		return
	}
	v, err := h.view(r, row)
	if err != nil {
		writeInternal(w, r, "read a rule", err)
		return
	}
	writeJSON(w, status, map[string]any{"rule": v})
}

// ── who asks ─────────────────────────────────────────────────────────────────

// person is the caller, with the surface open to them; nil once refused.
func (h *Rules) person(w http.ResponseWriter, r *http.Request) *model.User {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeError(w, r, http.StatusUnauthorized, "unauthorized", nil)
		return nil
	}
	if auth.TokenFrom(r.Context()).IsApp() {
		writeRuleError(w, r, http.StatusForbidden, "no_person", nil)
		return nil
	}
	if _, confined := callerRoot(r.Context()); confined {
		refuseOutsideRoot(w, r)
		return nil
	}
	return u
}

// personWithRules is person where rules are on.
func (h *Rules) personWithRules(w http.ResponseWriter, r *http.Request) *model.User {
	u := h.person(w, r)
	if u != nil && !h.on() {
		writeRuleError(w, r, http.StatusForbidden, rules.CodeOff, nil)
		return nil
	}
	return u
}

func writeRuleError(w http.ResponseWriter, r *http.Request, status int, code string, params apierr.Params) {
	key := "file_rule_" + code
	writeError(w, r, status, key, params, "code", strings.ToUpper(code))
}

func ruleNotFound(w http.ResponseWriter, r *http.Request) {
	writeRuleError(w, r, http.StatusNotFound, "not_found", nil)
}

// mine is the caller's rule with the id of the path; nil once answered.
func (h *Rules) mine(w http.ResponseWriter, r *http.Request, u *model.User) *rules.Parsed {
	id, ok := opID(w, r)
	if !ok {
		return nil
	}
	row, err := h.ops.store.GetFileRule(r.Context(), id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeInternal(w, r, "read a rule", err)
		return nil
	}
	uid, uerr := h.ops.store.EnsureUserUID(r.Context(), u.ID)
	if uerr != nil {
		writeInternal(w, r, "read an account", uerr)
		return nil
	}
	if err != nil || row == nil || row.OwnerID != u.ID || row.OwnerUID != uid {
		ruleNotFound(w, r)
		return nil
	}
	return h.parsed(w, r, row)
}

func (h *Rules) parsed(w http.ResponseWriter, r *http.Request, row *model.FileRule) *rules.Parsed {
	p, err := rules.Parse(row)
	if err != nil {
		writeInternal(w, r, "read a rule", err)
		return nil
	}
	return p
}

// mayDelete asks a key for `delete` where the rule deletes: a key that may not
// put a file in the trash does not have a rule do it.
func mayDelete(w http.ResponseWriter, r *http.Request, p *rules.Parsed) bool {
	return !p.Deletes() || auth.AllowVerb(w, r, auth.VerbDelete)
}

// ── reading a rule ───────────────────────────────────────────────────────────

// ruleProblem is why a rule cannot be saved: a code of the catalogue
// (server.error.file_rule_<code>).
type ruleProblem struct {
	code   string
	params apierr.Params
	later  bool
}

func (p *ruleProblem) write(w http.ResponseWriter, r *http.Request) {
	status := http.StatusBadRequest
	if p.later {
		status = http.StatusServiceUnavailable
	}
	writeRuleError(w, r, status, p.code, p.params)
}

func problemOf(no *rules.Refusal) *ruleProblem {
	if no == nil {
		return nil
	}
	return &ruleProblem{code: no.Code, later: no.Retry}
}

const (
	ruleNameMax  = 100
	ruleExtsMax  = 50
	ruleNoteMax  = 500
	ruleDaysMax  = 36500
	ruleRunsPage = 50
)

// folder reads a folder a rule names, as the caller.
func (h *Rules) folder(ctx context.Context, at string) (*model.Storage, *model.Node, string, *ruleProblem) {
	if !strings.Contains(at, "://") {
		return nil, nil, "", &ruleProblem{code: "no_folder"}
	}
	st, rel, err := h.ops.resolveStorage(ctx, at)
	if err != nil {
		// One answer for a folder that is not there and one that is not theirs.
		return nil, nil, "", &ruleProblem{code: rules.CodeNoAccess}
	}
	if no := h.Folder(ctx, st.ID, rel); no != nil {
		return nil, nil, "", problemOf(no)
	}
	if rel == "" {
		return st, nil, "", nil
	}
	n, err := catalogueOnDemand(ctx, h.ops.store, h.ops.resolver, h.ops.sync(), st.ID, rel)
	if err != nil || n == nil || n.Type != model.NodeTypeDirectory || n.DeletedAt != nil {
		return nil, nil, "", &ruleProblem{code: rules.CodeNoAccess}
	}
	return st, n, rel, nil
}

func nodeID(n *model.Node) int64 {
	if n == nil {
		return 0
	}
	return n.ID
}

// read checks a rule as it was sent, as the caller, and makes a row of it.
func (h *Rules) read(ctx context.Context, u *model.User, b *ruleBody) (*rules.Parsed, *ruleProblem) {
	name := strings.TrimSpace(b.Name)
	if name == "" || utf8.RuneCountInString(name) > ruleNameMax {
		return nil, &ruleProblem{code: "bad_name", params: apierr.Params{"max": strconv.Itoa(ruleNameMax)}}
	}
	p := &rules.Parsed{FileRule: &model.FileRule{
		Name: name, Enabled: b.Enabled == nil || *b.Enabled, Trigger: b.Trigger.Type, Subfolders: b.Trigger.Subfolders,
		OwnerID: u.ID, OwnerName: u.Label(), TenantID: u.ProviderID, Approval: model.RuleApprovalNone,
	}}
	var bad *ruleProblem
	if p.Cond, bad = readRuleConditions(b.Conditions, b.Trigger.Type); bad != nil {
		return nil, bad
	}
	switch b.Trigger.Type {
	case model.RuleArrive:
	case model.RuleSchedule:
		p.When = rules.Schedule{Every: b.Trigger.Every, At: b.Trigger.At}
		if b.Trigger.Every == rules.EveryWeek {
			p.When.Weekday = b.Trigger.Weekday
		}
		for _, z := range []string{b.Trigger.TimeZone, u.Timezone, "UTC"} {
			if p.TimeZone = z; z != "" {
				break
			}
		}
		if _, err := p.When.Next(p.TimeZone, time.Now()); err != nil {
			return nil, &ruleProblem{code: rules.CodeBadSchedule}
		}
	default:
		return nil, &ruleProblem{code: "bad_trigger"}
	}
	st, n, rel, bad := h.folder(ctx, b.Trigger.Folder)
	if bad != nil {
		return nil, bad
	}
	p.StorageID, p.FolderNodeID, p.FolderPath = st.ID, nodeID(n), "/"+rel
	if len(b.Actions) == 0 || len(b.Actions) > rules.MaxActions {
		return nil, &ruleProblem{code: "bad_actions", params: apierr.Params{"max": strconv.Itoa(rules.MaxActions)}}
	}
	for _, a := range b.Actions {
		if p.Takes() && a.Type != rules.ActNotify {
			return nil, &ruleProblem{code: "action_after_move"}
		}
		act, bad := h.readAction(ctx, p, st, rel, a)
		if bad != nil {
			return nil, bad
		}
		p.Actions = append(p.Actions, act)
	}
	if err := p.Store(); err != nil {
		return nil, &ruleProblem{code: "bad_request"}
	}
	return p, nil
}

func (h *Rules) readAction(ctx context.Context, p *rules.Parsed, st *model.Storage, rel string, a ruleAction) (rules.Action, *ruleProblem) {
	out := rules.Action{Type: a.Type}
	can := func(at *model.Storage, rel string, need perm.Perm) *ruleProblem {
		if h.ops.acl != nil && need != "" && !aclCanStorage(ctx, h.ops.acl, at, rel, need).ok {
			return &ruleProblem{code: rules.CodeNoAccess}
		}
		if need == "" && !h.ops.allow(ctx, at, rel, acl.LevelEditor) {
			return &ruleProblem{code: rules.CodeNoAccess}
		}
		return nil
	}
	switch a.Type {
	case rules.ActNotify:
	case rules.ActTag:
		if len(a.Tags) == 0 || len(a.Tags) > rules.MaxTags {
			return out, &ruleProblem{code: "bad_tags", params: apierr.Params{"max": strconv.Itoa(rules.MaxTags)}}
		}
		for _, t := range a.Tags {
			name, err := tagname.Clean(t.Name)
			if err != nil || !model.ValidTagKind(t.Kind) {
				return out, &ruleProblem{code: "bad_tags", params: apierr.Params{"max": strconv.Itoa(rules.MaxTags)}}
			}
			if t.Kind == model.TagTeam && !h.ops.allow(ctx, st, rel, acl.LevelEditor) {
				return out, &ruleProblem{code: rules.CodeNoAccess}
			}
			out.Tags = append(out.Tags, rules.Tag{Name: name, Kind: t.Kind})
		}
		if h.ops.acl != nil && !aclCanStorage(ctx, h.ops.acl, st, rel, perm.FilesTag).ok {
			return out, &ruleProblem{code: rules.CodeNoAccess}
		}
	case rules.ActTrash:
		if st.ReadOnly {
			return out, &ruleProblem{code: rules.CodeReadOnly}
		}
		if bad := can(st, rel, perm.FilesDelete); bad != nil {
			return out, bad
		}
		if no := h.hasTrash(st.ID); no != nil {
			return out, problemOf(no)
		}
	case rules.ActCopy, rules.ActMove:
		dst, n, drel, bad := h.folder(ctx, a.Folder)
		if bad != nil {
			return out, bad
		}
		// A file it puts where it watches would be there for the next pass.
		if dst.ID == p.StorageID && rules.Covers(p.FolderPath, drel, p.Subfolders) {
			return out, &ruleProblem{code: rules.CodeDestInside}
		}
		kind := ruleOpKind[a.Type]
		if dst.ReadOnly || (a.Type == rules.ActMove && st.ReadOnly) {
			return out, &ruleProblem{code: rules.CodeReadOnly}
		}
		if bad := can(st, rel, opSourcePerm(kind)); bad != nil {
			return out, bad
		}
		if bad := can(dst, drel, opDestPerm(kind)); bad != nil {
			return out, bad
		}
		out.StorageID, out.NodeID, out.Path = dst.ID, nodeID(n), "/"+drel
	default:
		return out, &ruleProblem{code: "bad_actions", params: apierr.Params{"max": strconv.Itoa(rules.MaxActions)}}
	}
	return out, nil
}

func readRuleConditions(c rules.Conditions, trigger string) (rules.Conditions, *ruleProblem) {
	bad := &ruleProblem{code: "bad_conditions"}
	c.Name = strings.TrimSpace(c.Name)
	if utf8.RuneCountInString(c.Name) > 255 || strings.Contains(c.Name, "/") || len(c.Extensions) > ruleExtsMax {
		return c, bad
	}
	var exts []string
	for _, e := range c.Extensions {
		e = strings.ToLower(strings.TrimLeft(strings.TrimSpace(e), "*."))
		if e == "" {
			continue
		}
		if len(e) > 32 || strings.ContainsAny(e, "/ *?") {
			return c, bad
		}
		exts = append(exts, e)
	}
	c.Extensions = exts
	if (c.MinSize != nil && *c.MinSize < 0) || (c.MaxSize != nil && *c.MaxSize < 0) ||
		(c.MinSize != nil && c.MaxSize != nil && *c.MinSize > *c.MaxSize) {
		return c, bad
	}
	if c.OlderThanDays != nil && (trigger != model.RuleSchedule || *c.OlderThanDays < 1 || *c.OlderThanDays > ruleDaysMax) {
		return c, bad
	}
	return c, nil
}

func ruleDecoder(w http.ResponseWriter, r *http.Request) *json.Decoder {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
}

// ── the person's half ────────────────────────────────────────────────────────

// List serves GET /api/files/rules.
func (h *Rules) List(w http.ResponseWriter, r *http.Request) {
	u := h.person(w, r)
	if u == nil {
		return
	}
	uid, err := h.ops.store.EnsureUserUID(r.Context(), u.ID)
	if err != nil {
		writeInternal(w, r, "read an account", err)
		return
	}
	rows, err := h.ops.store.ListFileRules(r.Context(), model.FileRuleFilter{OwnerID: u.ID})
	if err != nil {
		writeInternal(w, r, "list rules", err)
		return
	}
	out := make([]*ruleView, 0, len(rows))
	for _, row := range rows {
		if row.OwnerUID != uid {
			continue
		}
		v, err := h.view(r, row)
		if err != nil {
			writeInternal(w, r, "read a rule", err)
			return
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"rules": out, "allowed": h.on(),
		"limits": map[string]int{"rules": rules.MaxRules, "actions": rules.MaxActions, "tags": rules.MaxTags, "per_hour": rules.PerHour},
	})
}

// begin sets when a rule starts to look: from now on, never at what is there.
func begin(p *rules.Parsed) {
	now := time.Now()
	p.SinceMs, p.UpdatedMs, p.FailStreak, p.NextDueMs = now.UnixMilli(), now.UnixMilli(), 0, 0
	if p.Trigger == model.RuleSchedule {
		if next, err := p.When.Next(p.TimeZone, now); err == nil {
			p.NextDueMs = next.UnixMilli()
		}
	}
}

// askApproval puts a rule that deletes before the administrators, unless they
// said yes to exactly this; true when it has to be announced.
func askApproval(p *rules.Parsed) bool {
	if !p.Deletes() {
		p.Approval, p.ApprovedDigest, p.AskedMs = model.RuleApprovalNone, "", 0
		p.DecidedBy, p.DecidedName, p.DecidedMs, p.DecisionNote = nil, "", 0, ""
		return false
	}
	if p.Approved() || !p.Enabled {
		if !p.Approved() {
			p.Approval, p.ApprovedDigest = model.RuleApprovalNone, ""
		}
		return false
	}
	p.Approval, p.ApprovedDigest, p.AskedMs = model.RuleApprovalPending, "", time.Now().UnixMilli()
	p.DecidedBy, p.DecidedName, p.DecidedMs, p.DecisionNote = nil, "", 0, ""
	return true
}

// Create serves POST /api/files/rules.
func (h *Rules) Create(w http.ResponseWriter, r *http.Request) {
	u := h.personWithRules(w, r)
	if u == nil {
		return
	}
	var req ruleBody
	if err := ruleDecoder(w, r).Decode(&req); err != nil {
		writeRuleError(w, r, http.StatusBadRequest, "bad_request", nil)
		return
	}
	p, bad := h.read(r.Context(), u, &req)
	if bad != nil {
		bad.write(w, r)
		return
	}
	if !mayDelete(w, r, p) {
		return
	}
	have, err := h.ops.store.ListFileRules(r.Context(), model.FileRuleFilter{OwnerID: u.ID})
	if err != nil {
		writeInternal(w, r, "list rules", err)
		return
	}
	if len(have) >= rules.MaxRules {
		writeRuleError(w, r, http.StatusConflict, "too_many_rules", apierr.Params{"max": strconv.Itoa(rules.MaxRules)})
		return
	}
	if p.OwnerUID, err = h.ops.store.EnsureUserUID(r.Context(), u.ID); err != nil {
		writeInternal(w, r, "read an account", err)
		return
	}
	begin(p)
	p.CreatedMs = p.UpdatedMs
	asked := askApproval(p)
	row, err := h.ops.store.CreateFileRule(r.Context(), p.FileRule)
	if err != nil {
		writeInternal(w, r, "save a rule", err)
		return
	}
	h.changed(r, row, rules.AuditActionCreate, asked)
	h.answer(w, r, http.StatusCreated, row.ID)
}

// changed records what was done to a rule, asks the administrators when it has
// to be, and wakes the engine.
func (h *Rules) changed(r *http.Request, row *model.FileRule, action string, asked bool) {
	auth.SetAuditAction(r.Context(), action, rules.AuditTarget)
	auth.SetAuditTarget(r.Context(), strconv.FormatInt(row.ID, 10), row.Name)
	if p, err := rules.Parse(row); err == nil {
		what := make([]string, len(p.Actions))
		for i, a := range p.Actions {
			what[i] = a.Type
		}
		auth.AddAuditDetail(r.Context(), "actions", what)
	}
	auth.AddAuditDetail(r.Context(), "owner_id", row.OwnerID)
	if asked {
		auth.AddAuditDetail(r.Context(), "approval", model.RuleApprovalPending)
		h.announce(r.Context(), row)
	}
	h.engine.Wake()
}

// Update serves PUT /api/files/rules/{id}.
func (h *Rules) Update(w http.ResponseWriter, r *http.Request) {
	u := h.personWithRules(w, r)
	if u == nil {
		return
	}
	old := h.mine(w, r, u)
	if old == nil {
		return
	}
	var req ruleBody
	if err := ruleDecoder(w, r).Decode(&req); err != nil {
		writeRuleError(w, r, http.StatusBadRequest, "bad_request", nil)
		return
	}
	if req.Revision != old.Revision {
		writeRuleError(w, r, http.StatusConflict, rules.CodeChanged, nil)
		return
	}
	if req.Enabled == nil {
		req.Enabled = &old.Enabled
	}
	p, bad := h.read(r.Context(), u, &req)
	if bad != nil {
		bad.write(w, r)
		return
	}
	if !mayDelete(w, r, p) || !mayDelete(w, r, old) {
		return
	}
	p.ID, p.OwnerUID = old.ID, old.OwnerUID
	p.Approval, p.ApprovedDigest, p.AskedMs = old.Approval, old.ApprovedDigest, old.AskedMs
	p.DecidedBy, p.DecidedName, p.DecidedMs, p.DecisionNote = old.DecidedBy, old.DecidedName, old.DecidedMs, old.DecisionNote
	if old.PausedCode == rules.CodeAdminOff {
		p.PausedCode, p.PausedMs = old.PausedCode, old.PausedMs
	}
	begin(p)
	asked := askApproval(p)
	h.write(w, r, p, old.Revision, rules.AuditActionUpdate, asked)
}

// write saves a changed rule at the revision it was read at.
func (h *Rules) write(w http.ResponseWriter, r *http.Request, p *rules.Parsed, was int, action string, asked bool) {
	ok, err := h.ops.store.UpdateFileRule(r.Context(), p.FileRule, was)
	if err != nil {
		writeInternal(w, r, "save a rule", err)
		return
	}
	if !ok {
		writeRuleError(w, r, http.StatusConflict, rules.CodeChanged, nil)
		return
	}
	if !p.Enabled {
		if err := h.ops.store.SkipFileRuleRuns(r.Context(), p.ID, rules.CodeStopped, time.Now().UnixMilli()); err != nil {
			slog.Warn("rules: the runs of a stopped rule still wait", slog.Int64("rule", p.ID), slog.String("err", err.Error()))
		}
	}
	h.changed(r, p.FileRule, action, asked)
	h.answer(w, r, http.StatusOK, p.ID)
}

// Delete serves DELETE /api/files/rules/{id}.
func (h *Rules) Delete(w http.ResponseWriter, r *http.Request) {
	u := h.person(w, r)
	if u == nil {
		return
	}
	if p := h.mine(w, r, u); p != nil {
		h.remove(w, r, p)
	}
}

func (h *Rules) remove(w http.ResponseWriter, r *http.Request, p *rules.Parsed) {
	if err := h.ops.store.DeleteFileRule(r.Context(), p.ID); err != nil {
		writeInternal(w, r, "delete a rule", err)
		return
	}
	h.changed(r, p.FileRule, rules.AuditActionDelete, false)
	w.WriteHeader(http.StatusNoContent)
}

// Enable serves POST /api/files/rules/{id}/enable.
func (h *Rules) Enable(w http.ResponseWriter, r *http.Request) {
	u := h.personWithRules(w, r)
	if u == nil {
		return
	}
	p := h.mine(w, r, u)
	if p == nil || !mayDelete(w, r, p) {
		return
	}
	if p.PausedCode == rules.CodeAdminOff {
		writeRuleError(w, r, http.StatusForbidden, rules.CodeAdminOff, nil)
		return
	}
	waits := p.Enabled && p.Approval == model.RuleApprovalPending
	p.Enabled, p.PausedCode, p.PausedMs = true, "", 0
	begin(p)
	asked := askApproval(p) && !waits
	h.write(w, r, p, p.Revision, rules.AuditActionEnable, asked)
}

// Pause serves POST /api/files/rules/{id}/pause.
func (h *Rules) Pause(w http.ResponseWriter, r *http.Request) {
	u := h.person(w, r)
	if u == nil {
		return
	}
	p := h.mine(w, r, u)
	if p == nil {
		return
	}
	p.Enabled, p.UpdatedMs = false, time.Now().UnixMilli()
	askApproval(p)
	h.write(w, r, p, p.Revision, rules.AuditActionPause, false)
}

// Run serves POST /api/files/rules/{id}/run: a schedule's time is now.
func (h *Rules) Run(w http.ResponseWriter, r *http.Request) {
	u := h.personWithRules(w, r)
	if u == nil {
		return
	}
	p := h.mine(w, r, u)
	if p == nil || !mayDelete(w, r, p) {
		return
	}
	if p.Trigger != model.RuleSchedule {
		writeRuleError(w, r, http.StatusBadRequest, "schedule_only", nil)
		return
	}
	// ⚠⚠ The engine asks the same question again before every file.
	if code, ok := p.MayRun(); !ok || p.PausedCode != "" {
		if ok {
			code = p.PausedCode
		}
		writeRuleError(w, r, http.StatusConflict, code, nil)
		return
	}
	if open, err := h.ops.store.OpenFileRuleRuns(r.Context(), p.ID); err != nil {
		writeInternal(w, r, "read a rule's runs", err)
		return
	} else if open > 0 {
		writeRuleError(w, r, http.StatusConflict, "busy", nil)
		return
	}
	p.NextDueMs, p.UpdatedMs = time.Now().UnixMilli(), time.Now().UnixMilli()
	h.write(w, r, p, p.Revision, rules.AuditActionRun, false)
}

// Runs serves GET /api/files/rules/{id}/runs.
func (h *Rules) Runs(w http.ResponseWriter, r *http.Request) {
	u := h.person(w, r)
	if u == nil {
		return
	}
	if p := h.mine(w, r, u); p != nil {
		h.runs(w, r, p)
	}
}

func (h *Rules) runs(w http.ResponseWriter, r *http.Request, p *rules.Parsed) {
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	rows, err := h.ops.store.ListFileRuleRuns(r.Context(), p.ID, before, ruleRunsPage+1)
	if err != nil {
		writeInternal(w, r, "read a rule's runs", err)
		return
	}
	var next int64
	if len(rows) > ruleRunsPage {
		rows = rows[:ruleRunsPage]
		next = rows[ruleRunsPage-1].ID
	}
	name := ""
	if st, err := h.ops.store.GetStorage(r.Context(), p.StorageID); err == nil && st != nil {
		name = st.Name
	}
	lang := langOf(r)
	out := make([]ruleRunView, 0, len(rows))
	for _, x := range rows {
		v := ruleRunView{ID: x.ID, State: x.State, Code: x.Code, Message: ruleSaid(lang, x.Code), Dest: x.DestPath,
			At: time.UnixMilli(x.CreatedMs).UTC(), EndedAt: ruleTime(x.EndedMs)}
		if x.Path != "" {
			v.Path = joinAdapterPath(name, rules.Rel(x.Path))
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": out, "next": next})
}

type rulePreviewRow struct {
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	// Actions are what would be done with it, a copy's or a move's place in
	// Dest. A name that is taken there gets a free one.
	Actions []rulePreviewAction `json:"actions"`
}

type rulePreviewAction struct {
	Type string `json:"type"`
	Dest string `json:"dest,omitempty"`
}

// Preview serves POST /api/files/rules/preview: the files in the folder now
// that the rule fits. It changes nothing.
func (h *Rules) Preview(w http.ResponseWriter, r *http.Request) {
	u := h.personWithRules(w, r)
	if u == nil {
		return
	}
	var req ruleBody
	if err := ruleDecoder(w, r).Decode(&req); err != nil {
		writeRuleError(w, r, http.StatusBadRequest, "bad_request", nil)
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		req.Name = "-" // not a question yet
	}
	p, bad := h.read(r.Context(), u, &req)
	if bad != nil {
		bad.write(w, r)
		return
	}
	to := make([]string, len(p.Actions))
	for i, a := range req.Actions {
		if a.Type == rules.ActCopy || a.Type == rules.ActMove {
			to[i] = a.Folder
		}
	}
	out, no, err := h.fitting(r.Context(), p, to, nil)
	switch {
	case err != nil:
		writeInternal(w, r, "preview a rule", err)
	case no != nil:
		problemOf(no).write(w, r)
	default:
		writeJSON(w, http.StatusOK, out)
	}
}

type rulePreview struct {
	Matches []rulePreviewRow `json:"matches"`
	Total   int              `json:"total"`
	Size    int64            `json:"size"`
	Capped  bool             `json:"capped"`
	// Hidden is how many of them the one who asks may not see, when that is
	// not the owner: they are counted and not named.
	Hidden int `json:"hidden,omitempty"`
}

// fitting is the files a rule fits now, as its owner, who is on ctx, sees
// them. to is where each action puts a file, "" for nowhere; shown leaves the
// names out that the one who asks may not read (nil: the owner asks).
func (h *Rules) fitting(ctx context.Context, p *rules.Parsed, to []string, shown func(rel string) bool) (*rulePreview, *rules.Refusal, error) {
	sees, no := h.Sees(ctx, p.StorageID)
	if no != nil {
		return nil, no, nil
	}
	out, now := &rulePreview{Matches: []rulePreviewRow{}}, time.Now()
	files, total, err := rules.Files(ctx, h.ops.store, p.Scope(), rules.PreviewRows, func(n *model.Node) bool {
		if !p.Cond.Fits(n, now) || !sees(rules.Rel(n.Path)) {
			return false
		}
		out.Size += n.Size
		if shown != nil && !shown(rules.Rel(n.Path)) {
			out.Hidden++
			return false
		}
		return true
	})
	if err != nil {
		return nil, nil, err
	}
	st, err := h.ops.store.GetStorage(ctx, p.StorageID)
	if err != nil {
		return nil, nil, err
	}
	for _, n := range files {
		row := rulePreviewRow{Path: joinAdapterPath(st.Name, rules.Rel(n.Path)), Size: n.Size, Modified: rules.Modified(n).UTC()}
		for i, a := range p.Actions {
			act := rulePreviewAction{Type: a.Type}
			if to[i] != "" {
				name, dir := splitAdapterPath(to[i])
				act.Dest = joinAdapterPath(name, path.Join(dir, n.Name))
			}
			row.Actions = append(row.Actions, act)
		}
		out.Matches = append(out.Matches, row)
	}
	out.Total, out.Capped = total+out.Hidden, total > len(files)
	return out, nil, nil
}
