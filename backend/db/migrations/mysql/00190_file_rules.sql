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
    id              BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    tenant_id       BIGINT,
    owner_id        BIGINT NOT NULL,
    owner_uid       VARCHAR(64) NOT NULL DEFAULT '',
    owner_name      VARCHAR(255) NOT NULL DEFAULT '',
    name            VARCHAR(255) NOT NULL DEFAULT '',
    enabled         TINYINT(1) NOT NULL DEFAULT 0,
    trigger_kind    VARCHAR(16) NOT NULL DEFAULT '',
    storage_id      BIGINT NOT NULL,
    folder_node_id  BIGINT NOT NULL DEFAULT 0,
    folder_path     VARCHAR(2048) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL DEFAULT '',
    subfolders      TINYINT(1) NOT NULL DEFAULT 0,
    conditions_json TEXT NOT NULL,
    actions_json    TEXT NOT NULL,
    schedule_json   TEXT NOT NULL,
    time_zone       VARCHAR(64) NOT NULL DEFAULT '',
    next_due_ms     BIGINT NOT NULL DEFAULT 0,
    since_ms        BIGINT NOT NULL DEFAULT 0,
    revision        INT NOT NULL DEFAULT 1,
    approval        VARCHAR(16) NOT NULL DEFAULT 'none',
    approved_digest VARCHAR(64) NOT NULL DEFAULT '',
    asked_ms        BIGINT NOT NULL DEFAULT 0,
    decided_by      BIGINT,
    decided_name    VARCHAR(255) NOT NULL DEFAULT '',
    decided_ms      BIGINT NOT NULL DEFAULT 0,
    decision_note   VARCHAR(1000) NOT NULL DEFAULT '',
    paused_code     VARCHAR(64) NOT NULL DEFAULT '',
    paused_ms       BIGINT NOT NULL DEFAULT 0,
    fail_streak     INT NOT NULL DEFAULT 0,
    n_runs          BIGINT NOT NULL DEFAULT 0,
    n_files         BIGINT NOT NULL DEFAULT 0,
    n_failed        BIGINT NOT NULL DEFAULT 0,
    last_run_ms     BIGINT NOT NULL DEFAULT 0,
    last_state      VARCHAR(16) NOT NULL DEFAULT '',
    last_code       VARCHAR(64) NOT NULL DEFAULT '',
    claimed_by      VARCHAR(64) NOT NULL DEFAULT '',
    lease_until_ms  BIGINT NOT NULL DEFAULT 0,
    created_ms      BIGINT NOT NULL DEFAULT 0,
    updated_ms      BIGINT NOT NULL DEFAULT 0,
    INDEX idx_file_rules_owner (owner_id),
    INDEX idx_file_rules_due (trigger_kind, next_due_ms)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE file_rule_runs (
    id             BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    rule_id        BIGINT NOT NULL,
    rule_revision  INT NOT NULL DEFAULT 0,
    trigger_key    VARCHAR(80) NOT NULL,
    node_id        BIGINT NOT NULL DEFAULT 0,
    path           VARCHAR(2048) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL DEFAULT '',
    state          VARCHAR(16) NOT NULL DEFAULT 'waiting',
    step           INT NOT NULL DEFAULT 0,
    op_id          BIGINT NOT NULL DEFAULT 0,
    code           VARCHAR(64) NOT NULL DEFAULT '',
    dest_path      VARCHAR(2048) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL DEFAULT '',
    seen           VARCHAR(255) NOT NULL DEFAULT '',
    attempts       INT NOT NULL DEFAULT 0,
    notice         INT NOT NULL DEFAULT 0,
    not_before_ms  BIGINT NOT NULL DEFAULT 0,
    claimed_by     VARCHAR(64) NOT NULL DEFAULT '',
    lease_until_ms BIGINT NOT NULL DEFAULT 0,
    created_ms     BIGINT NOT NULL DEFAULT 0,
    ended_ms       BIGINT NOT NULL DEFAULT 0,
    UNIQUE KEY uq_file_rule_runs_trigger (rule_id, trigger_key),
    INDEX idx_file_rule_runs_state (state, not_before_ms),
    INDEX idx_file_rule_runs_rule (rule_id, id),
    CONSTRAINT fk_file_rule_runs_rule FOREIGN KEY (rule_id) REFERENCES file_rules(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

ALTER TABLE file_changes ADD COLUMN rule_id BIGINT;
ALTER TABLE file_changes ADD COLUMN rule_run_id BIGINT;
CREATE INDEX idx_file_changes_rule_run ON file_changes (rule_run_id);

-- +goose Down
DROP INDEX idx_file_changes_rule_run ON file_changes;
ALTER TABLE file_changes DROP COLUMN rule_run_id;
ALTER TABLE file_changes DROP COLUMN rule_id;
DROP TABLE file_rule_runs;
DROP TABLE file_rules;
