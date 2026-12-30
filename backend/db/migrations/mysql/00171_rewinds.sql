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
    id           BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    storage_id   BIGINT NOT NULL,
    path         VARCHAR(2048) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL DEFAULT '',
    at_ms        BIGINT NOT NULL,
    account_ids  TEXT NOT NULL,
    new_files    VARCHAR(16) NOT NULL DEFAULT 'trash',
    new_folder   VARCHAR(2048) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL DEFAULT '',
    state        VARCHAR(16) NOT NULL DEFAULT 'preparing',
    step         VARCHAR(16) NOT NULL DEFAULT '',
    step_at      BIGINT NOT NULL DEFAULT 0,
    record_since BIGINT,
    created_by   BIGINT NOT NULL DEFAULT 0,
    created_ms   BIGINT NOT NULL,
    ready_ms     BIGINT,
    started_ms   BIGINT,
    finished_ms  BIGINT,
    error        VARCHAR(64) NOT NULL DEFAULT '',
    bytes_free   BIGINT,
    op_id        BIGINT NOT NULL DEFAULT 0,
    INDEX idx_rewinds_storage (storage_id, id),
    CONSTRAINT fk_rewinds_storage FOREIGN KEY (storage_id) REFERENCES storages(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE rewind_items (
    id            BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    rewind_id     BIGINT NOT NULL,
    node_id       BIGINT NOT NULL,
    kind          VARCHAR(16) NOT NULL DEFAULT 'file',
    path          VARCHAR(2048) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL DEFAULT '',
    status        VARCHAR(16) NOT NULL DEFAULT '',
    action        VARCHAR(16) NOT NULL DEFAULT '',
    reason        VARCHAR(32) NOT NULL DEFAULT '',
    version_id    BIGINT,
    version_ms    BIGINT,
    size_now      BIGINT NOT NULL DEFAULT 0,
    size_then     BIGINT,
    changed_by    VARCHAR(255) NOT NULL DEFAULT '',
    last_ms       BIGINT NOT NULL DEFAULT 0,
    moved_from    VARCHAR(2048) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL DEFAULT '',
    selected      INT NOT NULL DEFAULT 0,
    new_files     VARCHAR(16) NOT NULL DEFAULT '',
    turn          INT NOT NULL DEFAULT 0,
    result        VARCHAR(16) NOT NULL DEFAULT '',
    result_reason VARCHAR(32) NOT NULL DEFAULT '',
    seen_path     VARCHAR(2048) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL DEFAULT '',
    goes_to       VARCHAR(2048) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL DEFAULT '',
    seen_etag     VARCHAR(190) NOT NULL DEFAULT '',
    seen_size     BIGINT NOT NULL DEFAULT 0,
    seen_change   BIGINT NOT NULL DEFAULT 0,
    UNIQUE INDEX idx_rewind_items_node (rewind_id, node_id),
    INDEX idx_rewind_items_status (rewind_id, status, id),
    INDEX idx_rewind_items_turn (rewind_id, result, turn, id),
    CONSTRAINT fk_rewind_items_rewind FOREIGN KEY (rewind_id) REFERENCES rewinds(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

ALTER TABLE node_versions ADD COLUMN hold_until BIGINT;
ALTER TABLE kept_versions ADD COLUMN hold_until BIGINT;

-- +goose Down
ALTER TABLE kept_versions DROP COLUMN hold_until;
ALTER TABLE node_versions DROP COLUMN hold_until;
DROP TABLE rewind_items;
DROP TABLE rewinds;
