-- +goose Up
-- FOLDER APPEARANCE (filex 0.66, GitHub #157, task #424). See the sqlite
-- migration of the same number for what each column means and why there is
-- both an owner_id and an owner_key.
--
-- ⚠ color, icon, icon_sha and sha256 are ASCII compared byte for byte: a hex
-- value and an emblem name are ASCII, and the table default (ai_ci) would make
-- `svg:ABC…` and `svg:abc…` one key.
CREATE TABLE IF NOT EXISTS folder_looks (
    node_id    BIGINT NOT NULL,
    tenant_id  BIGINT NOT NULL DEFAULT 0,
    owner_key  BIGINT NOT NULL DEFAULT 0,
    owner_id   BIGINT NULL,
    color      VARCHAR(7) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
    icon       VARCHAR(80) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
    icon_sha   VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
    app        VARCHAR(128) NOT NULL DEFAULT '',
    set_by     BIGINT NULL,
    updated_at BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (node_id, tenant_id, owner_key),
    KEY idx_folder_looks_icon (tenant_id, icon_sha),
    KEY idx_folder_looks_owner (owner_id),
    CONSTRAINT fk_folder_looks_node FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE,
    CONSTRAINT fk_folder_looks_owner FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS folder_look_icons (
    tenant_id  BIGINT NOT NULL DEFAULT 0,
    sha256     CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    svg        BLOB NOT NULL,
    created_at BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (tenant_id, sha256)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- +goose Down
DROP TABLE IF EXISTS folder_look_icons;
DROP TABLE IF EXISTS folder_looks;
