package auth

// The account's own folder of the New accounts setting (task #400, GitHub
// discussion #148): <storage>/<parent>/<uid>, made once by StartNewAccount
// (and a later sign-in when that could not), held as Owner, linked to the
// account by the folder's node id.
//
// RED PROOF (before this): the setting had no folder (NewAccountAccess had no
// Folder, the store no uid), so none of these built; an account opened by a
// provider had to wait for an administrator to make it a folder by hand.

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

var uuidShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

type homeEnv struct {
	store db.Store
	team  *model.Storage
	made  *atomic.Int64
}

// homeSetup: a storage with per-item access control on, the setting's own
// folder under People of it, and a maker that makes catalogue folders.
func homeSetup(t *testing.T, role string) homeEnv {
	t.Helper()
	t.Cleanup(perm.Invalidate)
	_, store := dbtest.NewTestDB(t)
	team := startingStorage(t, store, "team", true)
	saveStarting(t, store, StartingAccess{Role: role, NewAccountAccess: NewAccountAccess{
		Folder: &NewAccountFolder{StorageID: team.ID, Parent: "/People/"},
	}})
	made := &atomic.Int64{}
	t.Cleanup(RegisterHomeFolderMaker(store, dbtest.CatalogueFolderMaker(store, made)))
	t.Cleanup(func() { forgetHomeFolderTimes(store) })
	return homeEnv{store: store, team: team, made: made}
}

// forgetHomeFolderTimes lets the next sign-in look after the folder at once,
// as one a minute later would.
func forgetHomeFolderTimes(store db.Store) {
	for _, m := range []*sync.Map{&homeFolderChecked, &homeFolderTried} {
		m.Range(func(k, _ any) bool {
			if hk, ok := k.(homeKey); ok && hk.store == any(db.Innermost(store)) {
				m.Delete(k)
			}
			return true
		})
	}
}

func (e homeEnv) signIn(t *testing.T, u *model.User) {
	t.Helper()
	forgetHomeFolderTimes(e.store)
	RecordSignIn(context.Background(), e.store, u)
}

func (e homeEnv) grants(t *testing.T, userID int64) map[string]*model.FileGrant {
	t.Helper()
	gs, err := e.store.ListFileGrantsByStorageUser(context.Background(), e.team.ID, userID)
	require.NoError(t, err)
	out := map[string]*model.FileGrant{}
	for _, g := range gs {
		out[g.PathPrefix] = g
	}
	return out
}

func (e homeEnv) due(t *testing.T, userID int64) bool {
	t.Helper()
	due, err := e.store.UserHomeFolderDue(context.Background(), userID)
	require.NoError(t, err)
	return due
}

func (e homeEnv) folders(t *testing.T, parent string) int {
	t.Helper()
	p, err := e.store.GetNodeByPath(context.Background(), e.team.ID, pathkey.Hash(e.team.ID, parent))
	require.NoError(t, err)
	kids, err := e.store.ListNodesByParent(context.Background(), e.team.ID, &p.ID)
	require.NoError(t, err)
	return len(kids)
}

func auditActions(t *testing.T, store db.Store, action string) []*model.AuditEntry {
	t.Helper()
	rows, err := store.ListAuditRecent(context.Background(), 200)
	require.NoError(t, err)
	var out []*model.AuditEntry
	for _, r := range rows {
		if r.Action == action {
			out = append(out, r)
		}
	}
	return out
}

func TestHomeFolder_MadeOnceAsOwnerAndLinkedByID(t *testing.T) {
	e := homeSetup(t, model.RoleUser)
	ctx := context.Background()

	u := firstLogin(t, e.store, "ada@x.test", model.RoleUser, nil)
	uid, err := e.store.EnsureUserUID(ctx, u.ID)
	require.NoError(t, err)
	assert.Regexp(t, uuidShape, uid, "named after a uuid, not the username or the address")
	home := "People/" + uid
	g := e.grants(t, u.ID)[home]
	require.NotNil(t, g, "a grant on %s", home)
	assert.Equal(t, model.GrantOwner, g.Level)
	assert.True(t, g.IsDir)
	n := HomeFolderOf(ctx, e.store, u.ID)
	require.NotNil(t, n, "linked to the folder")
	assert.Equal(t, "/"+home, n.Path)
	raw, err := e.store.GetUserNodeMeta(ctx, u.ID, n.ID, HomeFolderMetaKey)
	require.NoError(t, err)
	assert.Equal(t, itoa(g.ID), raw, "the link names the grant made for it")
	assert.False(t, e.due(t, u.ID))
	assert.Len(t, auditActions(t, e.store, AuditActionHomeFolder), 1)
	assert.EqualValues(t, 1, e.made.Load())

	// A second sign-in: no second folder, nothing made again.
	again, err := e.store.GetUser(ctx, u.ID)
	require.NoError(t, err)
	e.signIn(t, again)
	assert.EqualValues(t, 1, e.made.Load(), "a sign-in after the first makes nothing")
	assert.Len(t, e.grants(t, u.ID), 1)
	assert.Equal(t, 1, e.folders(t, "/People"))

	// Opened again (a provider that answers the first sign-in twice): the
	// folder at the path is used as it is.
	StartNewAccount(ctx, e.store, "ldap", again, nil)
	assert.Equal(t, n.ID, HomeFolderOf(ctx, e.store, u.ID).ID)
	assert.Len(t, e.grants(t, u.ID), 1)
	assert.Equal(t, 1, e.folders(t, "/People"))
}

