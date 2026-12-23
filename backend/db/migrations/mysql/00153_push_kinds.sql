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
ALTER TABLE push_subscriptions ADD COLUMN kind VARCHAR(16) NOT NULL DEFAULT 'webpush';
ALTER TABLE push_subscriptions ADD COLUMN token_id BIGINT NULL DEFAULT NULL;
ALTER TABLE push_subscriptions ADD CONSTRAINT fk_push_subscriptions_token FOREIGN KEY (token_id) REFERENCES api_tokens(id) ON DELETE CASCADE;

-- +goose Down
-- An earlier version would post to an iPhone's row as if it were a browser's.
DELETE FROM push_subscriptions WHERE kind <> 'webpush';
ALTER TABLE push_subscriptions DROP FOREIGN KEY fk_push_subscriptions_token;
ALTER TABLE push_subscriptions DROP COLUMN token_id;
ALTER TABLE push_subscriptions DROP COLUMN kind;
