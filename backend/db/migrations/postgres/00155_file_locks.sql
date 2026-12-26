-- +goose Up
-- +goose StatementBegin
-- WHO IS EDITING A FILE (internal/filelock). The model is written out in
-- db/migrations/sqlite/00155_file_locks.sql.
CREATE TABLE IF NOT EXISTS file_locks (
    id              BIGSERIAL PRIMARY KEY,
    storage_id      BIGINT NOT NULL,
    path_hash       TEXT NOT NULL,
    rel             TEXT NOT NULL,
    depth_infinite  BIGINT NOT NULL DEFAULT 0,
    rev             BIGINT NOT NULL DEFAULT 1,
    token_hash      TEXT NOT NULL,
    holder_user_id  BIGINT NOT NULL DEFAULT 0,
    holder_name     TEXT NOT NULL DEFAULT '',
    client          TEXT NOT NULL DEFAULT '',
    label           TEXT NOT NULL DEFAULT '',
    device          TEXT NOT NULL DEFAULT '',
    owner_xml       TEXT NOT NULL DEFAULT '',
    duration_ms     BIGINT NOT NULL DEFAULT 0,
    taken_ms        BIGINT NOT NULL DEFAULT 0,
    lease_ms        BIGINT NOT NULL DEFAULT 0,
    ended_reason    TEXT NOT NULL DEFAULT '',
    ended_by        TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_file_locks_path ON file_locks (storage_id, path_hash);
CREATE INDEX IF NOT EXISTS idx_file_locks_live ON file_locks (storage_id, lease_ms);
CREATE INDEX IF NOT EXISTS idx_file_locks_token ON file_locks (token_hash);
CREATE INDEX IF NOT EXISTS idx_file_locks_holder ON file_locks (holder_user_id, lease_ms);
CREATE INDEX IF NOT EXISTS idx_file_locks_lease ON file_locks (lease_ms);

CREATE TABLE IF NOT EXISTS file_lock_storages (
    storage_id BIGINT PRIMARY KEY,
    rev        BIGINT NOT NULL DEFAULT 0
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS file_lock_storages;
DROP TABLE IF EXISTS file_locks;
-- +goose StatementEnd
