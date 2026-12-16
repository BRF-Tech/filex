-- +goose Up
ALTER TABLE nodes ADD COLUMN sha256 VARCHAR(64);
ALTER TABLE nodes ADD COLUMN hashed_etag TEXT;
ALTER TABLE node_versions ADD COLUMN sha256 VARCHAR(64);
ALTER TABLE providers ADD COLUMN quota_bytes BIGINT NOT NULL DEFAULT 0;

CREATE TABLE op_transfer_steps (
    op_id BIGINT NOT NULL,
    step_key VARCHAR(64) NOT NULL,
    payload TEXT NOT NULL,
    PRIMARY KEY (op_id, step_key)
);

CREATE TABLE saved_searches (
    id VARCHAR(36) PRIMARY KEY NOT NULL,
    user_id BIGINT NOT NULL,
    name VARCHAR(255) NOT NULL,
    query_text TEXT NOT NULL,
    scope VARCHAR(8) NOT NULL,
    target TEXT NOT NULL,
    filters TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX idx_saved_searches_user ON saved_searches (user_id);

-- +goose Down
DROP TABLE saved_searches;
DROP TABLE op_transfer_steps;
ALTER TABLE providers DROP COLUMN quota_bytes;
ALTER TABLE node_versions DROP COLUMN sha256;
ALTER TABLE nodes DROP COLUMN hashed_etag;
ALTER TABLE nodes DROP COLUMN sha256;
