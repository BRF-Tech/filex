package main

// `filex admin reset-password` (and `random-password`) signs the account out:
// whoever had the old password keeps no browser, phone or computer. A key made
// by hand keeps working.

import (
	"context"
	"encoding/json"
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

	require.NoError(t, resetPassword("me@reset.local", "A-new-Passw0rd", "", false))

	after, err := store.GetUser(ctx, me.ID)
	require.NoError(t, err)
	assert.NotEqual(t, "old", after.PasswordHash)
	mine, err := store.ListAPITokensByUser(ctx, me.ID)
	require.NoError(t, err)
	require.Len(t, mine, 1)
	assert.Equal(t, "by-hand", mine[0].Label)
	s, _ := store.GetSessionByToken(ctx, "session-1")
	assert.Nil(t, s, "the browser")
	// --end-all-access: the key made by hand and the SSH key too.
	_, err = store.CreateSSHPublicKey(ctx, &model.SSHPublicKey{UserID: me.ID, Name: "laptop", Fingerprint: "fp", PublicKey: "ssh-ed25519 x"})
	require.NoError(t, err)
	byHand := mine[0].ID
	_, err = store.CreateS3AccessKey(ctx, &model.S3AccessKey{UserID: me.ID, AccessKeyID: "AKID", SecretEnc: "sealed", Label: "rclone", APITokenID: &byHand})
	require.NoError(t, err)
	require.NoError(t, resetPassword("me@reset.local", "A-newer-Passw0rd", "", true))
	mine, err = store.ListAPITokensByUser(ctx, me.ID)
	require.NoError(t, err)
	assert.Empty(t, mine)
	ssh, err := store.ListSSHPublicKeys(ctx, me.ID)
	require.NoError(t, err)
	assert.Empty(t, ssh)
	rows, _, err := store.ListAuditFiltered(ctx, nil, "user.password_reset", nil, nil, 10, 0)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "filex admin", rows[0].Entry.Metadata["via"])
	// Newest first: the audit row names what went, as the panel's does.
	meta, err := json.Marshal(rows[0].Entry.Metadata)
	require.NoError(t, err)
	assert.Contains(t, string(meta), `"access_ended":{"keys":1,"nfs_exports":0,"s3_keys":1,"ssh_keys":1}`)
	for _, named := range []string{`"kind":"api_key","label":"by-hand"`, `"kind":"s3_key","label":"rclone"`, `"kind":"ssh_key","label":"laptop"`} {
		assert.Contains(t, string(meta), named)
	}
	assert.NotContains(t, string(meta), "sealed")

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

	require.ErrorContains(t, resetTwoFactor("me@reset.local", false), "does not use")
	require.ErrorContains(t, resetTwoFactor("nobody@reset.local", false), "no account")

	require.NoError(t, store.SetTotpPendingSecret(ctx, me.ID, "JBSWY3DPEHPK3PXP", []string{"AAAAA-BBBBB"}))
	require.NoError(t, store.ActivateTotp(ctx, me.ID))
	_, err = store.CreateSession(ctx, me.ID, "session-1", time.Now().Add(time.Hour), "", "")
	require.NoError(t, err)
	require.NoError(t, resetTwoFactor("ME@reset.local", false))

	after, err := store.GetUser(ctx, me.ID)
	require.NoError(t, err)
	assert.False(t, after.TOTPEnabled)
	assert.Empty(t, after.TOTPSecret)
	assert.Equal(t, "old", after.PasswordHash, "the password stays")
	s, _ := store.GetSessionByToken(ctx, "session-1")
	assert.Nil(t, s)
}
