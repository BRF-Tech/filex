package db_test

// The "tell me when it is downloaded" state of a link (migration 00157), on
// every engine: a link asks for it or does not, the one notice is taken once,
// both listings carry the choice, and Down drops the column.

import (
	"context"
	"sync"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// versionBeforeShareNotice is the last migration before 00157.
const versionBeforeShareNotice = 156

func TestShareDownloadNoticeOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			nodeID := seedLegacyNode(t, sqlDB, e, seedLegacyStorage(t, sqlDB, e, "main"), "/a.txt", model.NodeTypeFile)

			asked, err := store.CreateShare(ctx, &model.Share{NodeID: nodeID, Token: "0123456789abcdef0123456789abcde1", DownloadNotice: model.DownloadNoticeWaiting})
			require.NoError(t, err)
			require.True(t, asked.NotifyDownload)
			plain, err := store.CreateShare(ctx, &model.Share{NodeID: nodeID, Token: "0123456789abcdef0123456789abcde2"})
			require.NoError(t, err)
			require.False(t, plain.NotifyDownload)

			ok, err := store.ClaimShareDownloadNotice(ctx, plain.ID)
			require.NoError(t, err)
			require.False(t, ok, "%s: a link nobody asked it of owes no notice", e.name)

			var wg sync.WaitGroup
			var mu sync.Mutex
			got := 0
			for i := 0; i < 6; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					ok, err := store.ClaimShareDownloadNotice(ctx, asked.ID)
					mu.Lock()
					defer mu.Unlock()
					if err == nil && ok {
						got++
					}
				}()
			}
			wg.Wait()
			require.Equal(t, 1, got, "%s: one download gets the notice", e.name)

			cur, err := store.GetShareByID(ctx, asked.ID)
			require.NoError(t, err)
			require.Equal(t, model.DownloadNoticeTold, cur.DownloadNotice)
			require.True(t, cur.NotifyDownload, "told is still a link that was asked")

			rows, _, err := store.ListAllShares(ctx, nil, false, 10, 0)
			require.NoError(t, err)
			choice := map[int64]bool{}
			for _, r := range rows {
				choice[r.Share.ID] = r.Share.NotifyDownload
			}
			require.Equal(t, map[int64]bool{asked.ID: true, plain.ID: false}, choice, "%s: the listing", e.name)

			goose.SetBaseFS(drv.MigrationsFS())
			defer goose.SetBaseFS(nil)
			require.NoError(t, goose.SetDialect(drv.Dialect()))
			require.NoError(t, goose.DownToContext(ctx, sqlDB, ".", versionBeforeShareNotice), "%s: down", e.name)
			_, err = sqlDB.ExecContext(ctx, `SELECT download_notice FROM shares`)
			require.Error(t, err, "%s: down drops the column", e.name)
			require.NoError(t, db.Migrate(ctx, drv, sqlDB), "%s: up again", e.name)
			cur, err = store.GetShareByID(ctx, asked.ID)
			require.NoError(t, err)
			require.False(t, cur.NotifyDownload, "%s: a link from before the column was not asked", e.name)
		})
	}
}
