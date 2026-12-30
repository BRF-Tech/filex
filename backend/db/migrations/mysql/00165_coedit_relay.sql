-- +goose Up
-- THE RELAY OF EDITING TOGETHER GROWS (#630; internal/coedit).
--
-- coedit_sessions.scope_doc: the document key the session began under, once its
-- file was renamed ('' while doc_key still is it). The members bind it into
-- the sealed session key, so it stays what it was while doc_key follows the
-- file. saved_ms, saved_by: the last save, for who opens the file next.
-- rekey_until_ms: nobody joins before then, the encrypted folder's key is being
-- changed.
-- coedit_members.storage_id, path: the file the member joined, so that a save
-- naming it reaches the session's file after a rename.
ALTER TABLE coedit_sessions ADD COLUMN scope_doc VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE coedit_sessions ADD COLUMN saved_ms BIGINT NOT NULL DEFAULT 0;
ALTER TABLE coedit_sessions ADD COLUMN saved_by VARCHAR(255) NOT NULL DEFAULT '';
ALTER TABLE coedit_sessions ADD COLUMN rekey_until_ms BIGINT NOT NULL DEFAULT 0;
ALTER TABLE coedit_members ADD COLUMN storage_id BIGINT NOT NULL DEFAULT 0;
ALTER TABLE coedit_members ADD COLUMN path VARCHAR(2048) NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE coedit_members DROP COLUMN path;
ALTER TABLE coedit_members DROP COLUMN storage_id;
ALTER TABLE coedit_sessions DROP COLUMN rekey_until_ms;
ALTER TABLE coedit_sessions DROP COLUMN saved_by;
ALTER TABLE coedit_sessions DROP COLUMN saved_ms;
ALTER TABLE coedit_sessions DROP COLUMN scope_doc;
