-- +goose Up
-- See sqlite/00141_account_uid_home_folder.sql: an account identifier that
-- never changes (the name of the folder the New accounts setting gives) and
-- whether that folder is still owed.
ALTER TABLE users ADD COLUMN IF NOT EXISTS uid TEXT;
ALTER TABLE users ADD COLUMN IF NOT EXISTS home_folder_due BOOLEAN NOT NULL DEFAULT FALSE;

CREATE UNIQUE INDEX IF NOT EXISTS idx_users_uid ON users(uid);

-- +goose Down
DROP INDEX IF EXISTS idx_users_uid;
ALTER TABLE users DROP COLUMN IF EXISTS home_folder_due;
ALTER TABLE users DROP COLUMN IF EXISTS uid;
