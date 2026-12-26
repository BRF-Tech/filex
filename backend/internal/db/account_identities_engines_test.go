package db_test

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// versionBeforeAccountIdentities is the last migration before 00164.
const versionBeforeAccountIdentities = 163

// TestAccountIdentitiesOnEveryEngine: one account for an identity, one identity
// of a provider for an account, compared exactly, gone with the account.
func TestAccountIdentitiesOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			a, err := store.CreateUser(ctx, "a@example.test", "x", "user", "en", "")
			require.NoError(t, err)
			b, err := store.CreateUser(ctx, "b@example.test", "x", "user", "en", "")
			require.NoError(t, err)
			id := model.UserIdentity{UserID: a.ID, Provider: model.IdentityWindows, Subject: "S-1-5-21-1", LoginAddress: "a@local"}
			bind := func(i model.UserIdentity) bool {
				t.Helper()
				ok, err := store.BindUserIdentity(ctx, i)
				require.NoError(t, err)
				return ok
			}
			require.True(t, bind(id))
			require.True(t, bind(id), "the same again")

			got, err := store.GetUserIdentity(ctx, id.Provider, 0, id.Subject)
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, id, *got)
			for _, other := range []model.UserIdentity{
				{Provider: "windows", Subject: "s-1-5-21-1"}, {Provider: "windows", Subject: "S-1-5-21-10"},
				{Provider: "windows", TenantID: 7, Subject: "S-1-5-21-1"}, {Provider: "pam", Subject: "S-1-5-21-1"},
				{Provider: "windows", Subject: "Ś-1-5-21-1"}, {Provider: "windows", Subject: "S-1-5-21-1 "},
			} {
				got, err := store.GetUserIdentity(ctx, other.Provider, other.TenantID, other.Subject)
				require.NoError(t, err)
				assert.Nil(t, got, "%+v", other)
			}

			taken := id
			taken.UserID = b.ID
			assert.False(t, bind(taken), "one account for an identity")
			_, err = store.BindUserIdentity(ctx, model.UserIdentity{UserID: b.ID, Provider: "windows"})
			assert.Error(t, err, "no subject")

			// A bind is never written over; it is moved from what it was, once.
			// Another provider's stands beside it.
			was := id.Subject
			id.Subject, id.LoginAddress = "S-1-5-21-2", "a2@local"
			assert.False(t, bind(id), "one identity of a provider for an account")
			moved, err := store.RebindUserIdentity(ctx, id, "S-1-5-21-9")
			require.NoError(t, err)
			assert.False(t, moved, "it was not that")
			got, err = store.GetUserIdentity(ctx, "windows", 0, was)
			require.NoError(t, err)
			require.NotNil(t, got, "neither changed it")
			moved, err = store.RebindUserIdentity(ctx, id, was)
			require.NoError(t, err)
			assert.True(t, moved)
			proxy := model.UserIdentity{UserID: a.ID, Provider: "proxy-header", Subject: "id:1", LoginAddress: "a@example.test"}
			require.True(t, bind(proxy))
			rows, err := store.ListUserIdentities(ctx, a.ID)
			require.NoError(t, err)
			require.Len(t, rows, 2)
			got, err = store.GetUserIdentity(ctx, "windows", 0, "S-1-5-21-2")
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, id, *got)

			// Moving to a tenant takes the operating system's along, only it.
			require.NoError(t, store.MoveUserIdentities(ctx, a.ID, 7))
			got, err = store.GetUserIdentity(ctx, "windows", 7, "S-1-5-21-2")
			require.NoError(t, err)
			require.NotNil(t, got)
			got, err = store.GetUserIdentity(ctx, "proxy-header", 0, "id:1")
			require.NoError(t, err)
			require.NotNil(t, got)
			// Where the person has an account already, that one is theirs.
			require.True(t, bind(model.UserIdentity{UserID: b.ID, Provider: "windows", TenantID: 9, Subject: "S-1-5-21-2"}))
			require.NoError(t, store.MoveUserIdentities(ctx, a.ID, 9))
			got, err = store.GetUserIdentity(ctx, "windows", 9, "S-1-5-21-2")
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, b.ID, got.UserID)

			had, err := store.ClearUserIdentities(ctx, a.ID)
			require.NoError(t, err)
			assert.True(t, had)
			had, err = store.ClearUserIdentities(ctx, a.ID)
			require.NoError(t, err)
			assert.False(t, had)
			require.NoError(t, store.DeleteUser(ctx, b.ID))
			got, err = store.GetUserIdentity(ctx, "windows", 9, "S-1-5-21-2")
			require.NoError(t, err)
			assert.Nil(t, got, "gone with the account")
		})
	}
}

