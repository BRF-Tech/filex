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
    id           BIGSERIAL PRIMARY KEY,
    storage_id   BIGINT NOT NULL REFERENCES storages(id) ON DELETE CASCADE,
    path         TEXT NOT NULL DEFAULT '',
    at_ms        BIGINT NOT NULL,
    account_ids  TEXT NOT NULL,
    new_files    TEXT NOT NULL DEFAULT 'trash',
    new_folder   TEXT NOT NULL DEFAULT '',
    state        TEXT NOT NULL DEFAULT 'preparing',
    step         TEXT NOT NULL DEFAULT '',
    step_at      BIGINT NOT NULL DEFAULT 0,
    record_since BIGINT,
    created_by   BIGINT NOT NULL DEFAULT 0,
    created_ms   BIGINT NOT NULL,
    ready_ms     BIGINT,
    started_ms   BIGINT,
    finished_ms  BIGINT,
    error        TEXT NOT NULL DEFAULT '',
    bytes_free   BIGINT,
    op_id        BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX idx_rewinds_storage ON rewinds (storage_id, id);

CREATE TABLE rewind_items (
    id            BIGSERIAL PRIMARY KEY,
    rewind_id     BIGINT NOT NULL REFERENCES rewinds(id) ON DELETE CASCADE,
    node_id       BIGINT NOT NULL,
    kind          TEXT NOT NULL DEFAULT 'file',
    path          TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL DEFAULT '',
    action        TEXT NOT NULL DEFAULT '',
    reason        TEXT NOT NULL DEFAULT '',
    version_id    BIGINT,
    version_ms    BIGINT,
    size_now      BIGINT NOT NULL DEFAULT 0,
    size_then     BIGINT,
    changed_by    TEXT NOT NULL DEFAULT '',
    last_ms       BIGINT NOT NULL DEFAULT 0,
    moved_from    TEXT NOT NULL DEFAULT '',
    selected      INTEGER NOT NULL DEFAULT 0,
    new_files     TEXT NOT NULL DEFAULT '',
    turn          INTEGER NOT NULL DEFAULT 0,
    result        TEXT NOT NULL DEFAULT '',
    result_reason TEXT NOT NULL DEFAULT '',
    seen_path     TEXT NOT NULL DEFAULT '',
    goes_to       TEXT NOT NULL DEFAULT '',
    seen_etag     TEXT NOT NULL DEFAULT '',
    seen_size     BIGINT NOT NULL DEFAULT 0,
    seen_change   BIGINT NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX idx_rewind_items_node ON rewind_items (rewind_id, node_id);
CREATE INDEX idx_rewind_items_status ON rewind_items (rewind_id, status, id);
CREATE INDEX idx_rewind_items_turn ON rewind_items (rewind_id, result, turn, id);

ALTER TABLE node_versions ADD COLUMN hold_until BIGINT;
ALTER TABLE kept_versions ADD COLUMN hold_until BIGINT;

-- +goose Down
ALTER TABLE kept_versions DROP COLUMN hold_until;
ALTER TABLE node_versions DROP COLUMN hold_until;
DROP TABLE rewind_items;
DROP TABLE rewinds;
