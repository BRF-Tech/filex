-- +goose Up
-- FOLDER APPEARANCE (filex 0.66, GitHub #157, task #424). See the sqlite
-- migration of the same number for what each column means and why there is
-- both an owner_id and an owner_key.
CREATE TABLE IF NOT EXISTS folder_looks (
    node_id    BIGINT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    tenant_id  BIGINT NOT NULL DEFAULT 0,
    owner_key  BIGINT NOT NULL DEFAULT 0,
    owner_id   BIGINT REFERENCES users(id) ON DELETE CASCADE,
    color      VARCHAR(7) NOT NULL DEFAULT '',
    icon       VARCHAR(80) NOT NULL DEFAULT '',
    icon_sha   VARCHAR(64) NOT NULL DEFAULT '',
    app        VARCHAR(128) NOT NULL DEFAULT '',
    set_by     BIGINT,
    updated_at BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (node_id, tenant_id, owner_key)
);
CREATE INDEX IF NOT EXISTS idx_folder_looks_icon ON folder_looks(tenant_id, icon_sha);
CREATE INDEX IF NOT EXISTS idx_folder_looks_owner ON folder_looks(owner_id);

CREATE TABLE IF NOT EXISTS folder_look_icons (
    tenant_id  BIGINT NOT NULL DEFAULT 0,
    sha256     VARCHAR(64) NOT NULL,
    svg        BYTEA NOT NULL,
    created_at BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (tenant_id, sha256)
);

-- +goose Down
DROP TABLE IF EXISTS folder_look_icons CASCADE;
DROP TABLE IF EXISTS folder_looks CASCADE;
