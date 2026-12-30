package handlers

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/rules"
)

// The administrator's half of Rules:
//
//	GET    /api/admin/rules                → {rules, enabled, waiting}
//	GET    /api/admin/rules/{id}/runs      → {runs, next}
//	GET    /api/admin/rules/{id}/preview   → {matches, total, size, capped, hidden?}
//	POST   /api/admin/rules/{id}/pause     → {rule}
//	POST   /api/admin/rules/{id}/resume    → {rule}
//	POST   /api/admin/rules/{id}/approve   — SESSION ONLY: {"revision": n, "note"?: "…"}
//	POST   /api/admin/rules/{id}/reject    — SESSION ONLY: {"revision": n, "note": "…"}
//	DELETE /api/admin/rules/{id}           → 204
//
// A tenant administrator has their own tenant's rules; another tenant's id
// answers 404, like one nobody has. The platform operator of a multi-tenant
// install sees every tenant's, may stop and delete any, and approves only the
// platform's own (e2e_policy_admin.go decides who the same way): what a
// tenant's rule may delete is that tenant's decision.
//
// An administrator changes nobody's rule: it acts with its owner's permission,
// so it does what its owner wrote.

func ruleDecidable(ctx context.Context, row *model.FileRule) bool {
	platform := e2ePlatformTenant(ctx)
	return platform == nil || row.TenantID == nil || *row.TenantID == *platform
}

