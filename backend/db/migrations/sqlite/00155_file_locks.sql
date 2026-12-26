-- +goose Up
-- +goose StatementBegin
-- WHO IS EDITING A FILE (internal/filelock, docs/PROTOCOLS.md -> Locks).
--
-- One table for every client that takes a lock on a file: WebDAV (RFC 4918
-- class 2) and a `filex mount` drive. It is in the database so that they see
-- each other's, and so that several filex processes on one database do.
--
-- A lock is LIVE while lease_ms is in the future, and nothing else says so:
-- renewing moves lease_ms on, ending a lock sets it to the moment it ended.
-- A row that is no longer live is kept for a day, so that its holder can be
-- told how it was lost, and is then removed.
--
-- storage_id, rel   what is locked, by the storage's id (never its name: two
--                   tenants may use one name) and the path in it.
-- path_hash         hex SHA-256 of the path. Every question asks by it: a
--                   path is compared byte for byte on every engine, and an
--                   index on it has a fixed width.
-- depth_infinite    1: a folder's lock that covers everything below it.
-- rev               counts the row's writes, so a renewal always changes it.
-- token_hash        hex SHA-256 of the lock's token. The token is not stored.
-- holder_*          the account (0 = unknown, a lock carried over from the
--                   lock file of an older filex) and its display name.
-- client, label     webdav, mount, ...; the client's own label (a computer's
--                   name), shown to its holder alone.
-- device            what tells two computers of one name apart: random, made
--                   once on each. Shown to its holder alone, too.
-- owner_xml         what a WebDAV client wrote as the lock's owner.
-- *_ms              Unix MILLISECONDS: how long the lock lasts without a
--                   renewal, when it was taken, when it runs out.
-- ended_reason, _by how a lock that did not run out ended, and who ended it.
CREATE TABLE IF NOT EXISTS file_locks (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    storage_id      INTEGER NOT NULL,
    path_hash       TEXT NOT NULL,
    rel             TEXT NOT NULL,
    depth_infinite  INTEGER NOT NULL DEFAULT 0,
    rev             INTEGER NOT NULL DEFAULT 1,
    token_hash      TEXT NOT NULL,
    holder_user_id  INTEGER NOT NULL DEFAULT 0,
    holder_name     TEXT NOT NULL DEFAULT '',
    client          TEXT NOT NULL DEFAULT '',
    label           TEXT NOT NULL DEFAULT '',
    device          TEXT NOT NULL DEFAULT '',
    owner_xml       TEXT NOT NULL DEFAULT '',
    duration_ms     INTEGER NOT NULL DEFAULT 0,
    taken_ms        INTEGER NOT NULL DEFAULT 0,
    lease_ms        INTEGER NOT NULL DEFAULT 0,
    ended_reason    TEXT NOT NULL DEFAULT '',
    ended_by        TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_file_locks_path ON file_locks (storage_id, path_hash);
CREATE INDEX IF NOT EXISTS idx_file_locks_live ON file_locks (storage_id, lease_ms);
CREATE INDEX IF NOT EXISTS idx_file_locks_token ON file_locks (token_hash);
CREATE INDEX IF NOT EXISTS idx_file_locks_holder ON file_locks (holder_user_id, lease_ms);
CREATE INDEX IF NOT EXISTS idx_file_locks_lease ON file_locks (lease_ms);

-- file_lock_storages: one row per storage. Taking a lock writes the storage's
-- row first and then looks for a lock in the way, so two that are taken at
-- once are taken one after the other. (No unique key can say it: a folder's
-- lock is in the way of every path below the folder.)
CREATE TABLE IF NOT EXISTS file_lock_storages (
    storage_id INTEGER PRIMARY KEY,
    rev        INTEGER NOT NULL DEFAULT 0
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS file_lock_storages;
DROP TABLE IF EXISTS file_locks;
-- +goose StatementEnd
