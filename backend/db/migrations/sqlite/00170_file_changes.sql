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
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    at_ms      INTEGER NOT NULL,
    storage_id INTEGER NOT NULL REFERENCES storages(id) ON DELETE CASCADE,
    node_id    INTEGER NOT NULL DEFAULT 0,
    kind       TEXT    NOT NULL,
    node_type  TEXT    NOT NULL DEFAULT '',
    path       TEXT    NOT NULL DEFAULT '',
    dest_path  TEXT    NOT NULL DEFAULT '',
    size       INTEGER NOT NULL DEFAULT 0,
    etag       TEXT    NOT NULL DEFAULT '',
    source     TEXT    NOT NULL DEFAULT 'filex',
    actor_id   INTEGER
);
CREATE INDEX idx_file_changes_storage ON file_changes (storage_id, at_ms);
CREATE INDEX idx_file_changes_node ON file_changes (node_id, id);

CREATE TABLE kept_versions (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    storage_id  INTEGER NOT NULL REFERENCES storages(id) ON DELETE CASCADE,
    node_id     INTEGER NOT NULL,
    owner_id    INTEGER,
    path        TEXT    NOT NULL,
    path_hash   TEXT    NOT NULL,
    version_n   INTEGER NOT NULL,
    storage_key TEXT    NOT NULL,
    size        INTEGER NOT NULL DEFAULT 0,
    etag        TEXT,
    sha256      VARCHAR(64),
    created_at  DATETIME NOT NULL,
    dropped_at  INTEGER NOT NULL
);
CREATE INDEX idx_kept_versions_path ON kept_versions (storage_id, path_hash);
CREATE INDEX idx_kept_versions_dropped ON kept_versions (dropped_at);

-- +goose Down
DROP TABLE kept_versions;
DROP TABLE file_changes;
