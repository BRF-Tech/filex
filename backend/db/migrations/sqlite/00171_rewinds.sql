-- +goose Up
-- GOING BACK TO AN EARLIER MOMENT (docs/TRASH-VERSIONING.md, "Going back to an
-- earlier moment"; internal/rewind).
--
-- rewinds: one row for each time an administrator asked what going back would
-- do (the preview), and for its run. Times are unix milliseconds.
--   at_ms          the moment gone back to
--   account_ids    JSON list of accounts; empty: what everybody did
--   state          preparing, ready, running, stopped, done, failed
--   step           how far the preview has got, so that another server or the
--                  next start goes on from there (with step_at)
--   record_since   when the journal's unbroken record begins; NULL: none
--
-- rewind_items: one row for each file of it. status '' is a file the preview
-- has not judged yet. seen_* is the file as the preview found it: a file that
-- is anything else when its turn comes is left alone. goes_to is where the run is
-- taking a new file, written before it moves: a run that broke off between the
-- storage and the catalogue is finished from it.
--
-- hold_until (unix seconds) keeps a version whatever the retention says: the
-- content a run replaced can be brought back until then.
CREATE TABLE rewinds (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    storage_id   INTEGER NOT NULL REFERENCES storages(id) ON DELETE CASCADE,
    path         TEXT NOT NULL DEFAULT '',
    at_ms        INTEGER NOT NULL,
    account_ids  TEXT NOT NULL,
    new_files    TEXT NOT NULL DEFAULT 'trash',
    new_folder   TEXT NOT NULL DEFAULT '',
    state        TEXT NOT NULL DEFAULT 'preparing',
    step         TEXT NOT NULL DEFAULT '',
    step_at      INTEGER NOT NULL DEFAULT 0,
    record_since INTEGER,
    created_by   INTEGER NOT NULL DEFAULT 0,
    created_ms   INTEGER NOT NULL,
    ready_ms     INTEGER,
    started_ms   INTEGER,
    finished_ms  INTEGER,
    error        TEXT NOT NULL DEFAULT '',
    bytes_free   INTEGER,
    op_id        INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_rewinds_storage ON rewinds (storage_id, id);

CREATE TABLE rewind_items (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    rewind_id     INTEGER NOT NULL REFERENCES rewinds(id) ON DELETE CASCADE,
    node_id       INTEGER NOT NULL,
    kind          TEXT NOT NULL DEFAULT 'file',
    path          TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL DEFAULT '',
    action        TEXT NOT NULL DEFAULT '',
    reason        TEXT NOT NULL DEFAULT '',
    version_id    INTEGER,
    version_ms    INTEGER,
    size_now      INTEGER NOT NULL DEFAULT 0,
    size_then     INTEGER,
    changed_by    TEXT NOT NULL DEFAULT '',
    last_ms       INTEGER NOT NULL DEFAULT 0,
    moved_from    TEXT NOT NULL DEFAULT '',
    selected      INTEGER NOT NULL DEFAULT 0,
    new_files     TEXT NOT NULL DEFAULT '',
    turn          INTEGER NOT NULL DEFAULT 0,
    result        TEXT NOT NULL DEFAULT '',
    result_reason TEXT NOT NULL DEFAULT '',
    seen_path     TEXT NOT NULL DEFAULT '',
    goes_to       TEXT NOT NULL DEFAULT '',
    seen_etag     TEXT NOT NULL DEFAULT '',
    seen_size     INTEGER NOT NULL DEFAULT 0,
    seen_change   INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX idx_rewind_items_node ON rewind_items (rewind_id, node_id);
CREATE INDEX idx_rewind_items_status ON rewind_items (rewind_id, status, id);
CREATE INDEX idx_rewind_items_turn ON rewind_items (rewind_id, result, turn, id);

ALTER TABLE node_versions ADD COLUMN hold_until INTEGER;
ALTER TABLE kept_versions ADD COLUMN hold_until INTEGER;

-- +goose Down
ALTER TABLE kept_versions DROP COLUMN hold_until;
ALTER TABLE node_versions DROP COLUMN hold_until;
DROP TABLE rewind_items;
DROP TABLE rewinds;
