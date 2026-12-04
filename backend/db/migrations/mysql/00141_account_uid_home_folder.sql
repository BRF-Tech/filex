-- +goose Up
-- See sqlite/00141_account_uid_home_folder.sql: an account identifier that
-- never changes (the name of the folder the New accounts setting gives) and
-- whether that folder is still owed.
--
-- ⚠ One statement, as in 00037_storage_uid.sql: MySQL has no
-- ADD COLUMN IF NOT EXISTS and its DDL is not transactional. VARCHAR(36), not
-- TEXT: a UNIQUE index on TEXT needs a prefix, which guarantees nothing.
ALTER TABLE users ADD COLUMN uid VARCHAR(36) NULL, ADD COLUMN home_folder_due BOOLEAN NOT NULL DEFAULT 0, ADD UNIQUE KEY idx_users_uid (uid);

-- +goose Down
ALTER TABLE users DROP INDEX idx_users_uid, DROP COLUMN home_folder_due, DROP COLUMN uid;
