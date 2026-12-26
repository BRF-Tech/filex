-- +goose Up
-- IMPORTS FROM ANOTHER CLOUD: a person's connection (import_sources), a folder
-- of it and where it goes (import_jobs), and what became of every file
-- (import_files).
-- See the sqlite variant of this migration for the reasoning.
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS import_sources (
    id         BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    user_id    BIGINT NOT NULL,
    provider   VARCHAR(32) NOT NULL,
    url        VARCHAR(1024) NOT NULL,
    login      VARCHAR(255) NOT NULL DEFAULT '',
    account    VARCHAR(255) NOT NULL DEFAULT '',
    secret     VARCHAR(4096) NOT NULL DEFAULT '',
    spent      VARCHAR(4096) NOT NULL DEFAULT '',
    minted     TINYINT(1) NOT NULL DEFAULT 0,
    keep_it    TINYINT(1) NOT NULL DEFAULT 0,
    created_at BIGINT NOT NULL,
    used_at    BIGINT NOT NULL,
    CONSTRAINT import_sources_user_fk FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX import_sources_user_idx ON import_sources(user_id);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS import_jobs (
    id           BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    user_id      BIGINT NOT NULL,
    source_id    BIGINT NOT NULL,
    source_path  VARCHAR(4096) NOT NULL DEFAULT '',
    storage_id   BIGINT NOT NULL,
    dest_path    VARCHAR(4096) NOT NULL DEFAULT '',
    tenant_id    BIGINT NOT NULL DEFAULT 0,
    conflict     VARCHAR(16) NOT NULL DEFAULT 'skip',
    run          INT NOT NULL DEFAULT 0,
    op_id        BIGINT NOT NULL DEFAULT 0,
    status       VARCHAR(16) NOT NULL DEFAULT '',
    error_code   VARCHAR(64) NOT NULL DEFAULT '',
    n_found      BIGINT NOT NULL DEFAULT 0,
    found_bytes  BIGINT NOT NULL DEFAULT 0,
    n_folders    BIGINT NOT NULL DEFAULT 0,
    n_copied     BIGINT NOT NULL DEFAULT 0,
    n_unchanged  BIGINT NOT NULL DEFAULT 0,
    n_skipped    BIGINT NOT NULL DEFAULT 0,
    n_failed     BIGINT NOT NULL DEFAULT 0,
    here_bytes   BIGINT NOT NULL DEFAULT 0,
    created_at   BIGINT NOT NULL,
    finished_at  BIGINT NULL,
    CONSTRAINT import_jobs_user_fk FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX import_jobs_user_idx ON import_jobs(user_id);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX import_jobs_op_idx ON import_jobs(op_id);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS import_files (
    id         BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    import_id  BIGINT NOT NULL,
    src_hash   VARCHAR(64) NOT NULL,
    src_path   VARCHAR(4096) NOT NULL,
    is_dir     TINYINT(1) NOT NULL DEFAULT 0,
    src_etag   VARCHAR(255) NOT NULL DEFAULT '',
    src_size   BIGINT NOT NULL DEFAULT 0,
    src_mtime  BIGINT NOT NULL DEFAULT 0,
    dst_hash   VARCHAR(64) NOT NULL DEFAULT '',
    dst_path   VARCHAR(4096) NOT NULL DEFAULT '',
    dst_etag   VARCHAR(255) NOT NULL DEFAULT '',
    dst_size   BIGINT NOT NULL DEFAULT 0,
    dst_mtime  BIGINT NOT NULL DEFAULT 0,
    state      VARCHAR(16) NOT NULL,
    reason     VARCHAR(64) NOT NULL DEFAULT '',
    run        INT NOT NULL DEFAULT 0,
    CONSTRAINT import_files_job_fk FOREIGN KEY (import_id) REFERENCES import_jobs(id) ON DELETE CASCADE
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE UNIQUE INDEX import_files_src_idx ON import_files(import_id, src_hash);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX import_files_dst_idx ON import_files(import_id, dst_hash);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX import_files_state_idx ON import_files(import_id, state);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS import_files;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS import_jobs;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS import_sources;
-- +goose StatementEnd
