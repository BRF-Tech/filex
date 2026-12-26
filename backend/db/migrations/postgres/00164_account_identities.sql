-- +goose Up
-- The permanent identities people sign in with, and the address an account is
-- changing to. See sqlite/00164_account_identities.sql for the model.
CREATE TABLE user_identities (
    id            BIGSERIAL PRIMARY KEY,
    user_id       BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider      TEXT   NOT NULL,
    tenant_id     BIGINT NOT NULL DEFAULT 0,
    subject       TEXT   NOT NULL,
    login_address TEXT   NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX idx_user_identities_subject ON user_identities (provider, tenant_id, subject);
CREATE UNIQUE INDEX idx_user_identities_user ON user_identities (user_id, provider);
CREATE INDEX idx_user_identities_address ON user_identities (login_address);

CREATE TABLE email_changes (
    user_id    BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    email      TEXT    NOT NULL,
    nonce      TEXT    NOT NULL,
    mailed     BOOLEAN NOT NULL DEFAULT FALSE,
    created_at BIGINT  NOT NULL,
    expires_at BIGINT  NOT NULL DEFAULT 0
);

-- +goose Down
DROP TABLE email_changes;
DROP TABLE user_identities;
