-- +goose Up
-- The file activity log (GitHub #191; task #519): one row per logical file
-- operation - a file created, changed, deleted or put in the trash, renamed,
-- moved or copied, a folder made, a download, a permission given or taken
-- away, a version restored - on every protocol, beside the administrative
-- audit_log. Written by internal/activity in batches, never updated or deleted
-- by any endpoint.
--
-- tenant_id is the tenant the row was written for: the acting account's at
-- that moment, or for a public link's download (nobody signed in) the tenant
-- of the account that made the link. NULL rows are the platform operator's.
-- `at` is Unix milliseconds, like the other tables read by range. user_label
-- keeps the account's address as it was, so a row still says who after the
-- account is gone.
--
-- pending_ops.source_json is who asked for a queued operation and how (the
-- address, the protocol, the credential): the worker that runs it long after
-- the request writes the activity row.
CREATE TABLE IF NOT EXISTS file_activity (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    at          INTEGER NOT NULL,
    tenant_id   INTEGER,
    storage_id  INTEGER,
    user_id     INTEGER,
    user_label  TEXT NOT NULL DEFAULT '',
    credential  TEXT NOT NULL DEFAULT '',
    ip          TEXT NOT NULL DEFAULT '',
    protocol    TEXT NOT NULL,
    action      TEXT NOT NULL,
    path        TEXT NOT NULL,
    dest_path   TEXT,
    size_before INTEGER,
    size_after  INTEGER,
    version     TEXT,
    result      TEXT NOT NULL DEFAULT 'ok',
    detail      TEXT
);
CREATE INDEX IF NOT EXISTS idx_file_activity_tenant ON file_activity (tenant_id, id);
CREATE INDEX IF NOT EXISTS idx_file_activity_at ON file_activity (at);
CREATE INDEX IF NOT EXISTS idx_file_activity_user ON file_activity (user_id, id);
CREATE INDEX IF NOT EXISTS idx_file_activity_storage ON file_activity (storage_id, id);
ALTER TABLE pending_ops ADD COLUMN source_json TEXT;

-- +goose Down
DROP INDEX IF EXISTS idx_file_activity_storage;
DROP INDEX IF EXISTS idx_file_activity_user;
DROP INDEX IF EXISTS idx_file_activity_at;
DROP INDEX IF EXISTS idx_file_activity_tenant;
DROP TABLE IF EXISTS file_activity;
ALTER TABLE pending_ops DROP COLUMN source_json;
