package db_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
)

// TestImportsOnEveryEngine: a person's import sources, imports and their
// files (migration 00156, db.ImportSQL).
func TestImportsOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			owner, err := store.CreateUser(ctx, "im-owner@test.local", "x", model.RoleUser, "en", "UTC")
			require.NoError(t, err)
			other, err := store.CreateUser(ctx, "im-other@test.local", "x", model.RoleUser, "en", "UTC")
			require.NoError(t, err)

			in := &model.ImportSource{UserID: owner.ID, Provider: model.ProviderNextcloud, URL: "https://cloud.test", Login: "ay@x", Account: "ay"}
			src, err := store.SaveImportSource(ctx, in)
			require.NoError(t, err)
			require.NotZero(t, src.ID)
			require.Empty(t, src.Secret)
			require.NoError(t, store.SetImportSecret(ctx, src.ID, "enc:v1:sealed"))
			require.NoError(t, store.SetImportKeep(ctx, src.ID, true))
			in.Minted, in.Login = true, "ay2"
			again, err := store.SaveImportSource(ctx, in)
			require.NoError(t, err)
			require.Equal(t, src.ID, again.ID, "the same account again is the same row")
			require.Equal(t, "ay2", again.Login)
			require.True(t, again.Minted)
			require.True(t, again.Keep)
			require.Equal(t, "enc:v1:sealed", again.Secret)
			list, err := store.ListImportSources(ctx, other.ID)
			require.NoError(t, err)
			require.Empty(t, list)
			stale, err := store.StaleImportSources(ctx, time.Now().Add(-time.Hour))
			require.NoError(t, err)
			require.Empty(t, stale)
			stale, err = store.StaleImportSources(ctx, time.Now().Add(time.Hour))
			require.NoError(t, err)
			require.Len(t, stale, 1)

			// Used by a run: no longer one nobody has used.
			_, err = sqlDB.ExecContext(ctx, `UPDATE import_sources SET used_at=1000`)
			require.NoError(t, err)
			stale, err = store.StaleImportSources(ctx, time.Now().Add(-time.Hour))
			require.NoError(t, err)
			require.Len(t, stale, 1)
			require.NoError(t, store.TouchImportSource(ctx, src.ID))
			stale, err = store.StaleImportSources(ctx, time.Now().Add(-time.Hour))
			require.NoError(t, err)
			require.Empty(t, stale)

			spent, err := store.SpentImportSources(ctx)
			require.NoError(t, err)
			require.Empty(t, spent)
			require.NoError(t, store.SetImportSpent(ctx, src.ID, "enc:v1:old"))
			spent, err = store.SpentImportSources(ctx)
			require.NoError(t, err)
			require.Len(t, spent, 1)
			require.Equal(t, "enc:v1:old", spent[0].Spent)
			require.Equal(t, "enc:v1:sealed", spent[0].Secret)
			require.NoError(t, store.SetImportSpent(ctx, src.ID, ""))

			job := &model.ImportJob{UserID: owner.ID, SourceID: src.ID, SourcePath: "Fotoğraflar", StorageID: 7, DestPath: "d", TenantID: 3, Conflict: "skip"}
			j, err := store.SaveImportJob(ctx, job)
			require.NoError(t, err)
			job.Conflict = "overwrite"
			j2, err := store.SaveImportJob(ctx, job)
			require.NoError(t, err)
			require.Equal(t, j.ID, j2.ID)
			require.Equal(t, "overwrite", j2.Conflict)
			job.SourcePath = "fotoğraflar"
			j3, err := store.SaveImportJob(ctx, job)
			require.NoError(t, err)
			require.NotEqual(t, j.ID, j3.ID, "two folders that differ in case are two")

			require.NoError(t, store.StartImportRun(ctx, j.ID, 41, "pending"))
			c := model.ImportCounts{Found: 9, FoundBytes: 5 << 32, Folders: 1, Copied: 2, Unchanged: 3, Skipped: 1, Failed: 3, HereBytes: 77}
			require.NoError(t, store.SetImportCounts(ctx, j.ID, c))
			require.NoError(t, store.EndImportRun(ctx, 41, "partial", "import_login_refused"))
			got, err := store.GetImportJobByOp(ctx, 41)
			require.NoError(t, err)
			require.Equal(t, j.ID, got.ID)
			require.Equal(t, c, got.Counts)
			require.Equal(t, 1, got.Run)
			require.Equal(t, "partial", got.Status)
			require.Equal(t, "import_login_refused", got.ErrorCode)
			require.NotNil(t, got.FinishedAt)
			require.NoError(t, store.StartImportRun(ctx, j.ID, 42, "pending"))
			got, err = store.GetImportJob(ctx, j.ID)
			require.NoError(t, err)
			require.Equal(t, 2, got.Run)
			require.Equal(t, model.ImportCounts{}, got.Counts)
			require.Nil(t, got.FinishedAt)
			require.Empty(t, got.ErrorCode)
			_, err = store.GetImportJobByOp(ctx, 0)
			require.True(t, errors.Is(err, sql.ErrNoRows))

			long := strings.Repeat("çok uzun klasör adı/", 80) + "😀.txt"
			f := &model.ImportFile{ImportID: j.ID, SrcPath: long, SrcSize: 6 << 32, SrcMtime: 1557000000, SrcEtag: "e1",
				DstPath: "d/" + long, State: model.ImportFileCopying, Run: 2}
			require.NoError(t, store.SaveImportFile(ctx, f))
			require.NotZero(t, f.ID)
			f.State, f.DstSize, f.DstEtag, f.DstMtime = model.ImportFileDone, 6<<32, "e2", 1557000001
			require.NoError(t, store.SaveImportFile(ctx, f))
			gotF, err := store.GetImportFile(ctx, j.ID, long)
			require.NoError(t, err)
			require.Equal(t, f, gotF)
			_, err = store.GetImportFile(ctx, j.ID, strings.ToUpper(long))
			require.True(t, errors.Is(err, sql.ErrNoRows))

			// Whose a name at the destination is: another source entry's, in
			// whatever case; never its own.
			_, err = store.GetImportFileAt(ctx, j.ID, f.DstPath, long)
			require.True(t, errors.Is(err, sql.ErrNoRows))
			at, err := store.GetImportFileAt(ctx, j.ID, "D/"+strings.TrimPrefix(f.DstPath, "d/"), "another")
			require.NoError(t, err)
			require.Equal(t, f.ID, at.ID)

			for _, p := range []string{"b", "a", "c"} {
				require.NoError(t, store.SaveImportFile(ctx, &model.ImportFile{ImportID: j.ID, SrcPath: p, State: model.ImportFileFailed, Reason: "write", Run: 2}))
			}
			require.NoError(t, store.SaveImportFile(ctx, &model.ImportFile{ImportID: j.ID, SrcPath: "old", State: model.ImportFileFailed, Run: 1}))
			page, err := store.ListImportFiles(ctx, j.ID, 2, model.ImportFileFailed, 0, 2)
			require.NoError(t, err)
			require.Len(t, page, 2)
			page, err = store.ListImportFiles(ctx, j.ID, 2, model.ImportFileFailed, page[1].ID, 2)
			require.NoError(t, err)
			require.Len(t, page, 1, "an earlier run's failure is not this one's")

			ok, err := store.DeleteImportJob(ctx, j.ID, other.ID)
			require.NoError(t, err)
			require.False(t, ok, "another account's import is not theirs to delete")
			ok, err = store.DeleteImportJob(ctx, j.ID, owner.ID)
			require.NoError(t, err)
			require.True(t, ok)
			_, err = store.GetImportFile(ctx, j.ID, long)
			require.True(t, errors.Is(err, sql.ErrNoRows))

			// The account goes, and its connection and imports with it.
			require.NoError(t, store.DeleteUser(ctx, owner.ID))
			_, err = store.GetImportSource(ctx, src.ID)
			require.True(t, errors.Is(err, sql.ErrNoRows), "a deleted account's credential stayed")
			_, err = store.GetImportJob(ctx, j3.ID)
			require.True(t, errors.Is(err, sql.ErrNoRows))
		})
	}
}
