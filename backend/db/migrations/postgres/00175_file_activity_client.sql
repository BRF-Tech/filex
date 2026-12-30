-- +goose Up
-- WHICH PROGRAM a row of the file activity log came from (internal/activity):
-- browser, desktop, mobile, mount, sync or cli, as the program said about
-- itself. "" for a row written before this, and for a program that is none of
-- filex's own: the protocol and the credential are all that is known of it.
--
ALTER TABLE file_activity ADD COLUMN IF NOT EXISTS client TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE file_activity DROP COLUMN IF EXISTS client;