// TestOneBindOfTwoAtOnceOnEveryEngine: two people of a provider who sign in to
// one account at the same moment do not both get it, and neither writes over
// the other.
func TestOneBindOfTwoAtOnceOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			for round := 0; round < 10; round++ {
				u, err := store.CreateUser(ctx, fmt.Sprintf("u%d@example.test", round), "", "user", "en", "")
				require.NoError(t, err)
				const people = 6
				var wg sync.WaitGroup
				start := make(chan struct{})
				ok, errs := make([]bool, people), make([]error, people)
				for i := range people {
					wg.Add(1)
					go func() {
						defer wg.Done()
						<-start
						ok[i], errs[i] = store.BindUserIdentity(ctx, model.UserIdentity{
							UserID: u.ID, Provider: "windows", Subject: fmt.Sprintf("S-%d-%d", round, i), LoginAddress: u.Email})
					}()
				}
				close(start)
				wg.Wait()
				rows, err := store.ListUserIdentities(ctx, u.ID)
				require.NoError(t, err)
				require.Len(t, rows, 1)
				for i := range people {
					require.NoError(t, errs[i])
					assert.Equal(t, rows[0].Subject == fmt.Sprintf("S-%d-%d", round, i), ok[i], "told what is true")
				}
			}
		})
	}
}

// TestAnAccountIsNotFoundByAnotherAddressOnEveryEngine: an engine whose
// collation reads past accents (MySQL) does not make two addresses one.
func TestAnAccountIsNotFoundByAnotherAddressOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			p, err := store.CreateProvider(ctx, &model.Provider{Slug: "acme", Name: "acme", AuthType: "local", Enabled: true})
			require.NoError(t, err)
			alice, err := store.CreateUser(ctx, "alice@example.test", "x", "user", "en", "")
			require.NoError(t, err)
			require.NoError(t, store.SetUserProvider(ctx, alice.ID, p.ID, ""))
			in := db.UserTenant{ProviderID: p.ID}
			for address, want := range map[string]bool{
				"alice@example.test": true, "álice@example.test": false, "alicé@example.test": false, "alice@éxample.test": false,
			} {
				u, err := store.GetUserByEmail(ctx, address)
				if want {
					require.NoError(t, err)
					assert.Equal(t, alice.ID, u.ID)
				} else {
					assert.ErrorIs(t, err, sql.ErrNoRows, address)
					assert.Nil(t, u, address)
				}
				u, err = store.GetUserInTenantByEmail(ctx, in, address)
				require.NoError(t, err)
				assert.Equal(t, want, u != nil, address)
				u, err = store.GetUserByProviderEmail(ctx, p.ID, address)
				require.NoError(t, err)
				assert.Equal(t, want, u != nil, address)
				require.NoError(t, store.SetUserEmailUnconfirmed(ctx, alice.ID))
				ok, err := store.ConfirmUserEmail(ctx, alice.ID, address)
				require.NoError(t, err)
				assert.Equal(t, want, ok, address)
				u, err = store.GetUser(ctx, alice.ID)
				require.NoError(t, err)
				assert.Equal(t, !want, u.EmailUnconfirmed, address)
			}

			// An SSO subject is exact too, to the last space.
			require.NoError(t, store.SetUserOIDCIdentity(ctx, alice.ID, "https://idp.example", "sub"))
			for _, subject := range []string{"SUB", "süb", "sub "} {
				u, err := store.GetUserByOIDCIdentity(ctx, in, "https://idp.example", subject)
				require.NoError(t, err)
				assert.Nil(t, u, "%q", subject)
			}
			u, err := store.GetUserByOIDCIdentity(ctx, in, "https://idp.example", "sub")
			require.NoError(t, err)
			assert.NotNil(t, u)
		})
	}
}

