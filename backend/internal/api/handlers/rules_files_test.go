package handlers_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/rules"
)

// ── files ────────────────────────────────────────────────────────────────────

func TestRules_AFileStillChangingWaits(t *testing.T) {
	f := newRuleFix(t)
	r := f.create(arriveIn("alpha://Inbox", moveDone))
	f.upload("alpha://Inbox", "big.bin", "one")
	f.tick(0)
	f.tick(20 * time.Second)
	assert.Equal(t, []string{"big.bin"}, ruleFiles(t, f.Root, "Inbox"), "not half a minute old")
	n := f.node("Inbox/big.bin")
	_, err := f.SQL.Exec(`UPDATE nodes SET size = size + 1 WHERE id = ?`, n.ID)
	require.NoError(t, err)
	f.tick(11 * time.Second)
	assert.Equal(t, "waiting", f.runs(r.ID)[0].State, "it changed: it waits again")
	_, err = f.SQL.Exec(`UPDATE nodes SET transfer_state = ? WHERE id = ?`, model.TransferStateStaged, n.ID)
	require.NoError(t, err)
	f.tick(31 * time.Second)
	f.tick(31 * time.Second)
	assert.Equal(t, "waiting", f.runs(r.ID)[0].State, "not whole yet")
	_, err = f.SQL.Exec(`UPDATE nodes SET transfer_state = ? WHERE id = ?`, n.TransferState, n.ID)
	require.NoError(t, err)
	for i := 0; i < 4; i++ {
		f.tick(31 * time.Second)
	}
	assert.Equal(t, []string{"big.bin"}, ruleFiles(t, f.Root, "Done"))
	assert.Len(t, f.runs(r.ID), 1)
}

func TestRules_RenamesFoldersAndConditions(t *testing.T) {
	f := newRuleFix(t)
	pdfs := with(arriveIn("alpha://Inbox", copyDone), "conditions", obj{"extensions": []string{".PDF"}, "min_size": 2})
	pdfs["trigger"].(obj)["subfolders"] = true
	r := f.create(pdfs)
	f.upload("alpha://Inbox", "a.txt", "text")
	f.upload("alpha://Inbox", "small.pdf", "1")
	f.upload("alpha://Inbox", "Big.PDF", "123")
	f.upload("alpha://Inbox", "half.pdf.part", "123")
	rename := func(from, to string) {
		code, raw := doReq(t, f.A, http.MethodPost, f.URL+"/api/files/manager?action=rename", obj{"path": from[:strings.LastIndex(from, "/")+1], "item": from, "name": to})
		require.Equal(t, http.StatusOK, code, string(raw))
	}
	rename("alpha://Inbox/half.pdf.part", "whole.pdf")
	f.settle()
	assert.ElementsMatch(t, []string{"Big.PDF", "whole.pdf"}, ruleFiles(t, f.Root, "Done"))
	assert.Len(t, f.runs(r.ID), 2, "what did not fit is no part of the history")
	rename("alpha://Inbox/Big.PDF", "Renamed.pdf")
	f.settle()
	assert.Len(t, f.runs(r.ID), 2, "renamed where it was: no arrival")

	// A folder of files moved in, and the watched folder renamed.
	f.mkdir("alpha://", "Batch")
	f.upload("alpha://Batch", "in.pdf", "123")
	rename("alpha://Inbox", "Incoming")
	code, raw := doReq(t, f.A, http.MethodPost, f.URL+"/api/files/ops", obj{"kind": "move", "storage_id": f.St.ID, "sources": []string{"Batch"}, "dest": "Incoming/"})
	require.Less(t, code, 300, string(raw))
	f.jobs()
	f.settle()
	assert.Contains(t, ruleFiles(t, f.Root, "Done"), "in.pdf")
	assert.Equal(t, "alpha://Incoming", f.mine(r.ID).Trigger.Folder)

	// Deleted: the rule stops and says so.
	code, raw = doReq(t, f.A, http.MethodPost, f.URL+"/api/files/ops", obj{"kind": "delete", "storage_id": f.St.ID, "sources": []string{"Incoming"}})
	require.Less(t, code, 300, string(raw))
	f.jobs()
	f.settle()
	assert.Equal(t, rules.CodeFolderGone, f.mine(r.ID).Paused.Code)
}

