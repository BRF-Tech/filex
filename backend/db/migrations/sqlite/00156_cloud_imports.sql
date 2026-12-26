-- +goose Up
-- IMPORTS FROM ANOTHER CLOUD: a person's connection (import_sources), a folder
-- of it and where it goes (import_jobs), and what became of every file
-- (import_files).
--
-- import_sources.secret is sealed (secretbox, bound to the row) and emptied
-- when the person disconnects or an import ends with nothing left to do; an
-- API answer never carries it. provider says what the row is, so another cloud
-- is another value here and not another table: its secret is whatever that
-- provider's sign-in gave, sealed the same way. spent holds, sealed as well,
-- the credentials a new sign-in replaced while an import was still reading with
-- them: they are taken back at their server once it has ended.
--
-- import_files is one row per file the import has dealt with. It is what a
-- restart carries on from, what tells a second run that a file is here and
-- has not changed at the source, and the list of the files that could not be
-- brought. src_hash and dst_hash are the sha256 of the paths: MySQL cannot
-- index a path of this length.
--
-- import_jobs holds the last run's figures itself: the operation's row
-- (op_id) is pruned after a month. The storage is held by id, with the tenant
-- it was in (tenant_id, db.StorageStamp). Times are unix seconds, so no
-- engine's timestamp spelling is involved.
CREATE TABLE IF NOT EXISTS import_sources (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider   TEXT NOT NULL,
    url        TEXT NOT NULL,
    login      TEXT NOT NULL DEFAULT '',
    account    TEXT NOT NULL DEFAULT '',
    secret     TEXT NOT NULL DEFAULT '',
    spent      TEXT NOT NULL DEFAULT '',
    minted     INTEGER NOT NULL DEFAULT 0,
    keep_it    INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    used_at    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS import_sources_user_idx ON import_sources(user_id);
CREATE TABLE IF NOT EXISTS import_jobs (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source_id    INTEGER NOT NULL,
    source_path  TEXT NOT NULL DEFAULT '',
    storage_id   INTEGER NOT NULL,
    dest_path    TEXT NOT NULL DEFAULT '',
    tenant_id    INTEGER NOT NULL DEFAULT 0,
    conflict     TEXT NOT NULL DEFAULT 'skip',
    run          INTEGER NOT NULL DEFAULT 0,
    op_id        INTEGER NOT NULL DEFAULT 0,
    status       TEXT NOT NULL DEFAULT '',
    error_code   TEXT NOT NULL DEFAULT '',
    n_found      INTEGER NOT NULL DEFAULT 0,
    found_bytes  INTEGER NOT NULL DEFAULT 0,
    n_folders    INTEGER NOT NULL DEFAULT 0,
    n_copied     INTEGER NOT NULL DEFAULT 0,
    n_unchanged  INTEGER NOT NULL DEFAULT 0,
    n_skipped    INTEGER NOT NULL DEFAULT 0,
    n_failed     INTEGER NOT NULL DEFAULT 0,
    here_bytes   INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL,
    finished_at  INTEGER
);
CREATE INDEX IF NOT EXISTS import_jobs_user_idx ON import_jobs(user_id);
CREATE INDEX IF NOT EXISTS import_jobs_op_idx ON import_jobs(op_id);
CREATE TABLE IF NOT EXISTS import_files (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    import_id  INTEGER NOT NULL REFERENCES import_jobs(id) ON DELETE CASCADE,
    src_hash   TEXT NOT NULL,
    src_path   TEXT NOT NULL,
    is_dir     INTEGER NOT NULL DEFAULT 0,
    src_etag   TEXT NOT NULL DEFAULT '',
    src_size   INTEGER NOT NULL DEFAULT 0,
    src_mtime  INTEGER NOT NULL DEFAULT 0,
    dst_hash   TEXT NOT NULL DEFAULT '',
    dst_path   TEXT NOT NULL DEFAULT '',
    dst_etag   TEXT NOT NULL DEFAULT '',
    dst_size   INTEGER NOT NULL DEFAULT 0,
    dst_mtime  INTEGER NOT NULL DEFAULT 0,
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
