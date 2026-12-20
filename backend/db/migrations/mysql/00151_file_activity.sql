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
    id          BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    at          BIGINT NOT NULL,
    tenant_id   BIGINT NULL,
    storage_id  BIGINT NULL,
    user_id     BIGINT NULL,
    user_label  VARCHAR(320) NOT NULL DEFAULT '',
    credential  VARCHAR(255) NOT NULL DEFAULT '',
    ip          VARCHAR(64) NOT NULL DEFAULT '',
    protocol    VARCHAR(16) NOT NULL,
    action      VARCHAR(32) NOT NULL,
    path        TEXT NOT NULL,
    dest_path   TEXT NULL,
    size_before BIGINT NULL,
    size_after  BIGINT NULL,
    version     VARCHAR(64) NULL,
    result      VARCHAR(16) NOT NULL DEFAULT 'ok',
    detail      TEXT NULL,
    KEY idx_file_activity_tenant (tenant_id, id),
    KEY idx_file_activity_at (at),
    KEY idx_file_activity_user (user_id, id),
    KEY idx_file_activity_storage (storage_id, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;
ALTER TABLE pending_ops ADD COLUMN source_json TEXT NULL;

-- +goose Down
DROP TABLE IF EXISTS file_activity;
ALTER TABLE pending_ops DROP COLUMN source_json;
