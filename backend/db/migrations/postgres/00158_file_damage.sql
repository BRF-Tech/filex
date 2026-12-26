-- +goose Up
-- The file check's findings (internal/filecheck): a file whose bytes no longer
-- match the SHA-256 recorded for them. fingerprint is the content the digest
-- was recorded for (nodes.hashed_etag), so a finding about content that has
-- since been replaced is never listed. Times are unix seconds; told is 1 once
-- the administrators were notified. No foreign key on purpose: a row whose
-- file is gone is left out by the join and dropped by the next pass.
CREATE TABLE file_damage (
    node_id BIGINT NOT NULL PRIMARY KEY,
    expected VARCHAR(64) NOT NULL,
    found VARCHAR(64) NOT NULL,
    fingerprint TEXT NOT NULL,
    found_at BIGINT NOT NULL,
    checked_at BIGINT NOT NULL,
    told INTEGER NOT NULL DEFAULT 0
);

-- +goose Down
DROP TABLE file_damage;
