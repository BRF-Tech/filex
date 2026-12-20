-- +goose Up
-- The tenant of the audit rows written before 00149: the tenant their account
-- is in today - except the rows an account wrote before the last time a
-- platform operator from another tenant changed it (user.update, through the
-- panel or an API key) or the operating system made it the platform's
-- administrator (auth.os_admin_granted). Moving an account between tenants is
-- such a change, and the row of it does not say from where to where, so those
-- earlier rows are left without a tenant: the platform operator reads them, no
-- tenant does. That hides more than it must (an operator's change that was not
-- a move), never less. Rows with no account keep no tenant.
--
-- Safe to run again: it only fills rows that have no tenant yet, and the
-- helper table is made afresh.
--
-- The join casts both sides: the column's collation is the table's and a
-- CAST's is the connection's, and MySQL will not compare two different ones.
DROP TABLE IF EXISTS audit_tenant_backfill_cut;
CREATE TABLE audit_tenant_backfill_cut (
    user_id BIGINT NOT NULL PRIMARY KEY,
    cut BIGINT NOT NULL
);
INSERT INTO audit_tenant_backfill_cut (user_id, cut)
SELECT t.id, MAX(m.id)
FROM audit_log m
JOIN users t ON CAST(m.target_id AS CHAR) = CAST(t.id AS CHAR)
LEFT JOIN users op ON op.id = m.user_id
WHERE m.target_type = 'user'
  AND m.action IN ('user.update', 'ai.user.update', 'auth.os_admin_granted')
  AND (op.id IS NULL OR op.provider_id IS NULL OR t.provider_id IS NULL OR op.provider_id <> t.provider_id)
GROUP BY t.id;
UPDATE audit_log
SET tenant_id = (SELECT u.provider_id FROM users u WHERE u.id = audit_log.user_id)
WHERE tenant_id IS NULL
  AND user_id IS NOT NULL
  AND id > COALESCE((SELECT c.cut FROM audit_tenant_backfill_cut c WHERE c.user_id = audit_log.user_id), 0);
DROP TABLE audit_tenant_backfill_cut;

-- +goose Down
-- 00149's Down takes the column away; the values are not undone here.
SELECT 1;