// AdminList serves GET /api/admin/rules.
func (h *Rules) AdminList(w http.ResponseWriter, r *http.Request) {
	rows, err := h.ops.store.ListFileRules(r.Context(), model.FileRuleFilter{TenantID: e2eRequestTenant(r.Context())})
	if err != nil {
		writeInternal(w, r, "list rules", err)
		return
	}
	tenants := map[int64]string{}
	if e2ePlatformTenant(r.Context()) != nil {
		list, err := h.ops.store.ListProviders(r.Context())
		if err != nil {
			writeInternal(w, r, "list tenants", err)
			return
		}
		for _, p := range list {
			tenants[p.ID] = p.Name
		}
	}
	out, waiting := make([]*ruleView, 0, len(rows)), 0
	for _, row := range rows {
		v, err := h.view(r, row)
		if err != nil {
			writeInternal(w, r, "read a rule", err)
			return
		}
		v.Owner = &ruleOwner{ID: row.OwnerID, Name: row.OwnerName}
		if row.TenantID != nil {
			v.Owner.Tenant = tenants[*row.TenantID]
		}
		may := ruleDecidable(r.Context(), row)
		v.Decidable = &may
		if may && v.Status == "awaiting_approval" {
			waiting++
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": out, "enabled": h.on(), "waiting": waiting})
}

// theirs is the rule of the path, when the administrator has it.
func (h *Rules) theirs(w http.ResponseWriter, r *http.Request) *rules.Parsed {
	id, ok := opID(w, r)
	if !ok {
		return nil
	}
	tenant := e2eRequestTenant(r.Context())
	row, err := h.ops.store.GetFileRule(r.Context(), id)
	if err != nil || row == nil || (tenant != nil && (row.TenantID == nil || *row.TenantID != *tenant)) {
		ruleNotFound(w, r)
		return nil
	}
	return h.parsed(w, r, row)
}

// AdminRuns serves GET /api/admin/rules/{id}/runs.
func (h *Rules) AdminRuns(w http.ResponseWriter, r *http.Request) {
	if p := h.theirs(w, r); p != nil {
		h.runs(w, r, p)
	}
}

// AdminPreview serves GET /api/admin/rules/{id}/preview: what they say yes to,
// as files. The rule acts as its owner, so these are the files its owner would
// see; one this administrator may not open is counted and not named (a folder
// under a vault's lock, a storage their tenant does not have). What is in an
// encrypted folder is no rule's, and is not counted either.
//
// ⚠ Only for the one who decides: the platform operator does not read the
// names of a tenant's files here.
func (h *Rules) AdminPreview(w http.ResponseWriter, r *http.Request) {
	p := h.theirs(w, r)
	if p == nil {
		return
	}
	if !ruleDecidable(r.Context(), p.FileRule) {
		writeRuleError(w, r, http.StatusForbidden, "not_decidable", nil)
		return
	}
	asOwner, no := h.As(r.Context(), p.FileRule)
	if no == nil {
		no = h.whereNow(asOwner, p)
	}
	if no != nil {
		problemOf(no).write(w, r)
		return
	}
	shown, no := h.Sees(r.Context(), p.StorageID)
	if no != nil {
		if no.Retry {
			problemOf(no).write(w, r)
			return
		}
		shown = func(string) bool { return false }
	}
	to := make([]string, len(p.Actions))
	for i, a := range p.Actions {
		if a.Type == rules.ActCopy || a.Type == rules.ActMove {
			to[i] = h.folderNow(r.Context(), a.StorageID, a.NodeID, a.Path)
		}
	}
	out, no, err := h.fitting(asOwner, p, to, shown)
	switch {
	case err != nil:
		writeInternal(w, r, "preview a rule", err)
	case no != nil:
		problemOf(no).write(w, r)
	default:
		writeJSON(w, http.StatusOK, out)
	}
}

// whereNow puts the folder of a rule where it is now, and asks whether its
// owner, who is on ctx, still has it.
func (h *Rules) whereNow(ctx context.Context, p *rules.Parsed) *rules.Refusal {
	if p.FolderNodeID != 0 {
		n, err := h.ops.store.GetNode(ctx, p.FolderNodeID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return ruleLater(rules.CodeUnavailable)
		}
		if err != nil || n == nil || n.DeletedAt != nil {
			return ruleNo(rules.CodeFolderGone)
		}
		p.FolderPath = "/" + rules.Rel(n.Path)
	}
	return h.Folder(ctx, p.StorageID, rules.Rel(p.FolderPath))
}

// AdminPause serves POST /api/admin/rules/{id}/pause. Only an administrator
// ends it.
func (h *Rules) AdminPause(w http.ResponseWriter, r *http.Request) {
	p := h.theirs(w, r)
	if p == nil {
		return
	}
	if p.PausedCode == rules.CodeAdminOff {
		h.answer(w, r, http.StatusOK, p.ID)
		return
	}
	now := time.Now().UnixMilli()
	p.PausedCode, p.PausedMs, p.UpdatedMs = rules.CodeAdminOff, now, now
	if err := h.ops.store.SkipFileRuleRuns(r.Context(), p.ID, rules.CodeAdminOff, now); err != nil {
		writeInternal(w, r, "stop a rule", err)
		return
	}
	h.write(w, r, p, p.Revision, rules.AuditActionPause, false)
	h.send(r.Context(), notify.Event{
		Event: notify.EventRulePaused, Severity: notify.SeverityWarning, UserID: &p.OwnerID, Target: notify.SettingsTarget("rules"),
		Meta: map[string]any{"rule": p.Name, "rule_id": p.ID, "reason_code": "file_rule_" + rules.CodeAdminOff, "reason": rules.CodeAdminOff},
	})
}

// AdminResume serves POST /api/admin/rules/{id}/resume.
func (h *Rules) AdminResume(w http.ResponseWriter, r *http.Request) {
	p := h.theirs(w, r)
	if p == nil {
		return
	}
	if p.PausedCode != rules.CodeAdminOff {
		// What stopped it by itself is its owner's to put right.
		writeRuleError(w, r, http.StatusConflict, "not_admin_off", nil)
		return
	}
	p.PausedCode, p.PausedMs = "", 0
	begin(p)
	h.write(w, r, p, p.Revision, rules.AuditActionEnable, askApproval(p))
}

// AdminDelete serves DELETE /api/admin/rules/{id}.
func (h *Rules) AdminDelete(w http.ResponseWriter, r *http.Request) {
	if p := h.theirs(w, r); p != nil {
		h.remove(w, r, p)
	}
}

// Approve serves POST /api/admin/rules/{id}/approve.
func (h *Rules) Approve(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, model.RuleApprovalApproved)
}

// Reject serves POST /api/admin/rules/{id}/reject.
func (h *Rules) Reject(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, model.RuleApprovalRejected)
}

