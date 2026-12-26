-- +goose Up
-- The permanent identities people sign in with, and the address an account is
-- changing to. See sqlite/00164_account_identities.sql for the model. An
-- identity, and the address that goes with it, is compared byte for byte
-- (utf8mb4_0900_bin: accents, case and trailing spaces all count).
CREATE TABLE user_identities (
    id            BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
    user_id       BIGINT NOT NULL,
    provider      VARCHAR(191) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL,
    tenant_id     BIGINT NOT NULL DEFAULT 0,
    subject       VARCHAR(255) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL,
    login_address VARCHAR(255) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
    UNIQUE KEY idx_user_identities_subject (provider, tenant_id, subject),
    UNIQUE KEY idx_user_identities_user (user_id, provider),
    KEY idx_user_identities_address (login_address),
    CONSTRAINT fk_user_identities_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE email_changes (
    user_id    BIGINT NOT NULL PRIMARY KEY,
    email      VARCHAR(190) NOT NULL,
    nonce      VARCHAR(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL,
    mailed     TINYINT(1) NOT NULL DEFAULT 0,
    created_at BIGINT NOT NULL,
    expires_at BIGINT NOT NULL DEFAULT 0,
    CONSTRAINT fk_email_changes_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- +goose Down
DROP TABLE email_changes;
DROP TABLE user_identities;