func TestRules_EncryptedFoldersAreLeftAlone(t *testing.T) {
	f := newRuleFix(t)
	seal := func(dir string) {
		t.Helper()
		rel := dir + "/.filex-e2e.json"
		require.NoError(t, os.WriteFile(filepath.Join(f.Root, filepath.FromSlash(rel)), []byte(`{"v":1}`), 0o644))
		parent := f.node(dir).ID
		_, err := f.Store.CreateNode(context.Background(), &model.Node{StorageID: f.St.ID, ParentID: &parent, Name: ".filex-e2e.json", Path: "/" + rel,
			PathHash: pathkey.Hash(f.St.ID, rel), Type: model.NodeTypeFile, Size: 7})
		require.NoError(t, err)
	}
	f.mkdir("alpha://", "Secret")
	f.mkdir("alpha://Inbox", "Sub")
	seal("Secret")
	assert.Equal(t, "file_rule_encrypted", f.ask(f.A, http.StatusBadRequest, http.MethodPost, "/api/files/rules", arriveIn("alpha://Secret", tellMe)).Error)
	assert.Equal(t, "file_rule_encrypted", f.ask(f.A, http.StatusBadRequest, http.MethodPost, "/api/files/rules",
		arriveIn("alpha://Inbox", obj{"type": "copy", "folder": "alpha://Secret"})).Error)

	deep := arriveIn("alpha://Inbox", copyDone)
	deep["trigger"].(obj)["subfolders"] = true
	r := f.create(deep)
	f.upload("alpha://Inbox/Sub", "inner.txt", "x")
	f.upload("alpha://Inbox", "outer.txt", "x")
	f.tick(0)
	seal("Inbox/Sub")
	for i := 0; i < 4; i++ {
		f.tick(31 * time.Second)
	}
	assert.Equal(t, []string{"outer.txt"}, ruleFiles(t, f.Root, "Done"))
	said := map[string]ruleRunOut{}
	for _, x := range f.runs(r.ID) {
		said[x.Path] = x
	}
	assert.Equal(t, rules.CodeEncrypted, said["alpha://Inbox/Sub/inner.txt"].Code, "left, and why")
	assert.NotEmpty(t, said["alpha://Inbox/Sub/inner.txt"].Message)

	// Encrypted later, as a whole.
	seal("Inbox")
	f.offset = 0
	_, err := f.Store.AddFileRuleRun(context.Background(), &model.FileRuleRun{RuleID: r.ID, RuleRevision: f.mine(r.ID).Revision, TriggerKey: "y",
		NodeID: f.node("Inbox/outer.txt").ID, State: model.RuleRunWaiting, CreatedMs: time.Now().UnixMilli()})
	require.NoError(t, err)
	f.tick(0)
	assert.Equal(t, rules.CodeEncrypted, f.mine(r.ID).Paused.Code)
}

func TestRules_ALockedFileIsTriedAgainAndThenSaidWhy(t *testing.T) {
	f := newRuleFix(t)
	r := f.create(arriveIn("alpha://Inbox", moveDone))
	f.upload("alpha://Inbox", "a.docx", "x")
	require.NoError(t, f.Store.PutAppPluginLock(context.Background(), &model.AppPluginLock{
		StorageID: f.St.ID, PathHash: pathkey.Hash(f.St.ID, "Inbox/a.docx"), Rel: "Inbox/a.docx", PluginID: 1, PluginName: "sign", CreatedAt: time.Now(),
	}))
	f.tick(0)
	f.tick(31 * time.Second)
	run := f.runs(r.ID)[0]
	assert.Equal(t, "waiting", run.State)
	assert.Equal(t, rules.CodeLocked, run.Code)
	for _, d := range []time.Duration{2 * time.Minute, 6 * time.Minute, 31 * time.Minute} {
		f.tick(d)
	}
	run = f.runs(r.ID)[0]
	assert.Equal(t, "failed", run.State)
	assert.Equal(t, rules.CodeLocked, run.Code)
	assert.NotEmpty(t, run.Message)
	assert.Equal(t, []string{"a.docx"}, ruleFiles(t, f.Root, "Inbox"))
}

