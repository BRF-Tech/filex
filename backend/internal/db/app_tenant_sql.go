package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/brf-tech/filex/backend/internal/model"
)

// AppTenantSQL implements what a tenant has of its own of an installed app
// (migration 00154, internal/wasmplugin tenant.go), written ONCE for every
// engine and embedded in each driver's Store - the arrangement of
// AppSetupSQL. Values of secret settings arrive sealed; this file never
// opens one.
type AppTenantSQL struct {
	Pool *sql.DB
	// Placeholders turns `?` into the engine's own (PostgreSQL:
	// DollarPlaceholders). Nil for SQLite and MySQL.
	Placeholders func(q string) string
}

func (p *AppTenantSQL) exec(ctx context.Context, q string, args ...any) error {
	_, err := Conn(ctx, p.Pool).ExecContext(ctx, rebind(p.Placeholders, q), args...)
	return err
}

func (p *AppTenantSQL) query(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return Conn(ctx, p.Pool).QueryContext(ctx, rebind(p.Placeholders, q), args...)
}

// GetAppTenantSettings answers one tenant's own values, as stored.
func (p *AppTenantSQL) GetAppTenantSettings(ctx context.Context, pluginID, tenantID int64) (map[string]string, error) {
	rows, err := p.query(ctx,
		`SELECT setting_key, value FROM app_plugin_tenant_settings WHERE plugin_id=? AND tenant_id=?`, pluginID, tenantID)
	if err != nil {
		return nil, fmt.Errorf("tenant app settings: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// PutAppTenantSettings writes the values of set and removes the keys of
// drop, in one transaction; every other key stays as it is.
func (p *AppTenantSQL) PutAppTenantSettings(ctx context.Context, pluginID, tenantID int64, set map[string]string, drop []string) error {
	tx, err := BeginOwnTx(ctx, p.Pool)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	del := rebind(p.Placeholders, `DELETE FROM app_plugin_tenant_settings WHERE plugin_id=? AND tenant_id=? AND setting_key=?`)
	ins := rebind(p.Placeholders, `INSERT INTO app_plugin_tenant_settings (plugin_id, tenant_id, setting_key, value) VALUES (?,?,?,?)`)
	for _, k := range drop {
		if _, err := tx.ExecContext(ctx, del, pluginID, tenantID, k); err != nil {
			return fmt.Errorf("drop tenant app setting: %w", err)
		}
	}
	for k, v := range set {
		if _, err := tx.ExecContext(ctx, del, pluginID, tenantID, k); err != nil {
			return fmt.Errorf("replace tenant app setting: %w", err)
		}
		if _, err := tx.ExecContext(ctx, ins, pluginID, tenantID, k, v); err != nil {
			return fmt.Errorf("add tenant app setting: %w", err)
		}
	}
	return tx.Commit()
}

// ListAppTenantSettingKeys answers which settings each tenant has a value of
// its own for: the keys, never a value.
func (p *AppTenantSQL) ListAppTenantSettingKeys(ctx context.Context, pluginID int64) (map[int64][]string, error) {
	rows, err := p.query(ctx,
		`SELECT tenant_id, setting_key FROM app_plugin_tenant_settings WHERE plugin_id=? ORDER BY tenant_id, setting_key`, pluginID)
	if err != nil {
		return nil, fmt.Errorf("tenant app setting keys: %w", err)
	}
	defer rows.Close()
	out := map[int64][]string{}
	for rows.Next() {
		var t int64
		var k string
		if err := rows.Scan(&t, &k); err != nil {
			return nil, err
		}
		out[t] = append(out[t], k)
	}
	return out, rows.Err()
}

// GetAppSettingLocks answers the settings the operator keeps for everybody.
func (p *AppTenantSQL) GetAppSettingLocks(ctx context.Context, pluginID int64) (map[string]bool, error) {
	rows, err := p.query(ctx, `SELECT setting_key FROM app_plugin_setting_locks WHERE plugin_id=?`, pluginID)
	if err != nil {
		return nil, fmt.Errorf("app setting locks: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}

// PutAppSettingLocks replaces the locked settings of an app.
func (p *AppTenantSQL) PutAppSettingLocks(ctx context.Context, pluginID int64, keys []string) error {
	tx, err := BeginOwnTx(ctx, p.Pool)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, rebind(p.Placeholders, `DELETE FROM app_plugin_setting_locks WHERE plugin_id=?`), pluginID); err != nil {
		return fmt.Errorf("clear app setting locks: %w", err)
	}
	for _, k := range keys {
		if _, err := tx.ExecContext(ctx, rebind(p.Placeholders,
			`INSERT INTO app_plugin_setting_locks (plugin_id, setting_key) VALUES (?,?)`), pluginID, k); err != nil {
			return fmt.Errorf("add app setting lock: %w", err)
		}
	}
	return tx.Commit()
}

const appTenantCols = `plugin_id, tenant_id, blocked, switched_off, setup_done_at`

func scanAppTenant(scan func(...any) error) (model.AppPluginTenant, error) {
	var t model.AppPluginTenant
	var blocked, off int64
	err := scan(&t.PluginID, &t.TenantID, &blocked, &off, &t.SetupDoneAt)
	t.Blocked, t.SwitchedOff = blocked != 0, off != 0
	return t, err
}

// GetAppTenant answers one tenant's row for an app; the zero row for none.
func (p *AppTenantSQL) GetAppTenant(ctx context.Context, pluginID, tenantID int64) (model.AppPluginTenant, error) {
	t, err := scanAppTenant(Conn(ctx, p.Pool).QueryRowContext(ctx, rebind(p.Placeholders,
		`SELECT `+appTenantCols+` FROM app_plugin_tenants WHERE plugin_id=? AND tenant_id=?`), pluginID, tenantID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return model.AppPluginTenant{PluginID: pluginID, TenantID: tenantID}, nil
	}
	if err != nil {
		return model.AppPluginTenant{}, fmt.Errorf("tenant app: %w", err)
	}
	return t, nil
}

func (p *AppTenantSQL) listAppTenants(ctx context.Context, where string, id int64) ([]model.AppPluginTenant, error) {
	rows, err := p.query(ctx, `SELECT `+appTenantCols+` FROM app_plugin_tenants WHERE `+where, id)
	if err != nil {
		return nil, fmt.Errorf("tenant apps: %w", err)
	}
	defer rows.Close()
	var out []model.AppPluginTenant
	for rows.Next() {
		t, err := scanAppTenant(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ListAppTenants answers every tenant's row for one app.
func (p *AppTenantSQL) ListAppTenants(ctx context.Context, pluginID int64) ([]model.AppPluginTenant, error) {
	return p.listAppTenants(ctx, `plugin_id=? ORDER BY tenant_id`, pluginID)
}

// ListAppsOfTenant answers one tenant's row for every app that has one.
func (p *AppTenantSQL) ListAppsOfTenant(ctx context.Context, tenantID int64) ([]model.AppPluginTenant, error) {
	return p.listAppTenants(ctx, `tenant_id=? ORDER BY plugin_id`, tenantID)
}

// setAppTenant writes ONE column of a tenant's row, making the row first.
//
// ⚠ One column and never the row: the operator's `blocked` and the tenant's
// `switched_off` are written by two people, and a read-then-write of the row
// would let the tenant's save put back a `blocked` it read a moment earlier.
func (p *AppTenantSQL) setAppTenant(ctx context.Context, pluginID, tenantID int64, col string, v int64) error {
	exists := func() (bool, error) {
		var n int
		err := Conn(ctx, p.Pool).QueryRowContext(ctx, rebind(p.Placeholders,
			`SELECT COUNT(*) FROM app_plugin_tenants WHERE plugin_id=? AND tenant_id=?`), pluginID, tenantID).Scan(&n)
		return n > 0, err
	}
	there, err := exists()
	if err != nil {
		return fmt.Errorf("tenant app: %w", err)
	}
	if !there {
		if err := p.exec(ctx, `INSERT INTO app_plugin_tenants (plugin_id, tenant_id) VALUES (?,?)`, pluginID, tenantID); err != nil {
			// Somebody else made the row in between: that is the row wanted.
			if again, e2 := exists(); e2 != nil || !again {
				return fmt.Errorf("add tenant app: %w", err)
			}
		}
	}
	if err := p.exec(ctx, `UPDATE app_plugin_tenants SET `+col+`=? WHERE plugin_id=? AND tenant_id=?`, v, pluginID, tenantID); err != nil {
		return fmt.Errorf("update tenant app: %w", err)
	}
	return nil
}

func asBit(on bool) int64 {
	if on {
		return 1
	}
	return 0
}

// SetAppTenantBlocked is the operator's word on the app in a tenant.
func (p *AppTenantSQL) SetAppTenantBlocked(ctx context.Context, pluginID, tenantID int64, blocked bool) error {
	return p.setAppTenant(ctx, pluginID, tenantID, "blocked", asBit(blocked))
}

// SetAppTenantOff is the tenant's own switch.
func (p *AppTenantSQL) SetAppTenantOff(ctx context.Context, pluginID, tenantID int64, off bool) error {
	return p.setAppTenant(ctx, pluginID, tenantID, "switched_off", asBit(off))
}

// ResetAppTenantSetups forgets that any tenant finished the app's setup: the
// answers went with the app's data (Reconfigure).
func (p *AppTenantSQL) ResetAppTenantSetups(ctx context.Context, pluginID int64) error {
	return p.exec(ctx, `UPDATE app_plugin_tenants SET setup_done_at=0 WHERE plugin_id=?`, pluginID)
}

// SetAppTenantSetupDone records when the tenant finished the app's setup.
func (p *AppTenantSQL) SetAppTenantSetupDone(ctx context.Context, pluginID, tenantID, at int64) error {
	return p.setAppTenant(ctx, pluginID, tenantID, "setup_done_at", at)
}

// ListStorageTenantIDs answers every tenant a storage is linked to.
func (p *AppTenantSQL) ListStorageTenantIDs(ctx context.Context, storageID int64) ([]int64, error) {
	rows, err := p.query(ctx, `SELECT provider_id FROM provider_storages WHERE storage_id=? ORDER BY provider_id`, storageID)
	if err != nil {
		return nil, fmt.Errorf("storage tenants: %w", err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
