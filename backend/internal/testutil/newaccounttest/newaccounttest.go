// Package newaccounttest is the fixture of the New accounts setting (task
// #400, auth.StartNewAccount): every path that opens an account by itself -
// each sign-in provider's first sign-in, the sign-up - is held to it with the
// same three lines, and so is every path that must NOT give it (an account an
// administrator makes, an invitation). The storage quota is the one part an
// administrator's account starts with too (GitHub #152): AssertNotGiven does
// not look at it.
package newaccounttest

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// Folder and Level are the access the fixture's setting gives; HomeParent the
// folder under which each new account gets a folder of its own; Quota the
// storage quota every new account starts with (GitHub #152).
const (
	Folder     = "Team/Shared"
	Level      = model.GrantEditor
	HomeParent = "People"
	Quota      = int64(3_000_000_000)
)

// Fixture is a New accounts setting with one group, one folder of a storage
// whose per-item access control is on, and an own folder under HomeParent of
// the same storage.
type Fixture struct {
	Group   *model.Group
	Storage *model.Storage
	// Made counts the folders the fixture's maker was asked for.
	Made *atomic.Int64
}

// Arrange makes the group and the storage and saves the setting.
func Arrange(t testing.TB, store db.Store) Fixture {
	t.Helper()
	ctx := context.Background()
	g, err := store.CreateGroup(ctx, &model.Group{Name: "Newcomers"})
	require.NoError(t, err)
	st, err := store.CreateStorage(ctx, &model.Storage{
		Name: "Team", Driver: "local", MountPath: "/team",
		ConfigJSON: json.RawMessage(`{"root":"/tmp/team"}`), SyncMode: model.SyncModePoll,
		SyncIntervalS: 900, Enabled: true, RBACEnabled: true,
	})
	require.NoError(t, err)
	sa, bad := auth.CleanStartingAccess(ctx, store, auth.StartingAccess{
		Quota: Quota,
		NewAccountAccess: auth.NewAccountAccess{
			Groups: []int64{g.ID},
			Access: []auth.NewAccountGrant{{StorageID: st.ID, Path: Folder, Level: Level}},
			Folder: &auth.NewAccountFolder{StorageID: st.ID, Parent: HomeParent},
		},
	})
	require.Nil(t, bad)
	require.NoError(t, auth.WriteStartingAccess(ctx, store, sa))
	made := &atomic.Int64{}
	t.Cleanup(auth.RegisterHomeFolderMaker(store, dbtest.CatalogueFolderMaker(store, made)))
	return Fixture{Group: g, Storage: st, Made: made}
}

// HomeFolderPath is where an account's own folder is: HomeParent/<its uid>.
func HomeFolderPath(t testing.TB, store db.Store, userID int64) string {
	t.Helper()
	uid, err := store.EnsureUserUID(context.Background(), userID)
	require.NoError(t, err)
	return HomeParent + "/" + uid
}

// AssertGiven checks that the account was given the setting: in the group
// (by hand, so a directory's sync never takes it out), the folder at the
// level, and a folder of its own as Owner.
func (f Fixture) AssertGiven(t testing.TB, store db.Store, userID int64) {
	t.Helper()
	ctx := context.Background()
	byPath := f.assertSettingGiven(t, store, userID)
	require.Len(t, byPath, 2, "a new account is given the setting's folder and a folder of its own")

	// Its own folder: named after its uid, linked by the folder's node id,
	// held as Owner, and no longer owed.
	home := HomeFolderPath(t, store, userID)
	own := byPath[home]
	require.NotNil(t, own, "a grant on %s", home)
	assert.Equal(t, model.GrantOwner, own.Level)
	assert.True(t, own.IsDir)
	n := auth.HomeFolderOf(ctx, store, userID)
	require.NotNil(t, n, "the account is linked to its own folder")
	assert.Equal(t, "/"+home, n.Path)
	due, err := store.UserHomeFolderDue(ctx, userID)
	require.NoError(t, err)
	assert.False(t, due, "made: no longer owed")
}

// AssertOwed checks an account opened switched off (a sign-up waiting for
// approval or a confirmed address): given the setting's group and folder, and
// owed its own folder, which its first sign-in makes.
func (f Fixture) AssertOwed(t testing.TB, store db.Store, userID int64) {
	t.Helper()
	byPath := f.assertSettingGiven(t, store, userID)
	assert.Len(t, byPath, 1, "no folder of its own yet")
	assert.Nil(t, auth.HomeFolderOf(context.Background(), store, userID))
	due, err := store.UserHomeFolderDue(context.Background(), userID)
	require.NoError(t, err)
	assert.True(t, due, "owed")
}

// assertSettingGiven checks the group, the setting's folder and the storage
// quota, and answers the account's grants on the storage by path.
func (f Fixture) assertSettingGiven(t testing.TB, store db.Store, userID int64) map[string]*model.FileGrant {
	t.Helper()
	ctx := context.Background()
	_, limit, err := store.GetUserUsage(ctx, userID)
	require.NoError(t, err)
	assert.Equal(t, Quota, limit, "a new account starts with the setting's storage quota")
	ms, err := store.ListGroupMembers(ctx, f.Group.ID)
	require.NoError(t, err)
	var in bool
	for _, m := range ms {
		if m.UserID == userID {
			in = true
			assert.Equal(t, model.GroupSourceManual, m.Source, "joined by the setting, not by a link")
		}
	}
	assert.True(t, in, "a new account joins the setting's group")
	gs, err := store.ListFileGrantsByStorageUser(ctx, f.Storage.ID, userID)
	require.NoError(t, err)
	byPath := map[string]*model.FileGrant{}
	for _, g := range gs {
		byPath[g.PathPrefix] = g
	}
	require.NotNil(t, byPath[Folder], "the setting's folder")
	assert.Equal(t, Level, byPath[Folder].Level)
	assert.True(t, byPath[Folder].IsDir)
	return byPath
}

// AssertNotGiven checks that the account was given nothing of the setting.
func (f Fixture) AssertNotGiven(t testing.TB, store db.Store, userID int64) {
	t.Helper()
	ctx := context.Background()
	ms, err := store.ListGroupMembers(ctx, f.Group.ID)
	require.NoError(t, err)
	for _, m := range ms {
		assert.NotEqual(t, userID, m.UserID, "the setting's group is not given to this account")
	}
	gs, err := store.ListFileGrantsByStorageUser(ctx, f.Storage.ID, userID)
	require.NoError(t, err)
	assert.Empty(t, gs, "the setting's folder is not given to this account")
	assert.Nil(t, auth.HomeFolderOf(ctx, store, userID), "no folder of its own")
	due, err := store.UserHomeFolderDue(ctx, userID)
	require.NoError(t, err)
	assert.False(t, due, "and none owed")
}
