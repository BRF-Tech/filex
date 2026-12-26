-- +goose Up
-- Whether the person wrote the account's e-mail address themselves and nobody
-- confirmed it. See sqlite/00163_email_unconfirmed.sql for the model and for
-- the upgrade mark, written only when the database already has accounts.
ALTER TABLE users ADD COLUMN email_unconfirmed TINYINT(1) NOT NULL DEFAULT 0;
INSERT INTO settings (setting_key, value) SELECT 'auth.email_confirmed.upgrade', 'pending' FROM DUAL WHERE EXISTS (SELECT 1 FROM users);

-- +goose Down
DELETE FROM settings WHERE setting_key = 'auth.email_confirmed.upgrade';
ALTER TABLE users DROP COLUMN email_unconfirmed;
