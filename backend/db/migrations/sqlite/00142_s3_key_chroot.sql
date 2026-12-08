-- +goose Up
-- chroot flips a confined S3 key from IAM-style filtering to mount-style
-- rooting. With the filter the client must address objects by their full
-- path inside the bucket, confinement merely refusing the rest; with chroot
-- the confined prefix becomes the client's root: the client writes keys
-- relative to it and never sees the prefix at all. This is what lets an
-- application that treats its bucket as its whole namespace live inside a
-- shared bucket, one prefix per tenant, with no change to the application.
--
-- Default 0/false: existing keys keep the documented filter semantics.
ALTER TABLE s3_access_keys ADD COLUMN chroot BOOLEAN NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE s3_access_keys DROP COLUMN chroot;
