-- +goose Up
-- PUSH ON THE PHONE APPS (docs/NOTIFICATIONS.md -> Push on the phone apps,
-- internal/notify push_kinds.go). Additive: every device there is stays the
-- Web Push subscription it was.
--
--   kind      how a push reaches the device: `webpush` (a browser),
--             `unifiedpush` (the endpoint an Android distributor gave), `apns`
--             (an iPhone or iPad through the relay; endpoint then holds
--             `apns:<environment>:<device token>`, which is an address too and
--             is never answered either).
--   token_id  the API key that registered the device, NULL for a browser
--             signed in as the person. A key sees and removes only its own
--             devices, and they go with it: the key deleted, the device is
--             (ON DELETE CASCADE).
--
ALTER TABLE push_subscriptions ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT 'webpush';
ALTER TABLE push_subscriptions ADD COLUMN IF NOT EXISTS token_id BIGINT REFERENCES api_tokens(id) ON DELETE CASCADE;
CREATE INDEX IF NOT EXISTS idx_push_subscriptions_token ON push_subscriptions (token_id);

-- +goose Down
-- An earlier version would post to an iPhone's row as if it were a browser's.
DELETE FROM push_subscriptions WHERE kind <> 'webpush';
DROP INDEX IF EXISTS idx_push_subscriptions_token;
ALTER TABLE push_subscriptions DROP COLUMN IF EXISTS token_id;
ALTER TABLE push_subscriptions DROP COLUMN IF EXISTS kind;