func TestRules_PreviewChangesNothingAndCountsWhatTheRuleWouldTake(t *testing.T) {
	f := newRuleFix(t)
	for i := 0; i < 5; i++ {
		f.upload("alpha://Inbox", fmt.Sprintf("%d.txt", i), "x")
	}
	f.upload("alpha://Inbox", "x.log", "x")
	rule := with(everyDay("alpha://Inbox", moveDone), "conditions", obj{"name": "*.TXT"})
	delete(rule, "name")
	a := f.ask(f.A, http.StatusOK, http.MethodPost, "/api/files/rules/preview", rule)
	assert.Equal(t, 5, a.Total)
	require.Len(t, a.Matches, 5)
	assert.False(t, a.Capped)
	assert.Equal(t, "alpha://Done/"+filepath.Base(a.Matches[0].Path), a.Matches[0].Actions[0].Dest)
	f.settle()
	assert.Zero(t, f.count(`SELECT COUNT(*) FROM file_rules`))
	assert.Zero(t, f.count(`SELECT COUNT(*) FROM file_rule_runs`))
	assert.Len(t, ruleFiles(t, f.Root, "Inbox"), 6)
	assert.Empty(t, ruleFiles(t, f.Root, "Done"))

	r := f.create(with(rule, "name", "TXT"))
	f.act(r, "run")
	assert.Equal(t, "file_rule_busy", func() string {
		f.tick(0)
		return f.ask(f.A, http.StatusConflict, http.MethodPost, fmt.Sprintf("/api/files/rules/%d/run", r.ID), nil).Error
	}())
	f.settle()
	assert.Len(t, ruleFiles(t, f.Root, "Done"), 5, "and the rule does what the preview said")
	assert.Equal(t, []string{"x.log"}, ruleFiles(t, f.Root, "Inbox"))
	assert.NotEmpty(t, f.mine(r.ID).NextRun)
}

// Between two storages, with a tag before and a notice after.
func TestRules_ThreeActionsAcrossStorages(t *testing.T) {
	f := newRuleFix(t)
	r := f.create(arriveIn("alpha://Inbox", tagUrgent, obj{"type": "move", "folder": "archive://In"}, tellMe))
	f.upload("alpha://Inbox", "a.txt", "a")
	f.upload("alpha://Inbox", "b.txt", "b")
	f.settle()
	assert.ElementsMatch(t, []string{"a.txt", "b.txt"}, ruleFiles(t, f.Root2, "In"))
	assert.Empty(t, ruleFiles(t, f.Root, "Inbox"))
	for _, x := range f.runs(r.ID) {
		assert.Equal(t, "done", x.State)
		assert.Equal(t, "archive://In/"+filepath.Base(x.Path), x.Dest)
	}
	assert.Equal(t, 2, f.count(`SELECT COUNT(*) FROM node_tags`))
	if told := f.events(notify.EventRuleNotice); assert.Len(t, told, 1, "one notice for the two") {
		assert.Equal(t, 2, told[0].Meta["count"])
		assert.Equal(t, f.User, *told[0].UserID)
	}
}

// ── what the owner hears ─────────────────────────────────────────────────────

