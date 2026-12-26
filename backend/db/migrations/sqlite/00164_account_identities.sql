-- +goose Up
-- WHO SIGNS IN TO AN ACCOUNT, AND THE ADDRESS IT IS CHANGING TO (docs/SSO.md,
-- "How a person is recognised" and "Changing an email address").
--
-- user_identities: the permanent identity a sign-in provider knows a person
-- by. The first sign-in finds the account by its address and binds it here;
-- every later one finds it by the identity, whatever address the account has
-- by then. OIDC keeps its own pair on the account (00079) and an LDAP
-- directory's permanent id is users.directory_id (00085); this table is for
-- the providers without one of those.
--   provider       'windows', 'pam', 'proxy-header', 'ldap:<directory>'
--   tenant_id      the tenant the sign-in was for; 0 the platform's own (and
--                  every sign-in of a single-tenant install)
--   subject        the identity in the provider's own terms
--   login_address  the address the provider derives for the person, which the
--                  account need not have any more
--
-- email_changes: the address a person asked for, at most one per account. The
-- account keeps the old address until the new one is confirmed.
--   nonce    names this request in the mailed link, which is signed and never
--            stored; a new request, a cancelled one or a finished one makes
--            the earlier link worthless
--   mailed   0: no mail could be sent, an administrator decides
--   created_at, expires_at   unix seconds; expires_at 0 = does not expire
CREATE TABLE user_identities (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider      TEXT    NOT NULL,
    tenant_id     INTEGER NOT NULL DEFAULT 0,
    subject       TEXT    NOT NULL,
    login_address TEXT    NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX idx_user_identities_subject ON user_identities (provider, tenant_id, subject);
CREATE UNIQUE INDEX idx_user_identities_user ON user_identities (user_id, provider);
CREATE INDEX idx_user_identities_address ON user_identities (login_address);

CREATE TABLE email_changes (
    user_id    INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    email      TEXT    NOT NULL,
    nonce      TEXT    NOT NULL,
    mailed     INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL DEFAULT 0
);

-- +goose Down
DROP TABLE email_changes;
DROP TABLE user_identities;
