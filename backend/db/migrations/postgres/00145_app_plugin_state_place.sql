-- +goose Up
-- An app's per-file records go where their file goes (task #425): a rename,
-- a move, a delete into the trash and its restore rewrite every record at one
-- place - (storage_id, path_hash), every app and key at once - and a delete
-- for good removes them. The primary key leads with plugin_id, so a place
-- across all apps had no index to be found by; this is it. The legacy settle
-- at the start (wasmplugin.SettleLegacyState) joins nodes on the same pair.
CREATE INDEX IF NOT EXISTS idx_app_plugin_state_place ON app_plugin_state (storage_id, path_hash);

-- +goose Down
DROP INDEX IF EXISTS idx_app_plugin_state_place;
