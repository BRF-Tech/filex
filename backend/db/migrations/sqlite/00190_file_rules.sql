-- +goose Up
-- RULES AND SCHEDULED JOBS ON FILES (docs/RULES.md, internal/rules).
--
-- file_rules: "when a file arrives in this folder" or "every day at three",
-- which files, and what to do with them. Times are unix milliseconds.
--   tenant_id, owner_uid, owner_name  the owner's as of the last save or run,
--                   without a foreign key: a rule whose owner is gone stays, stopped,
--                   for an administrator to see
--   folder_node_id  the watched folder's row (0: the top of the storage), so
--                   that a renamed folder is still the one watched;
--                   folder_path is where it was last
--   next_due_ms     a schedule's next time; 0 for none
--   since_ms        nothing that arrived before this is looked at
--   approval        none, pending, approved, rejected: a rule that puts files
--                   in the trash runs only when an administrator approved
--                   exactly what it does now (approved_digest)
--   paused_code     why filex or an administrator stopped it, '' for not
--   claimed_by, lease_until_ms  the server that opens the runs of a due time
--
-- file_rule_runs: one row for each file a rule took up. UNIQUE(rule_id,
-- trigger_key) is what keeps one arrival, or one due time, from running twice.
--   trigger_key     c:<file_changes.id>:<node> or s:<due>:<node>
--   step            how many of the rule's actions are done
--   op_id           the queue's job of the action under way
--   seen            what the file was when the wait began
--   notice          1: its owner is still to be told, 2: told
--
-- file_changes.rule_id, rule_run_id: a rule made this change. Such a change
-- starts no rule.
CREATE TABLE file_rules (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    tenant_id       INTEGER,
    owner_id        INTEGER NOT NULL,
    owner_uid       TEXT NOT NULL DEFAULT '',
    owner_name      TEXT NOT NULL DEFAULT '',
    name            TEXT NOT NULL DEFAULT '',
    enabled         INTEGER NOT NULL DEFAULT 0,
    trigger_kind    TEXT NOT NULL DEFAULT '',
    storage_id      INTEGER NOT NULL,
    folder_node_id  INTEGER NOT NULL DEFAULT 0,
    folder_path     TEXT NOT NULL DEFAULT '',
    subfolders      INTEGER NOT NULL DEFAULT 0,
    conditions_json TEXT NOT NULL,
    actions_json    TEXT NOT NULL,
    schedule_json   TEXT NOT NULL,
    time_zone       TEXT NOT NULL DEFAULT '',
    next_due_ms     INTEGER NOT NULL DEFAULT 0,
    since_ms        INTEGER NOT NULL DEFAULT 0,
    revision        INTEGER NOT NULL DEFAULT 1,
    approval        TEXT NOT NULL DEFAULT 'none',
    approved_digest TEXT NOT NULL DEFAULT '',
    asked_ms        INTEGER NOT NULL DEFAULT 0,
    decided_by      INTEGER,
    decided_name    TEXT NOT NULL DEFAULT '',
    decided_ms      INTEGER NOT NULL DEFAULT 0,
    decision_note   TEXT NOT NULL DEFAULT '',
    paused_code     TEXT NOT NULL DEFAULT '',
    paused_ms       INTEGER NOT NULL DEFAULT 0,
    fail_streak     INTEGER NOT NULL DEFAULT 0,
    n_runs          INTEGER NOT NULL DEFAULT 0,
    n_files         INTEGER NOT NULL DEFAULT 0,
    n_failed        INTEGER NOT NULL DEFAULT 0,
    last_run_ms     INTEGER NOT NULL DEFAULT 0,
    last_state      TEXT NOT NULL DEFAULT '',
    last_code       TEXT NOT NULL DEFAULT '',
    claimed_by      TEXT NOT NULL DEFAULT '',
    lease_until_ms  INTEGER NOT NULL DEFAULT 0,
    created_ms      INTEGER NOT NULL DEFAULT 0,
    updated_ms      INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_file_rules_owner ON file_rules (owner_id);
CREATE INDEX idx_file_rules_due ON file_rules (trigger_kind, next_due_ms);

CREATE TABLE file_rule_runs (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    rule_id        INTEGER NOT NULL,
    rule_revision  INTEGER NOT NULL DEFAULT 0,
    trigger_key    TEXT NOT NULL,
    node_id        INTEGER NOT NULL DEFAULT 0,
    path           TEXT NOT NULL DEFAULT '',
    state          TEXT NOT NULL DEFAULT 'waiting',
    step           INTEGER NOT NULL DEFAULT 0,
    op_id          INTEGER NOT NULL DEFAULT 0,
    code           TEXT NOT NULL DEFAULT '',
    dest_path      TEXT NOT NULL DEFAULT '',
    seen           TEXT NOT NULL DEFAULT '',
    attempts       INTEGER NOT NULL DEFAULT 0,
    notice         INTEGER NOT NULL DEFAULT 0,
    not_before_ms  INTEGER NOT NULL DEFAULT 0,
    claimed_by     TEXT NOT NULL DEFAULT '',
    lease_until_ms INTEGER NOT NULL DEFAULT 0,
    created_ms     INTEGER NOT NULL DEFAULT 0,
    ended_ms       INTEGER NOT NULL DEFAULT 0,
    FOREIGN KEY (rule_id) REFERENCES file_rules(id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX uq_file_rule_runs_trigger ON file_rule_runs (rule_id, trigger_key);
CREATE INDEX idx_file_rule_runs_state ON file_rule_runs (state, not_before_ms);
CREATE INDEX idx_file_rule_runs_rule ON file_rule_runs (rule_id, id);

ALTER TABLE file_changes ADD COLUMN rule_id INTEGER;
ALTER TABLE file_changes ADD COLUMN rule_run_id INTEGER;
CREATE INDEX idx_file_changes_rule_run ON file_changes (rule_run_id);

-- +goose Down
DROP INDEX idx_file_changes_rule_run;
ALTER TABLE file_changes DROP COLUMN rule_run_id;
ALTER TABLE file_changes DROP COLUMN rule_id;
DROP TABLE file_rule_runs;
DROP TABLE file_rules;
