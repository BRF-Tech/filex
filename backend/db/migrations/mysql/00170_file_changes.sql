-- +goose Up
-- WHAT HAPPENED TO THE FILES, AND THE VERSIONS OF FILES THAT ARE GONE
-- (docs/TRASH-VERSIONING.md, "The protection period").
--
-- file_changes: one row for each change of a file or a folder, whoever made
-- it: a person through filex, or the storage scan that found it. A folder that
-- is moved, renamed or put in the trash is one row, not one for each file in
-- it. Rows are only added, and pruned a week after the protection period.
--   at_ms      when, unix milliseconds
--   node_id    the file's row at that time; not a foreign key, the row may go
--   kind       create, content, move, trash, untrash, gone; gap: changes of
--              this storage before this row may be missing
--   dest_path  where it went (move, trash, untrash)
--   size, etag the content before the change (content, trash, gone), or the
--              one it began with (create)
--   source     filex or scan
--   actor_id   the account that did it; NULL when nobody in filex did
--
-- kept_versions: versions of files that were deleted or renamed on the storage
-- itself. The file's row is gone, and node_versions rows go with it; these
-- stay for the protection period and become the versions of a file that comes
-- back to the same path. dropped_at is unix seconds.
CREATE TABLE file_changes (
    id         BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    at_ms      BIGINT NOT NULL,
    storage_id BIGINT NOT NULL,
    node_id    BIGINT NOT NULL DEFAULT 0,
    kind       VARCHAR(16) NOT NULL,
    node_type  VARCHAR(16)    NOT NULL DEFAULT '',
    path       VARCHAR(2048) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL DEFAULT '',
    dest_path  VARCHAR(2048) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL DEFAULT '',
    size       BIGINT NOT NULL DEFAULT 0,
    etag       VARCHAR(190)    NOT NULL DEFAULT '',
    source     VARCHAR(16)    NOT NULL DEFAULT 'filex',
    actor_id   BIGINT,
    INDEX idx_file_changes_storage (storage_id, at_ms),
    INDEX idx_file_changes_node (node_id, id),
    CONSTRAINT fk_file_changes_storage FOREIGN KEY (storage_id) REFERENCES storages(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE kept_versions (
    id          BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    storage_id  BIGINT NOT NULL,
    node_id     BIGINT NOT NULL,
    owner_id    BIGINT,
    path        VARCHAR(2048) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
    path_hash   VARCHAR(64)    NOT NULL,
    version_n   INT NOT NULL,
    storage_key VARCHAR(2048)    NOT NULL,
    size        BIGINT NOT NULL DEFAULT 0,
    etag        VARCHAR(190),
    sha256      VARCHAR(64),
    created_at  DATETIME(6) NOT NULL,
    dropped_at  BIGINT NOT NULL,
    INDEX idx_kept_versions_path (storage_id, path_hash),
    INDEX idx_kept_versions_dropped (dropped_at),
    CONSTRAINT fk_kept_versions_storage FOREIGN KEY (storage_id) REFERENCES storages(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- +goose Down
DROP TABLE kept_versions;
DROP TABLE file_changes;
