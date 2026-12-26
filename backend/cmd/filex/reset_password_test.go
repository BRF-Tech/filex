package main

// `filex admin reset-password` (and `random-password`) signs the account out:
// whoever had the old password keeps no browser, phone or computer. A key made
// by hand keeps working.

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

func TestResetPassword_SignsTheAccountOut(t *testing.T) {
	dir := t.TempDir()
	dsn := filepath.Join(dir, "filex.db")
	t.Setenv("FILEX_DATA_DIR", dir)
	t.Setenv("FILEX_DB_DRIVER", "sqlite")
	t.Setenv("FILEX_DB_DSN", dsn)

	ctx := context.Background()
	drv, err := db.Get("sqlite")
	require.NoError(t, err)
	conn, err := drv.Open(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, db.Migrate(ctx, drv, conn))
	store := drv.NewStore(conn)

	key := func(uid int64, label, source string) {
		t.Helper()
		_, err := store.CreateAPIToken(ctx, &model.APIToken{UserID: uid, Label: label, TokenHash: "h-" + label, Scopes: "read", Source: source})
		require.NoError(t, err)
	}
	me, err := store.CreateUser(ctx, "me@reset.local", "old", model.RoleAdmin, "en", "UTC")
	require.NoError(t, err)
	other, err := store.CreateUser(ctx, "other@reset.local", "old", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	key(me.ID, "phone", model.TokenSourceDesktop)
	key(me.ID, "by-hand", "")
	key(other.ID, "their-phone", model.TokenSourceDesktop)
	_, err = store.CreateSession(ctx, me.ID, "session-1", time.Now().Add(time.Hour), "", "")
	require.NoError(t, err)

	require.NoError(t, resetPassword("me@reset.local", "A-new-Passw0rd", ""))

	after, err := store.GetUser(ctx, me.ID)
	require.NoError(t, err)
	assert.NotEqual(t, "old", after.PasswordHash)
	mine, err := store.ListAPITokensByUser(ctx, me.ID)
	require.NoError(t, err)
	require.Len(t, mine, 1)
	assert.Equal(t, "by-hand", mine[0].Label)
	s, _ := store.GetSessionByToken(ctx, "session-1")
	assert.Nil(t, s, "the browser")
	theirs, err := store.ListAPITokensByUser(ctx, other.ID)
	require.NoError(t, err)
	assert.Len(t, theirs, 1)
}

// `filex admin reset-2fa`: the way back in for an only administrator without
// their authenticator.
func TestResetTwoFactor_TurnsItOffAndSignsTheAccountOut(t *testing.T) {
	dir := t.TempDir()
	dsn := filepath.Join(dir, "filex.db")
	t.Setenv("FILEX_DATA_DIR", dir)
	t.Setenv("FILEX_DB_DRIVER", "sqlite")
	t.Setenv("FILEX_DB_DSN", dsn)
	ctx := context.Background()
	drv, err := db.Get("sqlite")
	require.NoError(t, err)
	conn, err := drv.Open(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, db.Migrate(ctx, drv, conn))
	store := drv.NewStore(conn)
	me, err := store.CreateUser(ctx, "me@reset.local", "old", model.RoleAdmin, "en", "UTC")
	require.NoError(t, err)

	require.ErrorContains(t, resetTwoFactor("me@reset.local"), "does not use")
	require.ErrorContains(t, resetTwoFactor("nobody@reset.local"), "no account")

	require.NoError(t, store.SetTotpPendingSecret(ctx, me.ID, "JBSWY3DPEHPK3PXP", []string{"AAAAA-BBBBB"}))
	require.NoError(t, store.ActivateTotp(ctx, me.ID))
	_, err = store.CreateSession(ctx, me.ID, "session-1", time.Now().Add(time.Hour), "", "")
	require.NoError(t, err)
	require.NoError(t, resetTwoFactor("ME@reset.local"))

	after, err := store.GetUser(ctx, me.ID)
	require.NoError(t, err)
	assert.False(t, after.TOTPEnabled)
	assert.Empty(t, after.TOTPSecret)
	assert.Equal(t, "old", after.PasswordHash, "the password stays")
	s, _ := store.GetSessionByToken(ctx, "session-1")
	assert.Nil(t, s)
}
