package recovery_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/recovery"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

func TestThePeriodIsOnUnlessSomebodyTurnedItOff(t *testing.T) {
	ctx := context.Background()
	_, store := testutil.NewTestDB(t)

	assert.Equal(t, 30, recovery.Days(ctx, store), "no setting is the default")
	for _, bad := range []string{"", "soon", "-3"} {
		require.NoError(t, store.UpsertSetting(ctx, recovery.SettingKey, bad))
		assert.Equal(t, 30, recovery.Days(ctx, store), "%q must not make anything deletable", bad)
	}
	for _, days := range []int{14, 0, 30} {
		require.NoError(t, recovery.Set(ctx, store, days))
		assert.Equal(t, days, recovery.Days(ctx, store))
	}
	assert.Error(t, recovery.Set(ctx, store, 7))
	assert.Equal(t, 30, recovery.Days(ctx, store), "a refused value was stored")
}

// The record is unbroken from the last time the period was switched on.
func TestSinceStartsAgainAfterItWasOff(t *testing.T) {
	ctx := context.Background()
	_, store := testutil.NewTestDB(t)

	_, ok := recovery.Since(ctx, store)
	assert.False(t, ok)
	require.NoError(t, recovery.Begin(ctx, store))
	first, ok := recovery.Since(ctx, store)
	require.True(t, ok)

	time.Sleep(3 * time.Millisecond)
	require.NoError(t, recovery.Begin(ctx, store), "a second start")
	require.NoError(t, recovery.Set(ctx, store, 14))
	same, _ := recovery.Since(ctx, store)
	assert.Equal(t, first, same, "a shorter period does not break the record")

	require.NoError(t, recovery.Set(ctx, store, 0))
	_, ok = recovery.Since(ctx, store)
	assert.False(t, ok)
	require.NoError(t, recovery.Begin(ctx, store))
	_, ok = recovery.Since(ctx, store)
	assert.False(t, ok, "a start while it is off began a record")

	require.NoError(t, recovery.Set(ctx, store, 30))
	again, ok := recovery.Since(ctx, store)
	require.True(t, ok)
	assert.True(t, again.After(first))
}
