-- +goose Up
-- +goose StatementBegin
-- WHO IS EDITING A FILE (internal/filelock). The model is written out in
-- db/migrations/sqlite/00155_file_locks.sql.
--
-- ⚠ Each table and its indexes are ONE statement, in a block of its own:
-- MySQL DDL is not transactional.
CREATE TABLE IF NOT EXISTS file_locks (
    id              BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    storage_id      BIGINT NOT NULL,
    path_hash       VARCHAR(64) NOT NULL,
    rel             VARCHAR(2048) NOT NULL,
    depth_infinite  BIGINT NOT NULL DEFAULT 0,
    rev             BIGINT NOT NULL DEFAULT 1,
    token_hash      VARCHAR(64) NOT NULL,
    holder_user_id  BIGINT NOT NULL DEFAULT 0,
    holder_name     VARCHAR(255) NOT NULL DEFAULT '',
    client          VARCHAR(16) NOT NULL DEFAULT '',
    label           VARCHAR(255) NOT NULL DEFAULT '',
    device          VARCHAR(64) NOT NULL DEFAULT '',
    owner_xml       VARCHAR(2048) NOT NULL DEFAULT '',
    duration_ms     BIGINT NOT NULL DEFAULT 0,
    taken_ms        BIGINT NOT NULL DEFAULT 0,
    lease_ms        BIGINT NOT NULL DEFAULT 0,
    ended_reason    VARCHAR(16) NOT NULL DEFAULT '',
    ended_by        VARCHAR(255) NOT NULL DEFAULT '',
    INDEX idx_file_locks_path (storage_id, path_hash),
    INDEX idx_file_locks_live (storage_id, lease_ms),
    INDEX idx_file_locks_token (token_hash),
    INDEX idx_file_locks_holder (holder_user_id, lease_ms),
    INDEX idx_file_locks_lease (lease_ms)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS file_lock_storages (
    storage_id BIGINT NOT NULL PRIMARY KEY,
    rev        BIGINT NOT NULL DEFAULT 0
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS file_lock_storages;
-- +goose StatementEnd

-- +goose StatementBegin
DROP TABLE IF EXISTS file_locks;
-- +goose StatementEnd