// Its owner does not hear of every file a rule copies, moves or puts in the
// trash: once for a pass if they asked, else only of what went wrong. The
// webhooks and everybody else hear what they always did.
func TestRules_TheOwnerIsToldOnceAndNotFileByFile(t *testing.T) {
	f := newRuleFix(t)
	of := func(what notify.EventType, rel string) *notify.Event {
		t.Helper()
		var got *notify.Event
		require.Eventually(t, func() bool {
			for _, ev := range f.events(what) {
				if ev.Node != nil && strings.Trim(ev.Node.Path, "/") == rel {
					got = &ev
				}
			}
			return got != nil
		}, 5*time.Second, 10*time.Millisecond, "%s %s", what, rel)
		return got
	}
	r := f.create(arriveIn("alpha://Inbox", copyDone))
	mover := f.create(everyDay("alpha://Inbox", moveDone, tellMe))
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		f.upload("alpha://Inbox", name, name)
	}
	assert.Equal(t, f.User, *of(notify.EventFileUploaded, "Inbox/a.txt").UserID, "what a person does themselves")
	f.settle()
	copied := of(notify.EventFileUploaded, "Done/a.txt")
	assert.Nil(t, copied.UserID, "nobody's bell")
	assert.False(t, copied.NoWebhook)
	assert.Equal(t, f.User, copied.Actor.ID, "the history says whose rule it was")
	assert.Empty(t, f.events(notify.EventRuleNotice), "it was not asked to tell")

	f.act(f.mine(mover.ID), "run")
	f.settle()
	require.Empty(t, ruleFiles(t, f.Root, "Inbox"))
	for _, ev := range f.events(notify.EventFileMoved) {
		assert.Nil(t, ev.UserID, ev.Node.Path)
	}
	if told := f.events(notify.EventRuleNotice); assert.Len(t, told, 1, "one for the three") {
		assert.Equal(t, 3, told[0].Meta["count"])
		assert.Equal(t, f.User, *told[0].UserID)
		assert.NotContains(t, told[0].Meta, "failed_count")
	}

	// Something goes wrong: said once, whether it was asked for or not.
	require.NoError(t, f.Store.SetUserPermissionOverrides(context.Background(), f.User, map[string]string{"files.move": model.PermDeny}, nil))
	before := len(f.runs(r.ID))
	f.upload("alpha://Inbox", "d.txt", "d")
	f.upload("alpha://Inbox", "e.txt", "e")
	f.settle()
	require.Len(t, f.runs(r.ID), before+2, "the copies went on")
	require.Len(t, f.events(notify.EventRuleNotice), 1, "and nothing was said of them")
	f.ask(f.A, http.StatusOK, http.MethodPut, fmt.Sprintf("/api/files/rules/%d", r.ID), with(arriveIn("alpha://Done", tagUrgent), "revision", f.mine(r.ID).Revision))
	require.NoError(t, f.Store.SetUserPermissionOverrides(context.Background(), f.User, map[string]string{"files.tag": model.PermDeny}, nil))
	f.upload("alpha://Done", "x.txt", "x")
	f.upload("alpha://Done", "y.txt", "y")
	f.settle()
	if told := f.events(notify.EventRuleNotice); assert.Len(t, told, 2) {
		ev := told[1]
		assert.Equal(t, notify.SeverityWarning, ev.Severity)
		assert.Equal(t, 0, ev.Meta["count"])
		assert.Equal(t, 2, ev.Meta["failed_count"])
		assert.Equal(t, "file_rule_"+rules.CodeNoAccess, ev.Meta["reason_code"])
		assert.Equal(t, "Done/x.txt", ev.Node.Path)
	}
}

// ── limits ───────────────────────────────────────────────────────────────────

