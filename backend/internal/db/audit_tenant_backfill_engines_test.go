package db_test

import (
	"context"
	"database/sql"
	"strconv"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// versionBeforeAuditTenant is the last migration before 00149 (the audit
// log's tenant column) and 00150 (its backfill).
const versionBeforeAuditTenant = 148

// The upgrade to 00149 + 00150 (GitHub #191) on every engine. The rows written
// before it get the tenant their account is in today, except those an
// account wrote before the last change a platform operator from another
// tenant made to it (user.update through the panel or an API key) or the
// operating system's grant of the platform's administration: moving an
// account between tenants is such a change, and its row does not say from
// where to where, so the rows before it are the operator's alone. A change
// by the account's own tenant's administrator hides nothing; a change by the
// operator that was not a move hides the rows before it too (more than it
// must, never less). Rows with no account keep no tenant. Running the backfill
// again changes nothing.
func TestAuditTenantBackfillOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			admin := ""
			if e.dsnEnv != "" {
				if admin = envOrSkip(t, e); admin == "" {
					return
				}
			}
			drv, err := db.Get(e.driver)
			require.NoError(t, err)
			ctx := context.Background()
			sqlDB, err := drv.Open(ctx, e.fresh(t, admin))
			require.NoError(t, err)
			t.Cleanup(func() { _ = sqlDB.Close() })

			goose.SetBaseFS(drv.MigrationsFS())
			defer goose.SetBaseFS(nil)
			require.NoError(t, goose.SetDialect(drv.Dialect()))
			require.NoError(t, goose.UpToContext(ctx, sqlDB, ".", versionBeforeAuditTenant))
			store := drv.NewStore(sqlDB)

			// The tenants and the people in plain SQL: today's store reads every column of today's
			// table, and these are the tables of 00148.
			providerID := func(where string) *model.Provider {
				t.Helper()
				p := &model.Provider{}
				require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT id FROM providers WHERE `+where).Scan(&p.ID), e.name)
				return p
			}
			tenantRow := func(slug string) *model.Provider {
				t.Helper()
				_, err := sqlDB.ExecContext(ctx, `INSERT INTO providers (slug, realm, name, auth_type) VALUES ('`+slug+`', '`+slug+`', '`+slug+`', 'local')`)
				require.NoError(t, err, e.name)
				return providerID(`slug = '` + slug + `'`)
			}
			super := providerID(`is_supertenant = ` + boolLit(e.driver, true))
			acme, globex := tenantRow("acme"), tenantRow("globex")
			mk := func(email string, p *model.Provider) int64 {
				t.Helper()
				pid := strconv.FormatInt(p.ID, 10)
				_, err := sqlDB.ExecContext(ctx, `INSERT INTO users (email, password_hash, role, locale, timezone, provider_id) VALUES ('`+email+`', '', 'user', 'en', 'UTC', `+pid+`)`)
				require.NoError(t, err, e.name)
				var id int64
				require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT id FROM users WHERE email = '`+email+`'`).Scan(&id), e.name)
				return id
			}
			op := mk("op@platform.test", super)
			a := mk("a@acme.test", acme)
			alice := mk("alice@acme.test", acme)
			bob := mk("bob@acme.test", acme)
			g := mk("g@globex.test", globex)
			carol := mk("carol@globex.test", globex)
			dave := mk("dave@acme.test", acme)

			bind := func(q string) string {
				if e.name == "postgres" {
					return db.DollarPlaceholders(q)
				}
				return q
			}
			// A row as the code before 00149 wrote it: no tenant column.
			legacy := func(user int64, action, targetType, targetID string) int64 {
				t.Helper()
				var uid any
				if user != 0 {
					uid = user
				}
				_, err := sqlDB.ExecContext(ctx, bind(`INSERT INTO audit_log (user_id, action, target_type, target_id) VALUES (?,?,?,?)`),
					uid, action, targetType, targetID)
				require.NoError(t, err, e.name)
				var id int64
				require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT MAX(id) FROM audit_log`).Scan(&id), e.name)
				return id
			}
			sid := func(id int64) string { return strconv.FormatInt(id, 10) }

			rows := map[string]int64{}
			rows["a"] = legacy(a, "probe.a", "node", "1")
			rows["alice_before"] = legacy(alice, "probe.alice_before", "node", "1")
			rows["bob_before"] = legacy(bob, "probe.bob_before", "node", "1")
			rows["carol_before"] = legacy(carol, "probe.carol_before", "node", "1")
			rows["dave_before"] = legacy(dave, "probe.dave_before", "node", "1")
			rows["move_alice"] = legacy(op, "user.update", "user", sid(alice))
			rows["op_edits_bob"] = legacy(op, "ai.user.update", "user", sid(bob))
			rows["g_edits_carol"] = legacy(g, "user.update", "user", sid(carol))
			rows["os_admin_dave"] = legacy(0, "auth.os_admin_granted", "user", sid(dave))
			rows["alice_after"] = legacy(alice, "probe.alice_after", "node", "1")
			rows["bob_after"] = legacy(bob, "probe.bob_after", "node", "1")
			rows["dave_after"] = legacy(dave, "probe.dave_after", "node", "1")
			rows["system"] = legacy(0, "probe.system", "", "")
			// The operator moved alice to globex (the row above), and the
			// operating system's grant homed dave in the platform's tenant.
			require.NoError(t, store.SetUserProvider(ctx, alice, globex.ID, ""), e.name)
			require.NoError(t, store.SetUserProvider(ctx, dave, super.ID, ""), e.name)

			require.NoError(t, db.Migrate(ctx, drv, sqlDB), "%s: the upgrade to 00150", e.name)

			want := map[string]*int64{
				"a":             &acme.ID,
				"alice_before":  nil, // before her move: the operator's alone
				"bob_before":    nil, // before an operator's change that was not a move: hidden too
				"carol_before":  &globex.ID,
				"dave_before":   nil,
				"move_alice":    &super.ID,
				"op_edits_bob":  &super.ID,
				"g_edits_carol": &globex.ID,
				"os_admin_dave": nil,
				"alice_after":   &globex.ID,
				"bob_after":     &acme.ID,
				"dave_after":    &super.ID,
				"system":        nil,
			}
			check := func(stage string) {
				t.Helper()
				for name, id := range rows {
					var got sql.NullInt64
					require.NoError(t, sqlDB.QueryRowContext(ctx, bind(`SELECT tenant_id FROM audit_log WHERE id = ?`), id).Scan(&got), e.name)
					if want[name] == nil {
						require.False(t, got.Valid, "%s %s: %s has no tenant, got %d", e.name, stage, name, got.Int64)
						continue
					}
					require.True(t, got.Valid, "%s %s: %s has a tenant", e.name, stage, name)
					require.Equal(t, *want[name], got.Int64, "%s %s: %s", e.name, stage, name)
				}
			}
			check("after the upgrade")

			// The helper table is gone, and the backfill run again changes
			// nothing (down to 00149 leaves the column and its values).
			_, err = sqlDB.ExecContext(ctx, `SELECT 1 FROM audit_tenant_backfill_cut`)
			require.Error(t, err, "%s: the helper table is dropped", e.name)
			goose.SetBaseFS(drv.MigrationsFS())
			require.NoError(t, goose.DownToContext(ctx, sqlDB, ".", 149), "%s: down to 00149", e.name)
			require.NoError(t, db.Migrate(ctx, drv, sqlDB), "%s: the backfill again", e.name)
			check("after the backfill ran twice")

			// What reads them: acme's page holds acme's rows and none of
			// alice's from before her move.
			page, total, err := store.ListAuditPage(ctx, db.AuditQuery{Action: "probe.", TenantID: &acme.ID, Limit: 50})
			require.NoError(t, err, e.name)
			var got []string
			for _, r := range page {
				got = append(got, r.Entry.Action)
			}
			require.Equal(t, int64(2), total, "%s: %v", e.name, got)
			require.ElementsMatch(t, []string{"probe.a", "probe.bob_after"}, got, e.name)
		})
	}
}