func TestHomeFolder_ViewerAccountHoldsItAsViewer(t *testing.T) {
	e := homeSetup(t, model.RoleViewer)
	u := firstLogin(t, e.store, "ada@x.test", model.RoleUser, nil)
	require.Equal(t, model.RoleViewer, u.Role)
	gs := e.grants(t, u.ID)
	require.Len(t, gs, 1)
	for _, g := range gs {
		assert.Equal(t, model.GrantViewer, g.Level, "a viewer account holds viewer grants only")
	}
}

// The username and the address change, the folder is renamed and moved: the
// link holds, and the grant follows the folder at the next sign-in.
func TestHomeFolder_FollowsRenamesOfAccountAndFolder(t *testing.T) {
	e := homeSetup(t, model.RoleUser)
	ctx := context.Background()
	u := firstLogin(t, e.store, "ada@x.test", model.RoleUser, nil)
	uid, err := e.store.EnsureUserUID(ctx, u.ID)
	require.NoError(t, err)
	n := HomeFolderOf(ctx, e.store, u.ID)
	require.NotNil(t, n)

	require.NoError(t, e.store.SetUserUsername(ctx, u.ID, "ada-renamed"))
	require.NoError(t, e.store.UpdateUserEmail(ctx, u.ID, "ada@elsewhere.test"))
	u, err = e.store.GetUser(ctx, u.ID)
	require.NoError(t, err)
	e.signIn(t, u)
	again, err := e.store.EnsureUserUID(ctx, u.ID)
	require.NoError(t, err)
	assert.Equal(t, uid, again, "the uid never changes")
	assert.Equal(t, n.ID, HomeFolderOf(ctx, e.store, u.ID).ID)
	require.NotNil(t, e.grants(t, u.ID)["People/"+uid])
	assert.EqualValues(t, 1, e.made.Load())

	// Renamed and moved through filex: the node keeps its id.
	archive, err := dbtest.CatalogueFolderMaker(e.store, nil)(ctx, e.team.ID, "Archive")
	require.NoError(t, err)
	moved := "/Archive/Ada's files"
	require.NoError(t, e.store.MoveNode(ctx, n.ID, &archive, "Ada's files", moved, pathkey.Hash(e.team.ID, moved)))
	e.signIn(t, u)
	gs := e.grants(t, u.ID)
	require.Len(t, gs, 1, "the grant moved, none left behind")
	g := gs["Archive/Ada's files"]
	require.NotNil(t, g, "the grant follows the folder")
	assert.Equal(t, model.GrantOwner, g.Level)
	assert.Equal(t, n.ID, HomeFolderOf(ctx, e.store, u.ID).ID)
	raw, err := e.store.GetUserNodeMeta(ctx, u.ID, n.ID, HomeFolderMetaKey)
	require.NoError(t, err)
	assert.Equal(t, itoa(g.ID), raw)
	assert.EqualValues(t, 1, e.made.Load(), "no second folder")

	// A grant an administrator removed stays removed.
	require.NoError(t, e.store.DeleteFileGrant(ctx, g.ID))
	e.signIn(t, u)
	assert.Empty(t, e.grants(t, u.ID))
}

// A username given up and taken by another account, and an account deleted
// and opened again with the same address and username: every account gets a
// folder of its own, and a deleted account's folder stays where it is.
func TestHomeFolder_SameNamesDoNotCollide(t *testing.T) {
	e := homeSetup(t, model.RoleUser)
	ctx := context.Background()

	a := firstLogin(t, e.store, "ada@x.test", model.RoleUser, nil)
	require.NoError(t, e.store.SetUserUsername(ctx, a.ID, "ada"))
	require.NoError(t, e.store.SetUserUsername(ctx, a.ID, "ada-old"))
	b := firstLogin(t, e.store, "bea@x.test", model.RoleUser, nil)
	require.NoError(t, e.store.SetUserUsername(ctx, b.ID, "ada"))
	gone := HomeFolderOf(ctx, e.store, a.ID)
	require.NotNil(t, gone)

	require.NoError(t, e.store.DeleteUser(ctx, a.ID))
	kept, err := e.store.GetNode(ctx, gone.ID)
	require.NoError(t, err, "a deleted account's folder is not deleted")
	assert.Nil(t, kept.DeletedAt)
	c := firstLogin(t, e.store, "ada@x.test", model.RoleUser, nil)
	require.NoError(t, e.store.SetUserUsername(ctx, c.ID, "ada-old"))

	seen := map[int64]int64{gone.ID: a.ID}
	for _, u := range []*model.User{b, c} {
		n := HomeFolderOf(ctx, e.store, u.ID)
		require.NotNil(t, n, "account %d has its own folder", u.ID)
		if other, ok := seen[n.ID]; ok {
			t.Fatalf("accounts %d and %d share folder %s", other, u.ID, n.Path)
		}
		seen[n.ID] = u.ID
		gs := e.grants(t, u.ID)
		require.Len(t, gs, 1)
		require.NotNil(t, gs[n.Path[1:]], "each holds its own folder only")
	}
	assert.Equal(t, 3, e.folders(t, "/People"))
}