func TestRules_StopThemselves(t *testing.T) {
	f := newRuleFix(t)
	ctx := context.Background()
	many := f.create(arriveIn("alpha://Inbox", tagUrgent))
	for i := 0; i < rules.PerHour-1; i++ {
		_, err := f.Store.AddFileRuleRun(ctx, &model.FileRuleRun{RuleID: many.ID, TriggerKey: fmt.Sprintf("k%d", i), NodeID: 1, State: model.RuleRunDone, CreatedMs: time.Now().UnixMilli()})
		require.NoError(t, err)
	}
	for i := 0; i < 3; i++ {
		f.upload("alpha://Inbox", fmt.Sprintf("%d.txt", i), "x")
	}
	f.settle()
	got := f.mine(many.ID)
	require.NotNil(t, got.Paused)
	assert.Equal(t, rules.CodeTooMany, got.Paused.Code)
	assert.EqualValues(t, 1, got.Files, "up to the limit it carried on")
	assert.Len(t, f.events(notify.EventRulePaused), 1)
	f.ask(f.A, http.StatusNoContent, http.MethodDelete, fmt.Sprintf("/api/files/rules/%d", many.ID), nil)
	assert.Zero(t, f.count(`SELECT COUNT(*) FROM file_rule_runs`), "its history goes with it")

	bad := f.create(arriveIn("alpha://Inbox", copyDone))
	for i := 0; i < rules.MaxFailures+1; i++ {
		f.upload("alpha://Inbox", fmt.Sprintf("f%d.txt", i), "x")
	}
	require.NoError(t, f.Store.SetUserPermissionOverrides(ctx, f.User, map[string]string{"files.create": model.PermDeny}, nil))
	f.settle()
	got = f.mine(bad.ID)
	require.NotNil(t, got.Paused)
	assert.Equal(t, rules.CodeTooManyErrors, got.Paused.Code)
	assert.EqualValues(t, rules.MaxFailures, got.Failed)
	assert.Empty(t, ruleFiles(t, f.Root, "Done"))
}

// A time that passed while the server was off comes once, and the next one is
// worked out from now.
func TestRules_AMissedTimeComesOnce(t *testing.T) {
	f := newRuleFix(t)
	r := f.create(everyDay("alpha://Inbox", tagUrgent))
	f.upload("alpha://Inbox", "a.txt", "x")
	_, err := f.SQL.Exec(`UPDATE file_rules SET next_due_ms = ? WHERE id = ?`, time.Now().Add(-72*time.Hour).UnixMilli(), r.ID)
	require.NoError(t, err)
	f.settle()
	f.settle()
	assert.Len(t, f.runs(r.ID), 1)
	next, err := time.Parse(time.RFC3339, f.mine(r.ID).NextRun)
	require.NoError(t, err)
	assert.True(t, next.After(time.Now()) && next.Before(time.Now().Add(25*time.Hour)), next)
}

func TestRules_WhatIsNotARule(t *testing.T) {
	f := newRuleFix(t)
	ok := arriveIn("alpha://Inbox", tellMe)
	for code, rule := range map[string]obj{
		"bad_name":          with(ok, "name", " "),
		"bad_trigger":       with(ok, "trigger", obj{"type": "x", "folder": "alpha://Inbox"}),
		"no_folder":         arriveIn("", tellMe),
		"bad_schedule":      with(ok, "trigger", obj{"type": "schedule", "folder": "alpha://Inbox", "every": "day", "at": "25:00"}),
		"bad_conditions":    with(ok, "conditions", obj{"older_than_days": 5}),
		"bad_actions":       arriveIn("alpha://Inbox"),
		"action_after_move": arriveIn("alpha://Inbox", moveDone, tagUrgent),
		"bad_tags":          arriveIn("alpha://Inbox", obj{"type": "tag"}),
	} {
		assert.Equal(t, "file_rule_"+code, f.ask(f.A, http.StatusBadRequest, http.MethodPost, "/api/files/rules", rule).Error)
	}
	f.create(ok)
	_, err := f.SQL.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < ?)
		INSERT INTO file_rules (owner_id, owner_uid, storage_id, conditions_json, actions_json, schedule_json, trigger_kind)
		SELECT r.owner_id, r.owner_uid, r.storage_id, r.conditions_json, r.actions_json, r.schedule_json, r.trigger_kind FROM file_rules r, n`, rules.MaxRules-1)
	require.NoError(t, err)
	assert.Equal(t, "file_rule_too_many_rules", f.ask(f.A, http.StatusConflict, http.MethodPost, "/api/files/rules", ok).Error)
}
