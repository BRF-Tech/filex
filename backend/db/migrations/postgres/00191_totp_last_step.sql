-- +goose Up
-- THE LAST AUTHENTICATOR CODE an account used, as its 30-second step (unix
-- time / 30). A code of that step or an earlier one is refused; 0 for none.
ALTER TABLE users ADD COLUMN IF NOT EXISTS totp_last_step BIGINT NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE users DROP COLUMN IF EXISTS totp_last_step;
