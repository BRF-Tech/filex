-- +goose Up
-- IMPORTS FROM ANOTHER CLOUD: a person's connection (import_sources), a folder
-- of it and where it goes (import_jobs), and what became of every file
-- (import_files).
-- See the sqlite variant of this migration for the reasoning.
CREATE TABLE IF NOT EXISTS import_sources (
    id         BIGSERIAL PRIMARY KEY,
    user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider   TEXT NOT NULL,
    url        TEXT NOT NULL,
    login      TEXT NOT NULL DEFAULT '',
    account    TEXT NOT NULL DEFAULT '',
    secret     TEXT NOT NULL DEFAULT '',
    spent      TEXT NOT NULL DEFAULT '',
    minted     BOOLEAN NOT NULL DEFAULT FALSE,
    keep_it    BOOLEAN NOT NULL DEFAULT FALSE,
    created_at BIGINT NOT NULL,
    used_at    BIGINT NOT NULL
);
CREATE INDEX IF NOT EXISTS import_sources_user_idx ON import_sources(user_id);
CREATE TABLE IF NOT EXISTS import_jobs (
    id           BIGSERIAL PRIMARY KEY,
    user_id      BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source_id    BIGINT NOT NULL,
    source_path  TEXT NOT NULL DEFAULT '',
    storage_id   BIGINT NOT NULL,
    dest_path    TEXT NOT NULL DEFAULT '',
    tenant_id    BIGINT NOT NULL DEFAULT 0,
    conflict     TEXT NOT NULL DEFAULT 'skip',
    run          INTEGER NOT NULL DEFAULT 0,
    op_id        BIGINT NOT NULL DEFAULT 0,
    status       TEXT NOT NULL DEFAULT '',
    error_code   TEXT NOT NULL DEFAULT '',
    n_found      BIGINT NOT NULL DEFAULT 0,
    found_bytes  BIGINT NOT NULL DEFAULT 0,
    n_folders    BIGINT NOT NULL DEFAULT 0,
    n_copied     BIGINT NOT NULL DEFAULT 0,
    n_unchanged  BIGINT NOT NULL DEFAULT 0,
    n_skipped    BIGINT NOT NULL DEFAULT 0,
    n_failed     BIGINT NOT NULL DEFAULT 0,
    here_bytes   BIGINT NOT NULL DEFAULT 0,
    created_at   BIGINT NOT NULL,
    finished_at  BIGINT
);
CREATE INDEX IF NOT EXISTS import_jobs_user_idx ON import_jobs(user_id);
CREATE INDEX IF NOT EXISTS import_jobs_op_idx ON import_jobs(op_id);
CREATE TABLE IF NOT EXISTS import_files (
    id         BIGSERIAL PRIMARY KEY,
    import_id  BIGINT NOT NULL REFERENCES import_jobs(id) ON DELETE CASCADE,
    src_hash   TEXT NOT NULL,
    src_path   TEXT NOT NULL,
    is_dir     BOOLEAN NOT NULL DEFAULT FALSE,
    src_etag   TEXT NOT NULL DEFAULT '',
    src_size   BIGINT NOT NULL DEFAULT 0,
    src_mtime  BIGINT NOT NULL DEFAULT 0,
    dst_hash   TEXT NOT NULL DEFAULT '',
    dst_path   TEXT NOT NULL DEFAULT '',
    dst_etag   TEXT NOT NULL DEFAULT '',
    dst_size   BIGINT NOT NULL DEFAULT 0,
    dst_mtime  BIGINT NOT NULL DEFAULT 0,
    state      TEXT NOT NULL,
    reason     TEXT NOT NULL DEFAULT '',
    run        INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS import_files_src_idx ON import_files(import_id, src_hash);
CREATE INDEX IF NOT EXISTS import_files_dst_idx ON import_files(import_id, dst_hash);
CREATE INDEX IF NOT EXISTS import_files_state_idx ON import_files(import_id, state);

-- +goose Down
DROP TABLE IF EXISTS import_files;
DROP TABLE IF EXISTS import_jobs;
DROP TABLE IF EXISTS import_sources;
