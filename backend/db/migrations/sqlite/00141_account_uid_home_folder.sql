-- +goose Up
-- An identifier for every account that is assigned once and never changes,
-- and whether the account is still owed its own folder (task #400, the New
-- accounts setting's "own folder").
--
-- The folder a new account is given is named after `uid`, never after the
-- username or the address: both can change, two tenants can hold the same
-- username, and a folder named after a person would follow neither. The
-- person's link to the folder is the catalogue's node id (user_node_meta,
-- key `home_folder`), so a rename or a move keeps it.
--
-- ⚠ Nullable, and filled when something first needs it
-- (Store.EnsureUserUID): a UNIQUE index tolerates NULL on every engine we
-- support. `home_folder_due` is set when the account is opened with the
-- setting on and cleared once the folder is made; a sign-in while it is set
-- tries again.
ALTER TABLE users ADD COLUMN uid TEXT;
ALTER TABLE users ADD COLUMN home_folder_due BOOLEAN NOT NULL DEFAULT 0;

CREATE UNIQUE INDEX IF NOT EXISTS idx_users_uid ON users(uid);

-- +goose Down
DROP INDEX IF EXISTS idx_users_uid;
ALTER TABLE users DROP COLUMN home_folder_due;
ALTER TABLE users DROP COLUMN uid;
