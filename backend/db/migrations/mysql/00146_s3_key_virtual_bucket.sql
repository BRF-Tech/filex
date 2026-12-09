-- +goose Up
-- virtual_bucket lets a confined S3 access key answer to a bucket name of its
-- own instead of the backing storage's name. The backing stays the same
-- (bucket + prefix + chroot): the client addresses /virtual/key or
-- virtual.host/key, the name is translated back to the backing bucket right
-- after authentication, and everything downstream — chroot join included —
-- works in storage terms exactly as before. While it is set the backing
-- bucket's own name, its storage uid and every foreign bucket answer
-- NoSuchBucket to this key: the virtual name is the key's whole namespace,
-- so an application can be pointed at a bucket that is really one prefix of
-- a shared storage without ever learning the storage exists.
--
-- VARCHAR(190), not TEXT: MySQL cannot index a TEXT column without a prefix
-- length, and 190 chars of utf8mb4 stay under InnoDB's 3072-byte key ceiling
-- should the column ever need an index. The issue-time validation holds the
-- value to the same 190 bytes.
--
-- Default '': existing keys keep answering to the backing bucket's name.
ALTER TABLE s3_access_keys ADD COLUMN virtual_bucket VARCHAR(190) NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE s3_access_keys DROP COLUMN virtual_bucket;
