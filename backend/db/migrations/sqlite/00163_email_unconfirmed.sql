-- +goose Up
-- WHOSE WORD AN ACCOUNT'S E-MAIL ADDRESS IS (docs/SSO.md, "An address nobody
-- confirmed").
--
-- A sign-in through an identity provider or a directory finds an account that
-- is not bound to anybody yet by its e-mail address. That is sound only while
-- the address was put there by somebody who may say whose it is: an
-- administrator, the identity provider, the directory, or the mailbox itself
-- (a confirmed sign-up). People may also change their own address, and nobody
-- checks what they write.
--
--   email_unconfirmed  the person wrote the address and nobody confirmed it.
--                      The account works as ever; it is only never handed to
--                      an outside identity on the strength of the address
--                      (auth.AccountByAddress). Cleared when an
--                      administrator confirms the address, and when the
--                      directory or the sign-up's link writes or confirms it.
--
-- Addresses changed before this column are looked for once, at the first
-- start, in the audit log (authsetup.UpgradeEmailConfirmed), which reads the
-- mark below: written only when the database already has accounts, i.e. never
-- on a fresh install.
ALTER TABLE users ADD COLUMN email_unconfirmed INTEGER NOT NULL DEFAULT 0;
INSERT INTO settings (setting_key, value) SELECT 'auth.email_confirmed.upgrade', 'pending' WHERE EXISTS (SELECT 1 FROM users);

-- +goose Down
DELETE FROM settings WHERE setting_key = 'auth.email_confirmed.upgrade';
ALTER TABLE users DROP COLUMN email_unconfirmed;
