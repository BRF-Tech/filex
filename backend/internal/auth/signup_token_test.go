package auth

// The link a sign-up mails (task #400): it confirms one account's address,
// for 7 days, once, and only while the account is waiting for it.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

func TestSignupToken_OneAccountSevenDaysOnce(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	u, err := store.CreateUser(ctx, "new@example.com", "x", model.RoleUser, "en", model.TimezoneUnset)
	require.NoError(t, err)
	require.NoError(t, store.SetUserDisabledReason(ctx, u.ID, model.DisabledEmailUnconfirmed))

	token, err := SignupToken(ctx, store, u, now)
	require.NoError(t, err)
	raw, err := store.GetSetting(ctx, SignupSecretKey)
	require.NoError(t, err)
	assert.Len(t, raw, 64, "a 32-byte key made on first use")

	got, err := CheckSignupToken(ctx, store, token, now.Add(SignupTokenTTL-time.Minute))
	require.NoError(t, err)
	assert.Equal(t, u.ID, got.ID)

	_, err = CheckSignupToken(ctx, store, token, now.Add(SignupTokenTTL+time.Second))
	assert.True(t, errors.Is(err, ErrSignupToken), "expired after 7 days")

	parts := strings.Split(token, ".")
	longer := parts[0] + "." + parts[1] + "9." + parts[2]
	_, err = CheckSignupToken(ctx, store, longer, now)
	assert.ErrorIs(t, err, ErrSignupToken, "the expiry is signed: it cannot be pushed out")
	for _, bad := range []string{"", "1.2", "x.y.z", "0.99999999999.abc", parts[0] + "." + parts[1] + ".AAAA"} {
		_, err = CheckSignupToken(ctx, store, bad, now)
		assert.ErrorIs(t, err, ErrSignupToken, bad)
	}

	again, err := SignupToken(ctx, store, u, now)
	require.NoError(t, err)
	assert.Equal(t, token, again, "the key is kept, not made again")

	require.NoError(t, store.SetUserEnabled(ctx, u.ID, true))
	_, err = CheckSignupToken(ctx, store, token, now)
	assert.ErrorIs(t, err, ErrSignupToken, "spent: the account is no longer waiting for it")
}
