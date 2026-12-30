package handlers

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Rules for agents (handlers/rules.go), each run through the person's own
// handler: the key's owner makes them, with their permission. A key limited to
// a folder makes none, and one that may not delete makes none that does.

func (a *aiOps) ruleDoor(ctx context.Context, h func(*Rules) http.HandlerFunc, method, target string, id int64, body any) (doorAnswer, error) {
	if a.doors == nil || a.doors.Rules == nil {
		return doorsOff("rules"), nil
	}
	var params map[string]string
	if id != 0 {
		params = map[string]string{"id": strconv.FormatInt(id, 10)}
	}
	return a.door(ctx, h(a.doors.Rules), method, "/api/files/rules"+target, params, body), nil
}

// RulesList answers the caller's rules.
func (a *aiOps) RulesList(ctx context.Context) (doorAnswer, error) {
	return a.ruleDoor(ctx, func(h *Rules) http.HandlerFunc { return h.List }, http.MethodGet, "", 0, nil)
}

// RuleSave makes a rule, or with an id changes one.
func (a *aiOps) RuleSave(ctx context.Context, id int64, rule ruleBody) (doorAnswer, error) {
	if id != 0 {
		return a.ruleDoor(ctx, func(h *Rules) http.HandlerFunc { return h.Update }, http.MethodPut, fmt.Sprintf("/%d", id), id, rule)
	}
	return a.ruleDoor(ctx, func(h *Rules) http.HandlerFunc { return h.Create }, http.MethodPost, "", 0, rule)
}

// RulePreview answers the files a rule fits now.
func (a *aiOps) RulePreview(ctx context.Context, rule ruleBody) (doorAnswer, error) {
	return a.ruleDoor(ctx, func(h *Rules) http.HandlerFunc { return h.Preview }, http.MethodPost, "/preview", 0, rule)
}

// RuleState switches a rule on or off, or runs a scheduled one now.
func (a *aiOps) RuleState(ctx context.Context, id int64, state string) (doorAnswer, error) {
	var h func(*Rules) http.HandlerFunc
	switch state {
	case "enable":
		h = func(h *Rules) http.HandlerFunc { return h.Enable }
	case "pause":
		h = func(h *Rules) http.HandlerFunc { return h.Pause }
	case "run":
		h = func(h *Rules) http.HandlerFunc { return h.Run }
	default:
		return doorAnswer{}, badInput("state is enable, pause or run")
	}
	return a.ruleDoor(ctx, h, http.MethodPost, fmt.Sprintf("/%d/%s", id, state), id, nil)
}

// RuleDelete deletes a rule.
func (a *aiOps) RuleDelete(ctx context.Context, id int64) (doorAnswer, error) {
	return a.ruleDoor(ctx, func(h *Rules) http.HandlerFunc { return h.Delete }, http.MethodDelete, fmt.Sprintf("/%d", id), id, nil)
}

// RuleRuns answers what a rule did, newest first.
func (a *aiOps) RuleRuns(ctx context.Context, id, before int64) (doorAnswer, error) {
	return a.ruleDoor(ctx, func(h *Rules) http.HandlerFunc { return h.Runs }, http.MethodGet, fmt.Sprintf("/%d/runs?before=%d", id, before), id, nil)
}

type mcpRulesListIn struct{}

type mcpRuleSaveIn struct {
	ID   int64    `json:"id,omitempty" jsonschema:"the rule to change: id in rules_list; left out = make a new one"`
	Rule ruleBody `json:"rule" jsonschema:"the whole rule: what is left out is not kept from before"`
}

type mcpRulePreviewIn struct {
	Rule ruleBody `json:"rule" jsonschema:"the rule to try, as rule_save takes it"`
}

type mcpRuleIDIn struct {
	ID int64 `json:"id" jsonschema:"id in rules_list"`
}

type mcpRuleStateIn struct {
	ID    int64  `json:"id" jsonschema:"id in rules_list"`
	State string `json:"state" jsonschema:"enable, pause, or run (now; a scheduled rule only)"`
}

type mcpRuleRunsIn struct {
	ID     int64 `json:"id" jsonschema:"id in rules_list"`
	Before int64 `json:"before,omitempty" jsonschema:"for the next page: next of the last answer; left out = the newest"`
}

