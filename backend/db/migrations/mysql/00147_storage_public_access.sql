-- +goose Up
-- public_access is the anonymous S3 policy of a storage: empty means every
-- request must be signed; 'read' allows unsigned GET/HEAD of objects only
-- (listing, writes and deletes stay refused). Existing storages stay private.
ALTER TABLE storages ADD COLUMN public_access VARCHAR(16) NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE storages DROP COLUMN public_access;
