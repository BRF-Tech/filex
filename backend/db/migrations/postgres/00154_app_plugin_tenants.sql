-- +goose Up
-- AN APP IN ONE TENANT (docs/MULTI-TENANCY.md → Apps in a tenant).
--
-- An app is installed once, by the platform operator. What a tenant may have
-- of its own is here, and nothing of it is read on a single-tenant install.
--
-- app_plugin_tenant_settings: a tenant's own value of a setting the app's
-- manifest marks `tenant_scoped`. No row: the operator's value holds. A
-- secret is sealed to its own row (secretbox SealFor), so one tenant's value
-- copied into another's row does not open.
CREATE TABLE IF NOT EXISTS app_plugin_tenant_settings (
    plugin_id   BIGINT  NOT NULL,
    tenant_id   BIGINT  NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
    setting_key TEXT    NOT NULL,
    value       TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (plugin_id, tenant_id, setting_key)
);

-- app_plugin_setting_locks: the settings the operator keeps for everybody
-- although the manifest lets a tenant have its own. A tenant's value stays
-- stored and is not read while the lock stands.
CREATE TABLE IF NOT EXISTS app_plugin_setting_locks (
    plugin_id   BIGINT  NOT NULL,
    setting_key TEXT    NOT NULL,
    PRIMARY KEY (plugin_id, setting_key)
);

-- app_plugin_tenants: whether the app runs for the tenant. `blocked` is the
-- operator's word and `switched_off` the tenant's own: two columns, each
-- written alone, so neither can undo the other. `setup_done_at` (unix
-- seconds, 0 = never) is when the tenant finished the app's setup for itself.
CREATE TABLE IF NOT EXISTS app_plugin_tenants (
    plugin_id     BIGINT  NOT NULL,
    tenant_id     BIGINT  NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
    blocked       BIGINT  NOT NULL DEFAULT 0,
    switched_off  BIGINT  NOT NULL DEFAULT 0,
    setup_done_at BIGINT  NOT NULL DEFAULT 0,
    PRIMARY KEY (plugin_id, tenant_id)
);
CREATE INDEX IF NOT EXISTS idx_app_plugin_tenants_tenant ON app_plugin_tenants (tenant_id);

-- +goose Down
DROP TABLE IF EXISTS app_plugin_tenants CASCADE;
DROP TABLE IF EXISTS app_plugin_setting_locks CASCADE;
DROP TABLE IF EXISTS app_plugin_tenant_settings CASCADE;