func registerRuleTools(srv *mcp.Server, ops *aiOps) {
	regDoorTool(srv, ops, "rules_list",
		"List your rules - what filex does with files by itself, when one arrives in a folder or at a time of day: {rules: [{id, name, enabled, status (on, off, paused, awaiting_approval, rejected), revision, trigger, conditions, actions, runs, files, failed, last_run, …}], allowed, limits}. Read it before rule_save changes one: that needs the revision. No rule tool works with a key limited to a folder.",
		func(ctx context.Context, _ mcpRulesListIn) (doorAnswer, error) { return ops.RulesList(ctx) }, nil)
	regDoorTool(srv, ops, "rule_preview",
		"Show what a rule would do, without saving it: the files in its folder now that meet its conditions, and where each would go: {matches: [{path, size, modified, actions: [{type, dest}]}], total, capped}. It changes nothing. Do this before rule_save and show the person the number.",
		func(ctx context.Context, in mcpRulePreviewIn) (doorAnswer, error) {
			return ops.RulePreview(ctx, in.Rule)
		}, nil)
	regDoorTool(srv, ops, "rule_save",
		"Make a rule, or change one (its id, the whole rule, and the revision you read). It acts as you, with the permission you have at that moment, on files that arrive after it was saved. A rule that puts files in the trash (needs `delete`) does not run until an administrator approves it in the admin panel (status awaiting_approval), and asks again after every change of its folder, conditions, time or actions. Never deletes for good; not in encrypted folders. Only to switch one on or off use rule_state.",
		func(ctx context.Context, in mcpRuleSaveIn) (doorAnswer, error) {
			return ops.RuleSave(ctx, in.ID, in.Rule)
		},
		func(in mcpRuleSaveIn) string {
			if in.ID == 0 {
				return ""
			}
			return fmt.Sprint(in.ID)
		})
	regDoorTool(srv, ops, "rule_state",
		"Switch one of your rules on (enable) or off (pause), or run a scheduled one now (run), which acts on its files at once. A rule that deletes files and is not approved answers AWAITING_APPROVAL to run. rule_preview shows what it would touch.",
		func(ctx context.Context, in mcpRuleStateIn) (doorAnswer, error) {
			return ops.RuleState(ctx, in.ID, in.State)
		},
		func(in mcpRuleStateIn) string { return fmt.Sprint(in.ID) })
	regDoorTool(srv, ops, "rule_delete",
		"Delete one of your rules for good; to stop it for a while use rule_state pause. The files it dealt with stay as they are.",
		func(ctx context.Context, in mcpRuleIDIn) (doorAnswer, error) { return ops.RuleDelete(ctx, in.ID) },
		func(in mcpRuleIDIn) string { return fmt.Sprint(in.ID) })
	regDoorTool(srv, ops, "rule_runs",
		"List what one of your rules did in the last 30 days, newest first, a line per file: {runs: [{path, state (waiting, running, done, failed, skipped), code, message, dest, at}], next}.",
		func(ctx context.Context, in mcpRuleRunsIn) (doorAnswer, error) {
			return ops.RuleRuns(ctx, in.ID, in.Before)
		}, nil)
}

// ── REST twins (/api/ai) ─────────────────────────────────────────────────────

// RulesList → GET /api/ai/rules
func (h *AI) RulesList(w http.ResponseWriter, r *http.Request) {
	ans, err := h.ops.RulesList(withDoorOrigin(r.Context(), r))
	writeDoor(w, ans, err)
}

// RuleSave → POST /api/ai/rules {id?, rule}
func (h *AI) RuleSave(w http.ResponseWriter, r *http.Request) {
	var body mcpRuleSaveIn
	if !decodeAI(w, r, &body) {
		return
	}
	ans, err := h.ops.RuleSave(withDoorOrigin(r.Context(), r), body.ID, body.Rule)
	writeDoor(w, ans, err)
}

// RulePreview → POST /api/ai/rules/preview {rule}
func (h *AI) RulePreview(w http.ResponseWriter, r *http.Request) {
	var body mcpRulePreviewIn
	if !decodeAI(w, r, &body) {
		return
	}
	ans, err := h.ops.RulePreview(withDoorOrigin(r.Context(), r), body.Rule)
	writeDoor(w, ans, err)
}

// RuleState → POST /api/ai/rules/{id}/state {state}
func (h *AI) RuleState(w http.ResponseWriter, r *http.Request) {
	id, ok := opID(w, r)
	if !ok {
		return
	}
	var body struct {
		State string `json:"state"`
	}
	if !decodeAI(w, r, &body) {
		return
	}
	ans, err := h.ops.RuleState(withDoorOrigin(r.Context(), r), id, body.State)
	writeDoor(w, ans, err)
}

// RuleDelete → POST /api/ai/rules/{id}/delete
func (h *AI) RuleDelete(w http.ResponseWriter, r *http.Request) {
	if id, ok := opID(w, r); ok {
		ans, err := h.ops.RuleDelete(withDoorOrigin(r.Context(), r), id)
		writeDoor(w, ans, err)
	}
}

// RuleRuns → GET /api/ai/rules/{id}/runs?before=
func (h *AI) RuleRuns(w http.ResponseWriter, r *http.Request) {
	if id, ok := opID(w, r); ok {
		before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
		ans, err := h.ops.RuleRuns(withDoorOrigin(r.Context(), r), id, before)
		writeDoor(w, ans, err)
	}
}
