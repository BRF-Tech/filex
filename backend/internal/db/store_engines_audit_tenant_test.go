package db_test

// The Audit log's tenant (migration 00149, GitHub #191), on every engine: a
// row's tenant is the acting account's at the moment it is written, a row
// with no account has none, an explicit tenant wins, and a tenant's page is
// cut in the query - full pages, a total that counts the tenant's rows, and a
// row stays with the tenant it was written for.

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

func TestAuditTenantOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()

			acme, err := store.CreateProvider(ctx, &model.Provider{Slug: "acme", Name: "Acme", Enabled: true})
			require.NoError(t, err)
			globex, err := store.CreateProvider(ctx, &model.Provider{Slug: "globex", Name: "Globex", Enabled: true})
			require.NoError(t, err)
			mk := func(email string, p *model.Provider) *model.User {
				u, err := store.CreateUser(ctx, email, "", model.RoleUser, "en", "UTC")
				require.NoError(t, err)
				require.NoError(t, store.SetUserProvider(ctx, u.ID, p.ID, ""))
				return u
			}
			a, g, alice := mk("a@acme.test", acme), mk("g@globex.test", globex), mk("alice@acme.test", acme)
			write := func(u *model.User, action string) {
				t.Helper()
				row := &model.AuditEntry{Action: action, TargetType: "node", TargetID: "7", Metadata: map[string]any{"k": "v"}, IP: "203.0.113.9"}
				if u != nil {
					id := u.ID
					row.UserID = &id
				}
				require.NoError(t, store.InsertAuditEntry(ctx, row), e.name)
			}
			for i := 0; i < 3; i++ {
				write(a, fmt.Sprintf("probe.acme_%d", i))
			}
			write(alice, "probe.alice_acme")
			for i := 0; i < 4; i++ {
				write(g, fmt.Sprintf("probe.globex_%d", i))
			}
			require.NoError(t, store.SetUserProvider(ctx, alice.ID, globex.ID, ""))
			write(alice, "probe.alice_globex")
			write(nil, "probe.system")
			// A writer that knows the tenant names it.
			pinned := acme.ID
			require.NoError(t, store.InsertAuditEntry(ctx, &model.AuditEntry{Action: "probe.pinned", TenantID: &pinned}), e.name)

			page := func(tenant *int64, limit, offset int) ([]string, int64) {
				t.Helper()
				rows, total, err := store.ListAuditPage(ctx, db.AuditQuery{Action: "probe.", TenantID: tenant, Limit: limit, Offset: offset})
				require.NoError(t, err, e.name)
				var out []string
				for _, r := range rows {
					out = append(out, r.Entry.Action)
					if tenant != nil {
						require.NotNil(t, r.Entry.TenantID, "%s: %s", e.name, r.Entry.Action)
						require.Equal(t, *tenant, *r.Entry.TenantID, "%s: %s", e.name, r.Entry.Action)
					}
				}
				return out, total
			}

			got, total := page(&acme.ID, 2, 0)
			require.Equal(t, int64(5), total, e.name)
			require.Equal(t, []string{"probe.pinned", "probe.alice_acme"}, got, "%s: a full first page, newest first", e.name)
			got, _ = page(&acme.ID, 2, 4)
			require.Equal(t, []string{"probe.acme_0"}, got, e.name)

			got, total = page(&globex.ID, 50, 0)
			require.Equal(t, int64(5), total, e.name)
			require.Equal(t, []string{"probe.alice_globex", "probe.globex_3", "probe.globex_2", "probe.globex_1", "probe.globex_0"}, got,
				"%s: alice's row written in acme is acme's", e.name)

			nobody := int64(0)
			got, total = page(&nobody, 50, 0)
			require.Zero(t, total, "%s: an unresolved tenant (tenant.DenyAll) reads nothing: %v", e.name, got)

			got, total = page(nil, 50, 0)
			require.Equal(t, int64(11), total, "%s: the operator reads every row: %v", e.name, got)
			require.Contains(t, got, "probe.system")

			// The other readers carry the tenant too, and the row's fields
			// came through the new INSERT unchanged.
			rows, _, err := store.ListAuditFiltered(ctx, nil, "probe.system", nil, nil, 5, 0)
			require.NoError(t, err, e.name)
			require.Len(t, rows, 1, e.name)
			require.Nil(t, rows[0].Entry.TenantID, "%s: a row nobody signed in wrote has no tenant", e.name)
			require.Equal(t, "203.0.113.9", rows[0].Entry.IP, e.name)
			require.Equal(t, "v", rows[0].Entry.Metadata["k"], e.name)
			recent, err := store.ListAuditRecent(ctx, 50)
			require.NoError(t, err, e.name)
			for _, r := range recent {
				if r.Action == "probe.globex_0" {
					require.NotNil(t, r.TenantID, e.name)
					require.Equal(t, globex.ID, *r.TenantID, e.name)
				}
			}
		})
	}
}
