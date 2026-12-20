-- +goose Up
-- The email domains a tenant accepts (GitHub #193, docs/TENANT-ADMIN.md
-- "Allowed email domains"): an administrator of the tenant opens accounts with
-- an address at one of them, and nobody of the tenant changes their address to
-- another. Written by the platform operator only.
--
-- One string, the domains separated by a space, each in the spelling the
-- server compares (lower case, an internationalised name in its xn-- form).
-- Default '': every address, which is what every tenant had before. Nothing is
-- checked against the accounts already there.
ALTER TABLE providers ADD COLUMN IF NOT EXISTS allowed_email_domains TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE providers DROP COLUMN IF EXISTS allowed_email_domains;
