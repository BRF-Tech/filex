package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/brf-tech/filex/backend/internal/model"
)

// RuleSQL implements the rules half of Store (migration 00190), written ONCE
// for every engine and embedded in each driver's Store, as ImportSQL is.
//
// It reads and writes rows; what a rule may do and when it runs is
// internal/rules'.
type RuleSQL struct {
	Pool *sql.DB
	// Placeholders turns `?` into the engine's own. Nil for SQLite and MySQL.
	Placeholders func(q string) string
}

func (p *RuleSQL) q(query string) string { return rebind(p.Placeholders, query) }

func (p *RuleSQL) exec(ctx context.Context, what, query string, args ...any) (int64, error) {
	res, err := Conn(ctx, p.Pool).ExecContext(ctx, p.q(query), args...)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	return res.RowsAffected()
}

func (p *RuleSQL) count(ctx context.Context, query string, args ...any) (int, error) {
	var n int
	err := Conn(ctx, p.Pool).QueryRowContext(ctx, p.q(query), args...).Scan(&n)
	return n, err
}

const fileRuleSelect = `SELECT id, tenant_id, owner_id, owner_uid, owner_name, name, enabled, trigger_kind, storage_id, folder_node_id, folder_path, subfolders,
	conditions_json, actions_json, schedule_json, time_zone, next_due_ms, since_ms, revision, approval, approved_digest, asked_ms,
	decided_by, decided_name, decided_ms, decision_note, paused_code, paused_ms, fail_streak, n_runs, n_files, n_failed,
	last_run_ms, last_state, last_code, created_ms, updated_ms FROM file_rules`

func scanFileRule(row interface{ Scan(dst ...any) error }) (*model.FileRule, error) {
	r := &model.FileRule{}
	err := row.Scan(&r.ID, &r.TenantID, &r.OwnerID, &r.OwnerUID, &r.OwnerName, &r.Name, &r.Enabled, &r.Trigger, &r.StorageID, &r.FolderNodeID, &r.FolderPath, &r.Subfolders,
		&r.ConditionsJSON, &r.ActionsJSON, &r.ScheduleJSON, &r.TimeZone, &r.NextDueMs, &r.SinceMs, &r.Revision, &r.Approval, &r.ApprovedDigest, &r.AskedMs,
		&r.DecidedBy, &r.DecidedName, &r.DecidedMs, &r.DecisionNote, &r.PausedCode, &r.PausedMs, &r.FailStreak, &r.Runs, &r.Files, &r.Failed,
		&r.LastRunMs, &r.LastState, &r.LastCode, &r.CreatedMs, &r.UpdatedMs)
	if err != nil {
		return nil, err
	}
	return r, nil
}

// CreateFileRule adds a rule and answers it with its number.
func (p *RuleSQL) CreateFileRule(ctx context.Context, r *model.FileRule) (*model.FileRule, error) {
	if r == nil || r.OwnerID <= 0 || r.StorageID <= 0 {
		return nil, errors.New("file rule: missing owner or storage")
	}
	q := `INSERT INTO file_rules (tenant_id, owner_id, owner_uid, owner_name, name, enabled, trigger_kind, storage_id, folder_node_id, folder_path, subfolders,
		conditions_json, actions_json, schedule_json, time_zone, next_due_ms, since_ms, revision, approval, approved_digest, asked_ms, decision_note, created_ms, updated_ms)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,1,?,?,?,?,?,?)`
	args := []any{r.TenantID, r.OwnerID, r.OwnerUID, r.OwnerName, r.Name, r.Enabled, r.Trigger, r.StorageID, r.FolderNodeID, r.FolderPath, r.Subfolders,
		r.ConditionsJSON, r.ActionsJSON, r.ScheduleJSON, r.TimeZone, r.NextDueMs, r.SinceMs, r.Approval, r.ApprovedDigest, r.AskedMs, r.DecisionNote, r.CreatedMs, r.UpdatedMs}
	id, err := p.insert(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("insert file rule: %w", err)
	}
	return p.GetFileRule(ctx, id)
}

