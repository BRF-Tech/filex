-- +goose Up
-- public_access is the anonymous S3 policy of a storage: empty means every
-- request must be signed; 'read' allows unsigned GET/HEAD of objects only
-- (listing, writes and deletes stay refused). Existing storages stay private.
ALTER TABLE storages ADD COLUMN IF NOT EXISTS public_access TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE storages DROP COLUMN IF EXISTS public_access;
