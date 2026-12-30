package sftpsrv_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/history"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/recovery"
	"github.com/brf-tech/filex/backend/internal/sftpsrv"
)

// What comes over SFTP into a folder a rule watches is in the journal the
// rules read (internal/rules), the protection period being off.
func TestAnUploadOverSFTPIsAnArrivalForARule(t *testing.T) {
	ctx := context.Background()
	var store db.Store
	hz := newHarnessCfg(t, func(c *sftpsrv.Config) { store = history.New(c.Store); c.Store = store })
	require.NoError(t, store.UpsertSetting(ctx, recovery.SettingKey, "0"))
	u := hz.user(t, "carol@example.test")
	st := hz.storage(t, "main")
	cl := hz.mustDial(t, "carol@example.test", testPassword)
	require.NoError(t, putFile(cl, "/main/before.txt", "x"))
	_, err := store.CreateFileRule(ctx, &model.FileRule{OwnerID: u.ID, Enabled: true, Trigger: model.RuleArrive, StorageID: st.ID, ConditionsJSON: "{}", ActionsJSON: "[]", ScheduleJSON: "{}"})
	require.NoError(t, err)
	require.NoError(t, putFile(cl, "/main/a.txt", "x"))
	lines, err := store.ListFileChanges(ctx, st.ID, 0, 0, 10)
	require.NoError(t, err)
	require.Len(t, lines, 1)
	require.Equal(t, model.ChangeCreate, lines[0].Kind)
	require.Equal(t, "/a.txt", lines[0].Path)
}