// insert answers the new row's id: PostgreSQL has to be asked in the INSERT
// itself, the others by LastInsertId.
func (p *RuleSQL) insert(ctx context.Context, q string, args ...any) (int64, error) {
	if p.Placeholders != nil {
		var id int64
		err := Conn(ctx, p.Pool).QueryRowContext(ctx, p.q(q+` RETURNING id`), args...).Scan(&id)
		return id, err
	}
	res, err := Conn(ctx, p.Pool).ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateFileRule writes everything its owner decides, and what follows from
// it (the approval, the stop, the next time), if the rule is still at
// revision was.
func (p *RuleSQL) UpdateFileRule(ctx context.Context, r *model.FileRule, was int) (bool, error) {
	n, err := p.exec(ctx, "update file rule", `UPDATE file_rules SET tenant_id=?, owner_name=?, name=?, enabled=?, trigger_kind=?, storage_id=?, folder_node_id=?, folder_path=?,
		subfolders=?, conditions_json=?, actions_json=?, schedule_json=?, time_zone=?, next_due_ms=?, since_ms=?, revision=revision+1,
		approval=?, approved_digest=?, asked_ms=?, decided_by=?, decided_name=?, decided_ms=?, decision_note=?, paused_code=?, paused_ms=?, fail_streak=?, updated_ms=?
		WHERE id=? AND revision=?`,
		r.TenantID, r.OwnerName, r.Name, r.Enabled, r.Trigger, r.StorageID, r.FolderNodeID, r.FolderPath,
		r.Subfolders, r.ConditionsJSON, r.ActionsJSON, r.ScheduleJSON, r.TimeZone, r.NextDueMs, r.SinceMs,
		r.Approval, r.ApprovedDigest, r.AskedMs, r.DecidedBy, r.DecidedName, r.DecidedMs, r.DecisionNote, r.PausedCode, r.PausedMs, r.FailStreak, r.UpdatedMs,
		r.ID, was)
	return n > 0, err
}

// GetFileRule returns one rule, sql.ErrNoRows when there is none.
func (p *RuleSQL) GetFileRule(ctx context.Context, id int64) (*model.FileRule, error) {
	return scanFileRule(Conn(ctx, p.Pool).QueryRowContext(ctx, p.q(fileRuleSelect+` WHERE id=?`), id))
}

// ListFileRules returns the rules f admits, the oldest first.
func (p *RuleSQL) ListFileRules(ctx context.Context, f model.FileRuleFilter) ([]*model.FileRule, error) {
	q, args := fileRuleSelect+` WHERE 1=1`, []any{}
	if f.OwnerID != 0 {
		q, args = q+` AND owner_id=?`, append(args, f.OwnerID)
	}
	if f.TenantID != nil {
		q, args = q+` AND tenant_id=?`, append(args, *f.TenantID)
	}
	if f.StorageID != 0 {
		q, args = q+` AND storage_id=?`, append(args, f.StorageID)
	}
	return ruleRows(ctx, p, q+` ORDER BY id`, args, scanFileRule)
}

func ruleRows[T any](ctx context.Context, p *RuleSQL, query string, args []any, scan func(interface{ Scan(dst ...any) error }) (T, error)) ([]T, error) {
	rows, err := Conn(ctx, p.Pool).QueryContext(ctx, p.q(query), args...)
	if err != nil {
		return nil, fmt.Errorf("file rules: %w", err)
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("file rules: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// DeleteFileRule removes a rule with its history. What it did stays done.
func (p *RuleSQL) DeleteFileRule(ctx context.Context, id int64) error {
	// The foreign key does this too, where the engine enforces it.
	if _, err := p.exec(ctx, "delete file rule runs", `DELETE FROM file_rule_runs WHERE rule_id=?`, id); err != nil {
		return err
	}
	_, err := p.exec(ctx, "delete file rule", `DELETE FROM file_rules WHERE id=?`, id)
	return err
}

// DecideFileRule writes an administrator's answer, if the rule still waits for
// one and is at revision was: what they read is what they decide.
func (p *RuleSQL) DecideFileRule(ctx context.Context, r *model.FileRule, was int) (bool, error) {
	n, err := p.exec(ctx, "decide file rule", `UPDATE file_rules SET approval=?, approved_digest=?, decided_by=?, decided_name=?, decided_ms=?, decision_note=?,
		since_ms=?, next_due_ms=?, revision=revision+1, updated_ms=? WHERE id=? AND revision=? AND approval=?`,
		r.Approval, r.ApprovedDigest, r.DecidedBy, r.DecidedName, r.DecidedMs, r.DecisionNote,
		r.SinceMs, r.NextDueMs, r.DecidedMs, r.ID, was, model.RuleApprovalPending)
	return n > 0, err
}

// PauseFileRule stops a rule that is not stopped and reports whether it did.
func (p *RuleSQL) PauseFileRule(ctx context.Context, id int64, code string, atMs int64) (bool, error) {
	n, err := p.exec(ctx, "pause file rule", `UPDATE file_rules SET paused_code=?, paused_ms=? WHERE id=? AND paused_code=''`, code, atMs, id)
	return n > 0, err
}

// RestartFileRules makes every rule look only at what arrives from sinceMs on.
func (p *RuleSQL) RestartFileRules(ctx context.Context, sinceMs int64) error {
	_, err := p.exec(ctx, "restart file rules", `UPDATE file_rules SET since_ms=? WHERE since_ms<?`, sinceMs, sinceMs)
	return err
}

// SetFileRuleFolder writes where the watched folder is now.
func (p *RuleSQL) SetFileRuleFolder(ctx context.Context, id int64, folderPath string) error {
	_, err := p.exec(ctx, "file rule folder", `UPDATE file_rules SET folder_path=? WHERE id=?`, folderPath, id)
	return err
}

// SetFileRuleOwner writes the owner's tenant and name as they are now.
func (p *RuleSQL) SetFileRuleOwner(ctx context.Context, id int64, tenantID *int64, name string) error {
	_, err := p.exec(ctx, "file rule owner", `UPDATE file_rules SET tenant_id=?, owner_name=? WHERE id=?`, tenantID, name, id)
	return err
}

// CountFileRuleRun adds what one run came to.
func (p *RuleSQL) CountFileRuleRun(ctx context.Context, id int64, run model.FileRuleRun) (int, error) {
	files, failed, streak := 0, 0, `fail_streak`
	switch run.State {
	case model.RuleRunDone:
		files, streak = 1, `0`
	case model.RuleRunFailed:
		failed, streak = 1, `fail_streak+1`
	}
	if _, err := p.exec(ctx, "count file rule run", `UPDATE file_rules SET n_files=n_files+?, n_failed=n_failed+?, fail_streak=`+streak+`,
		last_run_ms=?, last_state=?, last_code=? WHERE id=?`, files, failed, run.EndedMs, run.State, run.Code, id); err != nil {
		return 0, err
	}
	return p.count(ctx, `SELECT fail_streak FROM file_rules WHERE id=?`, id)
}

// CountFileRulePass counts one time a rule found something to do, or came due.
func (p *RuleSQL) CountFileRulePass(ctx context.Context, id, atMs int64) error {
	_, err := p.exec(ctx, "count file rule pass", `UPDATE file_rules SET n_runs=n_runs+1, last_run_ms=? WHERE id=?`, atMs, id)
	return err
}

// ClaimFileRuleDue takes a rule's due time until untilMs. A server that dies
// with it lets go when the time is over, and the next one opens the same runs:
// their keys are the due time's.
func (p *RuleSQL) ClaimFileRuleDue(ctx context.Context, id, dueMs int64, who string, nowMs, untilMs int64) (bool, error) {
	n, err := p.exec(ctx, "claim file rule", `UPDATE file_rules SET claimed_by=?, lease_until_ms=? WHERE id=? AND next_due_ms=? AND lease_until_ms<?`,
		who, untilMs, id, dueMs, nowMs)
	return n > 0, err
}

// EndFileRuleDue gives the rule its next time, if it still has this one.
func (p *RuleSQL) EndFileRuleDue(ctx context.Context, id, dueMs int64, who string, nextMs int64) error {
	_, err := p.exec(ctx, "end file rule due", `UPDATE file_rules SET next_due_ms=?, claimed_by='', lease_until_ms=0 WHERE id=? AND next_due_ms=? AND claimed_by=?`,
		nextMs, id, dueMs, who)
	return err
}

const fileRuleRunSelect = `SELECT id, rule_id, rule_revision, trigger_key, node_id, path, state, step, op_id, code, dest_path, seen, attempts, notice,
	not_before_ms, created_ms, ended_ms FROM file_rule_runs`

func scanFileRuleRun(row interface{ Scan(dst ...any) error }) (*model.FileRuleRun, error) {
	r := &model.FileRuleRun{}
	if err := row.Scan(&r.ID, &r.RuleID, &r.RuleRevision, &r.TriggerKey, &r.NodeID, &r.Path, &r.State, &r.Step, &r.OpID, &r.Code, &r.DestPath, &r.Seen,
		&r.Attempts, &r.Notice, &r.NotBeforeMs, &r.CreatedMs, &r.EndedMs); err != nil {
		return nil, err
	}
	return r, nil
}

// AddFileRuleRun opens a run, unless its trigger has one: two servers that read
// the same change open one between them.
func (p *RuleSQL) AddFileRuleRun(ctx context.Context, r *model.FileRuleRun) (bool, error) {
	there := func() (bool, error) {
		n, err := p.count(ctx, `SELECT COUNT(*) FROM file_rule_runs WHERE rule_id=? AND trigger_key=?`, r.RuleID, r.TriggerKey)
		return n > 0, err
	}
	if is, err := there(); err != nil || is {
		return false, err
	}
	id, err := p.insert(ctx, `INSERT INTO file_rule_runs (rule_id, rule_revision, trigger_key, node_id, path, state, code, seen, not_before_ms, created_ms, ended_ms)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		r.RuleID, r.RuleRevision, r.TriggerKey, r.NodeID, r.Path, r.State, r.Code, r.Seen, r.NotBeforeMs, r.CreatedMs, r.EndedMs)
	if err != nil {
		// The unique key: somebody was faster between the question and here.
		if is, again := there(); again == nil && is {
			return false, nil
		}
		return false, fmt.Errorf("insert file rule run: %w", err)
	}
	r.ID = id
	return true, nil
}

// ClaimFileRuleRuns takes up to limit runs whose turn has come and that no
// server holds, until untilMs. The lower rule first, so that of two rules that
// want one file it is always the same one that gets it.
func (p *RuleSQL) ClaimFileRuleRuns(ctx context.Context, who string, nowMs, untilMs int64, limit int) ([]*model.FileRuleRun, error) {
	due, err := ruleRows(ctx, p, fileRuleRunSelect+` WHERE state IN ('waiting','running') AND not_before_ms<=? AND lease_until_ms<? ORDER BY rule_id, id LIMIT ?`,
		[]any{nowMs, nowMs, limit}, scanFileRuleRun)
	if err != nil {
		return nil, err
	}
	out := due[:0]
	for _, r := range due {
		n, err := p.exec(ctx, "claim file rule run", `UPDATE file_rule_runs SET claimed_by=?, lease_until_ms=?
			WHERE id=? AND state IN ('waiting','running') AND not_before_ms<=? AND lease_until_ms<?`, who, untilMs, r.ID, nowMs, nowMs)
		if err != nil {
			return out, err
		}
		if n > 0 {
			// Read again under the claim: another server may have moved it on
			// between the list and here.
			now, err := scanFileRuleRun(Conn(ctx, p.Pool).QueryRowContext(ctx, p.q(fileRuleRunSelect+` WHERE id=?`), r.ID))
			if err != nil {
				return out, err
			}
			out = append(out, now)
		}
	}
	return out, nil
}

// SaveFileRuleRun writes a run who holds.
func (p *RuleSQL) SaveFileRuleRun(ctx context.Context, r *model.FileRuleRun, who string, keepMs int64) (bool, error) {
	holder := who
	if keepMs == 0 {
		holder = ""
	}
	n, err := p.exec(ctx, "save file rule run", `UPDATE file_rule_runs SET rule_revision=?, node_id=?, path=?, state=?, step=?, op_id=?, code=?, dest_path=?, seen=?, attempts=?, notice=?,
		not_before_ms=?, ended_ms=?, claimed_by=?, lease_until_ms=? WHERE id=? AND claimed_by=?`,
		r.RuleRevision, r.NodeID, r.Path, r.State, r.Step, r.OpID, r.Code, r.DestPath, r.Seen, r.Attempts, r.Notice,
		r.NotBeforeMs, r.EndedMs, holder, keepMs, r.ID, who)
	if err != nil || n > 0 {
		return n > 0, err
	}
	// MySQL does not count a row it found and did not have to change.
	c, err := p.count(ctx, `SELECT COUNT(*) FROM file_rule_runs WHERE id=? AND claimed_by=? AND lease_until_ms=?`, r.ID, holder, keepMs)
	return c > 0, err
}

// SkipFileRuleRuns ends the runs of a rule that have not begun.
func (p *RuleSQL) SkipFileRuleRuns(ctx context.Context, ruleID int64, code string, atMs int64) error {
	_, err := p.exec(ctx, "skip file rule runs", `UPDATE file_rule_runs SET state=?, code=?, ended_ms=? WHERE rule_id=? AND state=? AND step=0 AND op_id=0 AND claimed_by=''`,
		model.RuleRunSkipped, code, atMs, ruleID, model.RuleRunWaiting)
	return err
}

// ListFileRuleRuns pages through what a rule did, the newest first; beforeID 0
// for the first page. Files that did not meet the conditions are left out.
func (p *RuleSQL) ListFileRuleRuns(ctx context.Context, ruleID, beforeID int64, limit int) ([]*model.FileRuleRun, error) {
	q, args := fileRuleRunSelect+` WHERE rule_id=? AND code<>?`, []any{ruleID, model.RuleNoMatch}
	if beforeID > 0 {
		q, args = q+` AND id<?`, append(args, beforeID)
	}
	return ruleRows(ctx, p, q+` ORDER BY id DESC LIMIT ?`, append(args, limit), scanFileRuleRun)
}

// CountFileRuleRuns is how many files a rule took up since sinceMs.
func (p *RuleSQL) CountFileRuleRuns(ctx context.Context, ruleID, sinceMs int64) (int, error) {
	return p.count(ctx, `SELECT COUNT(*) FROM file_rule_runs WHERE rule_id=? AND created_ms>=? AND node_id<>0 AND code<>?`, ruleID, sinceMs, model.RuleNoMatch)
}

// OpenFileRuleRuns is how many runs of a rule are not over.
func (p *RuleSQL) OpenFileRuleRuns(ctx context.Context, ruleID int64) (int, error) {
	return p.count(ctx, `SELECT COUNT(*) FROM file_rule_runs WHERE rule_id=? AND state IN ('waiting','running')`, ruleID)
}

// NextFileRuleRun is when the first open run may go on, 0 when none is open.
func (p *RuleSQL) NextFileRuleRun(ctx context.Context) (int64, error) {
	var at sql.NullInt64
	err := Conn(ctx, p.Pool).QueryRowContext(ctx, `SELECT MIN(not_before_ms) FROM file_rule_runs WHERE state IN ('waiting','running')`).Scan(&at)
	return at.Int64, err
}

// ListFileRuleNotices are the runs whose owner is still to be told, by rule.
func (p *RuleSQL) ListFileRuleNotices(ctx context.Context, limit int) ([]*model.FileRuleRun, error) {
	return ruleRows(ctx, p, fileRuleRunSelect+` WHERE state IN ('done','failed') AND notice=1 ORDER BY rule_id, id LIMIT ?`, []any{limit}, scanFileRuleRun)
}

// TakeFileRuleNotices marks the notices of these runs as told. Of two servers that
// ask at once, one is answered with a number and the other with 0.
func (p *RuleSQL) TakeFileRuleNotices(ctx context.Context, runIDs []int64) (int64, error) {
	if len(runIDs) == 0 {
		return 0, nil
	}
	args := make([]any, len(runIDs))
	for i, id := range runIDs {
		args[i] = id
	}
	return p.exec(ctx, "take file rule notices", `UPDATE file_rule_runs SET notice=2 WHERE notice=1 AND id IN (`+placeholders(len(runIDs))+`)`, args...)
}

// PruneFileRuleRuns deletes the runs that ended before beforeMs.
func (p *RuleSQL) PruneFileRuleRuns(ctx context.Context, beforeMs int64) (int64, error) {
	return p.exec(ctx, "prune file rule runs", `DELETE FROM file_rule_runs WHERE state NOT IN ('waiting','running') AND ended_ms<?`, beforeMs)
}
