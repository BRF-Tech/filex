-- +goose Up
-- tenant_id is the tenant an audit row belongs to, written when the row is
-- written: the tenant of the account that acted, at that moment (NULL for a
-- row nobody signed in wrote - a sign-in refusal, a scheduled job - which only
-- the platform operator reads). A tenant administrator's Audit page reads
-- rows by it, in the query (GitHub #191). 00150 fills it in for the rows
-- written before.
ALTER TABLE audit_log ADD COLUMN tenant_id INTEGER;
CREATE INDEX IF NOT EXISTS idx_audit_log_tenant ON audit_log (tenant_id, id);

-- +goose Down
DROP INDEX IF EXISTS idx_audit_log_tenant;
ALTER TABLE audit_log DROP COLUMN tenant_id;
