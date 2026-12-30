package s3api_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/history"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/recovery"
	"github.com/brf-tech/filex/backend/internal/s3api"
)

// What comes over S3 into a folder a rule watches is in the journal the rules
// read (internal/rules), the protection period being off.
func TestAPutOverS3IsAnArrivalForARule(t *testing.T) {
	ctx := context.Background()
	var store db.Store
	hz := newHarnessCfg(t, false, func(c *s3api.Config) { store = history.New(c.Store); c.Store = store })
	require.NoError(t, store.UpsertSetting(ctx, recovery.SettingKey, "0"))
	u := hz.user(t, "carol@example.test", model.RoleUser)
	st := hz.storage(t, "main")
	key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
	require.Equal(t, http.StatusOK, hz.put(t, key, "https://s3.filex.test/main/before.txt", []byte("x")).Code)
	_, err := store.CreateFileRule(ctx, &model.FileRule{OwnerID: u.ID, Enabled: true, Trigger: model.RuleArrive, StorageID: st.ID, ConditionsJSON: "{}", ActionsJSON: "[]", ScheduleJSON: "{}"})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, hz.put(t, key, "https://s3.filex.test/main/a.txt", []byte("x")).Code)
	lines, err := store.ListFileChanges(ctx, st.ID, 0, 0, 10)
	require.NoError(t, err)
	require.Len(t, lines, 1)
	require.Equal(t, model.ChangeCreate, lines[0].Kind)
	require.Equal(t, "/a.txt", lines[0].Path)
}
