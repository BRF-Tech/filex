-- +goose Up
-- SIGNING A PERSON'S CONNECTED APPS OUT (internal/auth device_signout.go).
-- Additive: a key made before this reads 0.
--
--   device_token_id  the phone's or computer's own key (source `desktop`) this
--                    key was made for: the phone app keeps a folder in step
--                    with a key held to that folder (POST /api/tokens with
--                    `for_device`). 0 for every other key. Not a foreign key:
--                    the mark outlives the device's own key, so the folder's
--                    key is still known for what it is when that one is gone.
--
ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS device_token_id BIGINT NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE api_tokens DROP COLUMN IF EXISTS device_token_id;
