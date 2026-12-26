package db_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/brf-tech/filex/backend/internal/model"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// versionBeforeEmailUnconfirmed is the last migration before 00163 (whose word
// an account's address is).
const versionBeforeEmailUnconfirmed = 162

// TestEmailUnconfirmedOnEveryEngine: who wrote an address decides whether the
// account is marked, in the statement that writes it, and a confirmation is of
// one address.
func TestEmailUnconfirmedOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			u, err := store.CreateUser(ctx, "a@example.test", "x", "user", "en", "")
			require.NoError(t, err)
			other, err := store.CreateUser(ctx, "b@example.test", "x", "user", "en", "")
			require.NoError(t, err)
			marked := func() bool {
				t.Helper()
				got, err := store.GetUser(ctx, u.ID)
				require.NoError(t, err)
				return got.EmailUnconfirmed
			}
			assert.False(t, u.EmailUnconfirmed, "an account somebody made")

			dbtest.OwnAddress(t, store, u.ID, "own@example.test")
			assert.True(t, marked())
			assert.Error(t, store.UpdateUserEmail(ctx, u.ID, "b@example.test"), "another account's address")
			byAddress, err := store.GetUserByEmail(ctx, "own@example.test")
			require.NoError(t, err)
			assert.True(t, byAddress.EmailUnconfirmed, "every read of the account says it")

			for _, address := range []string{"a@example.test", ""} {
				ok, err := store.ConfirmUserEmail(ctx, u.ID, address)
				require.NoError(t, err)
				assert.False(t, ok, "%q is not its address", address)
			}
			assert.True(t, marked())
			for i := 0; i < 2; i++ {
				ok, err := store.ConfirmUserEmail(ctx, u.ID, "own@example.test")
				require.NoError(t, err)
				assert.True(t, ok, "a second time too")
			}
			assert.False(t, marked())

			require.NoError(t, store.SetUserEmailUnconfirmed(ctx, u.ID))
			assert.True(t, marked())
			require.NoError(t, store.UpdateUserEmail(ctx, u.ID, "written@example.test"))
			assert.False(t, marked(), "an address somebody vouches for")
			b, err := store.GetUser(ctx, other.ID)
			require.NoError(t, err)
			assert.False(t, b.EmailUnconfirmed, "only that account")

			_, err = sqlDB.ExecContext(ctx, `INSERT INTO audit_log (user_id, action) SELECT id, 'profile.update' FROM users`)
			require.NoError(t, err)
			_, err = sqlDB.ExecContext(ctx, `INSERT INTO audit_log (user_id, action) SELECT id, 'profile.update' FROM users`)
			require.NoError(t, err)
			_, err = sqlDB.ExecContext(ctx, `INSERT INTO audit_log (user_id, action) VALUES (NULL, 'profile.update')`)
			require.NoError(t, err)
			first, err := store.FirstAuditRows(ctx, "profile.update")
			require.NoError(t, err)
			require.Len(t, first, 2, "nobody's row is nobody's")
			for _, id := range []int64{u.ID, other.ID} {
				var want int64
				require.NoError(t, sqlDB.QueryRowContext(ctx, fmt.Sprintf(`SELECT MIN(id) FROM audit_log WHERE action='profile.update' AND user_id=%d`, id)).Scan(&want))
				assert.Equal(t, want, first[id])
			}
		})
	}
}

// TestEmailUnconfirmedMigration: up on a database with accounts leaves the mark
// the first start reads, on an empty one it does not, and down takes both away.
func TestEmailUnconfirmedMigration(t *testing.T) {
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
			require.NoError(t, db.Migrate(ctx, drv, sqlDB))
			marks := func() (n int) {
				t.Helper()
				require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM settings WHERE setting_key = 'auth.email_confirmed.upgrade'`).Scan(&n))
				return n
			}
			assert.Zero(t, marks(), "a fresh install has nothing to look for")

			goose.SetBaseFS(drv.MigrationsFS())
			defer goose.SetBaseFS(nil)
			require.NoError(t, goose.SetDialect(drv.Dialect()))
			down := func() { require.NoError(t, goose.DownToContext(ctx, sqlDB, ".", versionBeforeEmailUnconfirmed)) }
			down()
			_, err = sqlDB.ExecContext(ctx, `INSERT INTO users (email, password_hash) VALUES ('a@example.test', 'x')`)
			require.NoError(t, err)
			require.NoError(t, db.Migrate(ctx, drv, sqlDB))
			assert.Equal(t, 1, marks())
			u, err := drv.NewStore(sqlDB).GetUserByEmail(ctx, "a@example.test")
			require.NoError(t, err)
			assert.False(t, u.EmailUnconfirmed, "the migration itself marks nobody")

			goose.SetBaseFS(drv.MigrationsFS())
			require.NoError(t, goose.SetDialect(drv.Dialect()))
			down()
			assert.Zero(t, marks())
			require.NoError(t, db.Migrate(ctx, drv, sqlDB))
			assert.Equal(t, 1, marks(), "up again")
		})
	}
}

// The check every lookup by address ends with, whatever the engine returned.
func TestAtAddress(t *testing.T) {
	alice := &model.User{ID: 1, Email: "alice@example.test"}
	for address, want := range map[string]bool{
		"alice@example.test": true, " Alice@Example.test ": true, "ａlice@example.test": true,
		"álice@example.test": false, "alice@example.tést": false, "bob@example.test": false, "": false,
	} {
		u, err := db.AtAddress(address)(alice, nil)
		if want {
			require.NoError(t, err, address)
			assert.Same(t, alice, u)
		} else {
			assert.ErrorIs(t, err, sql.ErrNoRows, address)
			assert.Nil(t, u, address)
		}
	}
	u, err := db.AtAddress("alice@example.test")(nil, nil)
	assert.NoError(t, err)
	assert.Nil(t, u)
	_, err = db.AtAddress("alice@example.test")(nil, sql.ErrConnDone)
	assert.ErrorIs(t, err, sql.ErrConnDone)
}