// TestEmailChangesOnEveryEngine: an address is written only for the request
// that stands, and the unique index decides between two.
func TestEmailChangesOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			a, err := store.CreateUser(ctx, "a@example.test", "x", "user", "en", "")
			require.NoError(t, err)
			b, err := store.CreateUser(ctx, "b@example.test", "x", "user", "en", "")
			require.NoError(t, err)
			now := time.Now().UTC().Truncate(time.Second)
			exp := now.Add(time.Hour)
			ask := func(id int64, email, nonce string) model.EmailChange {
				t.Helper()
				c := model.EmailChange{UserID: id, Email: email, Nonce: nonce, Mailed: true, CreatedAt: now, ExpiresAt: &exp}
				require.NoError(t, store.PutEmailChange(ctx, c))
				return c
			}
			address := func(id int64) string {
				t.Helper()
				u, err := store.GetUser(ctx, id)
				require.NoError(t, err)
				return u.Email
			}

			first := ask(a.ID, "one@example.test", "n1")
			got, err := store.GetEmailChange(ctx, a.ID)
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, first, *got)
			second := ask(a.ID, "two@example.test", "n2")
			all, err := store.ListEmailChanges(ctx)
			require.NoError(t, err)
			assert.Len(t, all, 1, "one request for an account")

			ok, err := store.ApplyEmailChange(ctx, first)
			require.NoError(t, err)
			assert.False(t, ok, "a replaced request")
			assert.Equal(t, "a@example.test", address(a.ID))

			ask(b.ID, "two@example.test", "n3")
			require.NoError(t, store.SetUserEmailUnconfirmed(ctx, a.ID))
			ok, err = store.ApplyEmailChange(ctx, second)
			require.NoError(t, err)
			assert.True(t, ok)
			u, err := store.GetUser(ctx, a.ID)
			require.NoError(t, err)
			assert.Equal(t, "two@example.test", u.Email)
			assert.False(t, u.EmailUnconfirmed)
			ok, err = store.ApplyEmailChange(ctx, second)
			require.NoError(t, err)
			assert.False(t, ok, "once")
			_, err = store.ApplyEmailChange(ctx, model.EmailChange{UserID: b.ID, Email: "two@example.test", Nonce: "n3"})
			assert.Error(t, err, "the address is taken by now")
			assert.Equal(t, "b@example.test", address(b.ID))

			// The address an account has, confirmed: no row need change.
			own := ask(a.ID, "two@example.test", "n4")
			ok, err = store.ApplyEmailChange(ctx, own)
			require.NoError(t, err)
			assert.True(t, ok)

			for name, end := range map[string]func() error{
				"an address written": func() error { return store.UpdateUserEmail(ctx, a.ID, "three@example.test") },
				"a password":         func() error { return store.UpdateUserPassword(ctx, a.ID, "y") },
				"switched off":       func() error { return store.SetUserEnabled(ctx, a.ID, false) },
				"taken back":         func() error { return store.DropEmailChange(ctx, a.ID) },
			} {
				ask(a.ID, "later@example.test", "n5")
				require.NoError(t, end(), name)
				got, err := store.GetEmailChange(ctx, a.ID)
				require.NoError(t, err)
				assert.Nil(t, got, name)
			}

			// Whose an address is, in any spelling.
			require.NoError(t, store.UpdateUserEmail(ctx, b.ID, "B.Upper@Example.test"))
			for _, typed := range []string{"b.upper@example.test", " B.UPPER@example.TEST ", "ｂ.upper@example.test"} {
				holder, err := store.AddressHolder(ctx, typed)
				require.NoError(t, err)
				assert.Equal(t, b.ID, holder, "%q", typed)
			}
			holder, err := store.AddressHolder(ctx, "nobody@example.test")
			require.NoError(t, err)
			assert.Zero(t, holder)

			ask(b.ID, "gone@example.test", "n6")
			require.NoError(t, store.DeleteUser(ctx, b.ID))
			got, err = store.GetEmailChange(ctx, b.ID)
			require.NoError(t, err)
			assert.Nil(t, got, "gone with the account")
		})
	}
}

// TestAccountIdentitiesMigration: down takes the tables away and nothing else,
// and up again works on a database with accounts.
func TestAccountIdentitiesMigration(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			u, err := store.CreateUser(ctx, "a@example.test", "x", "user", "en", "")
			require.NoError(t, err)
			id := model.UserIdentity{UserID: u.ID, Provider: "pam", Subject: "uid:1001:a", LoginAddress: "a@local"}
			ok, err := store.BindUserIdentity(ctx, id)
			require.NoError(t, err)
			require.True(t, ok)

			goose.SetBaseFS(drv.MigrationsFS())
			defer goose.SetBaseFS(nil)
			require.NoError(t, goose.SetDialect(drv.Dialect()))
			require.NoError(t, goose.DownToContext(ctx, sqlDB, ".", versionBeforeAccountIdentities))
			for _, table := range []string{"user_identities", "email_changes"} {
				var n int
				assert.Error(t, sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n), table)
			}
			require.NoError(t, db.Migrate(ctx, drv, sqlDB))
			rows, err := store.ListUserIdentities(ctx, u.ID)
			require.NoError(t, err)
			assert.Empty(t, rows)
			ok, err = store.BindUserIdentity(ctx, id)
			require.NoError(t, err)
			require.True(t, ok)
			after, err := store.GetUserByEmail(ctx, "a@example.test")
			require.NoError(t, err)
			assert.Equal(t, u.ID, after.ID)
		})
	}
}