func (h *Rules) decide(w http.ResponseWriter, r *http.Request, answer string) {
	if !sessionOnly(w, r, "answering a rule that deletes files needs an administrator signed in to the admin panel; an API key cannot do it.", nil) {
		return
	}
	p := h.theirs(w, r)
	if p == nil {
		return
	}
	if !ruleDecidable(r.Context(), p.FileRule) {
		writeRuleError(w, r, http.StatusForbidden, "not_decidable", nil)
		return
	}
	var req struct {
		Revision int    `json:"revision"`
		Note     string `json:"note"`
	}
	if err := ruleDecoder(w, r).Decode(&req); err != nil {
		writeRuleError(w, r, http.StatusBadRequest, "bad_request", nil)
		return
	}
	note := strings.TrimSpace(req.Note)
	if utf8.RuneCountInString(note) > ruleNoteMax || (note == "" && answer == model.RuleApprovalRejected) {
		writeRuleError(w, r, http.StatusBadRequest, "bad_note", apierr.Params{"max": strconv.Itoa(ruleNoteMax)})
		return
	}
	if p.Approval != model.RuleApprovalPending || !p.Deletes() {
		writeRuleError(w, r, http.StatusConflict, "not_waiting", nil)
		return
	}
	// What they looked at is what they say yes to.
	if req.Revision != p.Revision {
		writeRuleError(w, r, http.StatusConflict, rules.CodeChanged, nil)
		return
	}
	u := auth.UserFrom(r.Context())
	was := p.Revision
	begin(p)
	p.Approval, p.ApprovedDigest, p.DecisionNote = answer, "", note
	p.DecidedName, p.DecidedMs = u.Label(), time.Now().UnixMilli()
	if u != nil && u.ID > 0 {
		p.DecidedBy = &u.ID
	}
	action := rules.AuditActionReject
	if answer == model.RuleApprovalApproved {
		p.ApprovedDigest, action = p.Digest(), rules.AuditActionApprove
	}
	ok, err := h.ops.store.DecideFileRule(r.Context(), p.FileRule, was)
	if err != nil {
		writeInternal(w, r, "answer a rule", err)
		return
	}
	if !ok {
		writeRuleError(w, r, http.StatusConflict, rules.CodeChanged, nil)
		return
	}
	if note != "" {
		auth.AddAuditDetail(r.Context(), "note", note)
	}
	h.changed(r, p.FileRule, action, false)
	h.send(r.Context(), notify.Event{
		Event: notify.EventRuleApprovalDecided, Severity: notify.SeverityInfo, UserID: &p.OwnerID, Target: notify.SettingsTarget("rules"),
		Meta: map[string]any{"rule": p.Name, "rule_id": p.ID, "decision": answer, "note": note, "decider": p.DecidedName},
	})
	h.answer(w, r, http.StatusOK, p.ID)
}

// announce tells the administrators that a rule waits for them: those of the
// rule's tenant one by one, or on a single-tenant install one broadcast, which
// the bell shows to administrators only.
func (h *Rules) announce(ctx context.Context, row *model.FileRule) {
	ev := notify.Event{
		Event: notify.EventRuleApprovalRequested, Severity: notify.SeverityInfo, Target: notify.DirTarget(rules.Rel(row.FolderPath)),
		Node: &notify.NodeRef{StorageID: row.StorageID, Path: rules.Rel(row.FolderPath), Name: ruleFolderName(row.FolderPath)},
		Meta: map[string]any{"rule": row.Name, "rule_id": row.ID, "requester": row.OwnerName},
	}
	if st, err := h.ops.store.GetStorage(ctx, row.StorageID); err == nil && st != nil {
		ev.Meta["storage"] = st.Name
		if ev.Node.Name == "" {
			ev.Node.Name = st.Name
		}
	}
	if !h.MultiTenant || row.TenantID == nil {
		h.send(ctx, ev)
		return
	}
	users, err := h.ops.store.ListUsersByProvider(ctx, *row.TenantID)
	if err != nil {
		slog.Warn("rules: the administrators could not be read", slog.String("err", err.Error()))
		return
	}
	sent := false
	for _, u := range users {
		if u != nil && u.IsAdmin() && u.Enabled {
			one, id := ev, u.ID
			one.UserID, one.NoWebhook = &id, sent
			h.send(ctx, one)
			sent = true
		}
	}
}

func ruleFolderName(p string) string {
	p = rules.Rel(p)
	return p[strings.LastIndexByte(p, '/')+1:]
}

func (h *Rules) send(ctx context.Context, ev notify.Event) {
	if h.Notify == nil {
		return
	}
	if _, err := h.Notify.Send(context.WithoutCancel(ctx), ev); err != nil {
		slog.Warn("rules: a notice was not sent", slog.String("event", string(ev.Event)), slog.String("err", err.Error()))
	}
}
