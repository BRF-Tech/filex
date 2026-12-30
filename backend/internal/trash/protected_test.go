package trash_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/recovery"
	"github.com/brf-tech/filex/backend/internal/trash"
)

const oneDay = 24 * time.Hour

// Until the protection period is over nothing in the trash goes, whoever asks
// for the whole of it (GitHub #213).
func TestEmptyLeavesWhatThePeriodHolds(t *testing.T) {
	ctx := context.Background()
	conn, store, sid := sweepFixture(t)
	require.NoError(t, recovery.Set(context.Background(), store, 30))
	young := trashedAgo(t, conn, store, sid, "young.txt", 29*oneDay)
	trashedAgo(t, conn, store, sid, "old.txt", 31*oneDay)
	svc := trash.New(store, nil, nil)
	job := trash.EmptyJob{Before: time.Now().Add(time.Minute), StorageID: sid}

	n, _, err := svc.Tally(ctx, job)
	require.NoError(t, err)
	assert.Equal(t, 1, n, "the dry run promises more than the run deletes")
	held, err := svc.Protected(ctx, job)
	require.NoError(t, err)
	assert.Equal(t, 1, held)

	res, err := svc.RunEmpty(ctx, job, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Deleted)
	require.Equal(t, 1, trashedCount(t, conn, sid))
	_, err = store.GetNode(ctx, young)
	require.NoError(t, err)

	job.Override = true
	held, err = svc.Protected(ctx, job)
	require.NoError(t, err)
	assert.Zero(t, held)
	res, err = svc.RunEmpty(ctx, job, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, res.Deleted)
	assert.Zero(t, trashedCount(t, conn, sid))
}

// A shorter retention of the trash waits for the period; a longer one stays.
func TestNightlyPurgeWaitsForThePeriod(t *testing.T) {
	ctx := context.Background()
	conn, store, sid := sweepFixture(t)
	require.NoError(t, recovery.Set(context.Background(), store, 30))
	trashedAgo(t, conn, store, sid, "a.txt", 10*oneDay)
	trashedAgo(t, conn, store, sid, "b.txt", 20*oneDay)
	svc := trash.New(store, nil, nil)
	require.NoError(t, store.UpsertSetting(ctx, trash.SettingKey, "7"))

	assert.Equal(t, 30, svc.KeepDays(ctx))
	_, err := svc.PurgeExpired(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, trashedCount(t, conn, sid))

	require.NoError(t, recovery.Set(ctx, store, 14))
	assert.Equal(t, 14, svc.KeepDays(ctx))
	_, err = svc.PurgeExpired(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, trashedCount(t, conn, sid))

	require.NoError(t, recovery.Set(ctx, store, 0))
	assert.Equal(t, 7, svc.KeepDays(ctx))
	require.NoError(t, store.UpsertSetting(ctx, trash.SettingKey, "90"))
	require.NoError(t, recovery.Set(ctx, store, 30))
	assert.Equal(t, 90, svc.KeepDays(ctx))
}
