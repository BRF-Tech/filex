-- +goose Up
-- FOLDER APPEARANCE (filex 0.66, GitHub #157, task #424; docs/thumbnails.md
-- "Folder appearance"): a colour and/or an icon a folder is drawn with, kept
-- by filex and never written to the folder or the disk.
--
--   folder_looks       one row per (folder, tenant, owner). owner_key 0 is
--                      the TEAM's appearance (everybody in the tenant who
--                      sees the folder); owner_key > 0 is that person's own,
--                      seen by them only and drawn over the team's.
--   folder_look_icons  the SVG a person uploaded as an icon, by tenant and
--                      sha256 of its bytes (content-addressed; the bytes
--                      passed folderlook.ValidateSVG before they got here).
--
-- Keyed by the catalogue row's id, so a rename or a move inside one storage
-- (Store.MoveNode, where every surface's rename and move ends), the trash and
-- a restore keep it, and a purge removes it (ON DELETE CASCADE).
--
-- ⚠ owner_key AND owner_id: owner_id is the foreign key (a deleted account's
-- own appearances go with it); owner_key is the same number with 0 for the
-- team, because the primary key must hold for team rows too and a NULL never
-- collides in a key (the reason tags have two UNIQUE keys, 00055). The store
-- writes both (db.FolderLookSQL); nothing else does.
--
-- ⚠ icon is an emblem name (folderlook.Emblems) or `svg:<sha256>`; icon_sha
-- is the sha alone (or ''), so the icon sweep joins on a column instead of
-- concatenating strings, which MySQL spells differently.
--
-- Times are unix seconds (BIGINT), so no engine's timestamp spelling is
-- involved.
CREATE TABLE IF NOT EXISTS folder_looks (
    node_id    INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    tenant_id  INTEGER NOT NULL DEFAULT 0,
    owner_key  INTEGER NOT NULL DEFAULT 0,
    owner_id   INTEGER REFERENCES users(id) ON DELETE CASCADE,
    color      TEXT NOT NULL DEFAULT '',
    icon       TEXT NOT NULL DEFAULT '',
    icon_sha   TEXT NOT NULL DEFAULT '',
    app        TEXT NOT NULL DEFAULT '',
    set_by     INTEGER,
    updated_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (node_id, tenant_id, owner_key)
);
CREATE INDEX IF NOT EXISTS idx_folder_looks_icon ON folder_looks(tenant_id, icon_sha);
CREATE INDEX IF NOT EXISTS idx_folder_looks_owner ON folder_looks(owner_id);

CREATE TABLE IF NOT EXISTS folder_look_icons (
    tenant_id  INTEGER NOT NULL DEFAULT 0,
    sha256     TEXT NOT NULL,
    svg        BLOB NOT NULL,
    created_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (tenant_id, sha256)
);

-- +goose Down
DROP TABLE IF EXISTS folder_look_icons;
DROP TABLE IF EXISTS folder_looks;