func TestHomeFolder_UnreachableStorageDoesNotStopTheSignIn(t *testing.T) {
	e := homeSetup(t, model.RoleUser)
	ctx := context.Background()
	var tries atomic.Int64
	restore := RegisterHomeFolderMaker(e.store, func(context.Context, int64, string) (int64, error) {
		tries.Add(1)
		return 0, errors.New("storage unreachable")
	})

	u, err := ProvisionFirstLogin(ctx, e.store, FirstLogin{
		Driver: "ldap", Identifier: "ada@x.test", Email: "ada@x.test", Role: model.RoleUser,
		Policy: FirstLoginPolicy{AutoCreate: true},
	})
	require.NoError(t, err, "the sign-in goes on")
	require.NotNil(t, u)
	assert.Nil(t, HomeFolderOf(ctx, e.store, u.ID))
	assert.Empty(t, e.grants(t, u.ID))
	assert.True(t, e.due(t, u.ID), "still owed")
	failed := auditActions(t, e.store, AuditActionHomeFolderFailed)
	require.Len(t, failed, 1)
	assert.Equal(t, "storage unreachable", failed[0].Metadata["error"])
	assert.EqualValues(t, 1, tries.Load())

	// The very next request: not asked again yet.
	RecordSignIn(ctx, e.store, u)
	assert.EqualValues(t, 1, tries.Load(), "a storage that is down is not asked on every request")

	// Back: a later sign-in makes it.
	restore()
	e.signIn(t, u)
	n := HomeFolderOf(ctx, e.store, u.ID)
	require.NotNil(t, n)
	uid, err := e.store.EnsureUserUID(ctx, u.ID)
	require.NoError(t, err)
	assert.Equal(t, "/People/"+uid, n.Path)
	require.NotNil(t, e.grants(t, u.ID)["People/"+uid])
	assert.False(t, e.due(t, u.ID))
}

func TestHomeFolder_OnlyWhenOnAndOnlyForAccountsFilexOpens(t *testing.T) {
	ctx := context.Background()

	t.Run("setting off", func(t *testing.T) {
		e := homeSetup(t, model.RoleUser)
		saveStarting(t, e.store, StartingAccess{})
		u := firstLogin(t, e.store, "ada@x.test", model.RoleUser, nil)
		e.signIn(t, u)
		assert.Nil(t, HomeFolderOf(ctx, e.store, u.ID))
		assert.False(t, e.due(t, u.ID))
		assert.EqualValues(t, 0, e.made.Load())
	})

	t.Run("an account made by hand", func(t *testing.T) {
		e := homeSetup(t, model.RoleUser)
		u, err := e.store.CreateUser(ctx, "made@x.test", "x", model.RoleUser, "en", "")
		require.NoError(t, err)
		e.signIn(t, u)
		assert.Nil(t, HomeFolderOf(ctx, e.store, u.ID))
		assert.EqualValues(t, 0, e.made.Load())
	})

	t.Run("owed, then the setting is switched off", func(t *testing.T) {
		e := homeSetup(t, model.RoleUser)
		restore := RegisterHomeFolderMaker(e.store, func(context.Context, int64, string) (int64, error) {
			return 0, errors.New("storage unreachable")
		})
		u := firstLogin(t, e.store, "ada@x.test", model.RoleUser, nil)
		restore()
		require.True(t, e.due(t, u.ID))
		saveStarting(t, e.store, StartingAccess{})
		e.signIn(t, u)
		assert.False(t, e.due(t, u.ID), "no longer owed")
		assert.Nil(t, HomeFolderOf(ctx, e.store, u.ID))
		assert.EqualValues(t, 0, e.made.Load())
	})

	t.Run("a storage the tenant does not reach", func(t *testing.T) {
		e := homeSetup(t, model.RoleUser)
		acme, err := e.store.CreateProvider(ctx, &model.Provider{Slug: "acme", Name: "Acme", Enabled: true})
		require.NoError(t, err)
		u, err := ProvisionFirstLogin(ctx, e.store, FirstLogin{
			Driver: "oidc", Identifier: "ada@acme.test", Email: "ada@acme.test", Role: model.RoleUser,
			ProviderID: acme.ID, OIDCSubject: "ada", Policy: FirstLoginPolicy{AutoCreate: true},
		})
		require.NoError(t, err)
		assert.Nil(t, HomeFolderOf(ctx, e.store, u.ID))
		assert.False(t, e.due(t, u.ID))
		assert.EqualValues(t, 0, e.made.Load())
	})
}
