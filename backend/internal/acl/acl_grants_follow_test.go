package acl_test

// Task #403: does a grant follow its folder when filex renames or moves it?
//
// Measured on 0.63.0 through protocolsync.MoveRows, where every surface's
// rename and move ends (the explorer, the queue, WebDAV, SFTP, FTPS, NFS, the
// AI/MCP tools, a draft's save): it did not. The grant stayed on the path the
// folder had left, so
//
//   - the person (and the group) it was given to lost the folder the moment
//     it was renamed or moved, and
//   - a NEW folder made under the old name answered with the old grant: the
//     people the moved folder was shared with were let into whatever took its
//     name.
//
// Shares, comments, versions, tags and stars were never affected: they are
// keyed by the catalogue row, which a move keeps.

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

type followFixture struct {
	ctx   context.Context
	db    *sql.DB // the store's database, for the state an older version left
	store db.Store
	r     *acl.Resolver
	sy    *protocolsync.Syncer
	team  *model.Storage // a local storage on a temporary folder (drv)
	other *model.Storage
	drv   storage.Driver
	ada   *model.User // holds grants of her own
	cem   *model.User // holds them through the group crew
	crew  *model.Group
}

func newFollowFixture(t *testing.T) *followFixture {
	t.Helper()
	ctx := context.Background()
	sqlDB, store := dbtest.NewTestDB(t)
	root := t.TempDir()
	drv := &local.Driver{}
	require.NoError(t, drv.Init(ctx, map[string]any{"root": root}))
	mk := func(name, root string) *model.Storage {
		st, err := store.CreateStorage(ctx, &model.Storage{Name: name, Driver: "local", MountPath: "/" + name,
			ConfigJSON: []byte(`{"root":"` + strings.ReplaceAll(root, `\`, `\\`) + `"}`), Enabled: true, RBACEnabled: true})
		require.NoError(t, err)
		return st
	}
	f := &followFixture{ctx: ctx, db: sqlDB, store: store, r: acl.New(store), sy: protocolsync.New(store, nil, nil, "test"),
		team: mk("team", root), other: mk("other", "/nowhere"), drv: drv}
	var err error
	f.ada, err = store.CreateUser(ctx, "ada@example.test", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	f.cem, err = store.CreateUser(ctx, "cem@example.test", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	f.crew, err = store.CreateGroup(ctx, &model.Group{Name: "crew"})
	require.NoError(t, err)
	require.NoError(t, store.AddGroupMember(ctx, f.crew.ID, f.cem.ID))
	return f
}

// resolve is the storages' drivers, for what reads the storage (the trash).
func (f *followFixture) resolve(id int64) (storage.Driver, error) {
	if id == f.team.ID {
		return f.drv, nil
	}
	return nil, errors.New("no driver for this storage")
}

func (f *followFixture) file(t *testing.T, st *model.Storage, rel string) {
	t.Helper()
	require.True(t, f.sy.Write(f.ctx, st, rel, 3, "text/plain"))
}

func (f *followFixture) grant(t *testing.T, rel string, dir bool, level string) {
	t.Helper()
	_, err := f.store.CreateFileGrant(f.ctx, &model.FileGrant{StorageID: f.team.ID, PathPrefix: rel, IsDir: dir, UserID: f.ada.ID, Level: level})
	require.NoError(t, err)
}

func (f *followFixture) groupGrant(t *testing.T, rel, level string) {
	t.Helper()
	_, err := f.store.CreateGroupFileGrant(f.ctx, &model.FileGrant{StorageID: f.team.ID, PathPrefix: rel, IsDir: true, GroupID: f.crew.ID, Level: level})
	require.NoError(t, err)
}

// level is what u may do at rel on st, and whether they see it at all.
func (f *followFixture) level(t *testing.T, u *model.User, st *model.Storage, rel string) (acl.Level, bool) {
	t.Helper()
	set, err := f.r.LoadSet(f.ctx, u, st)
	require.NoError(t, err)
	return set.Effective(rel), set.CanSee(rel)
}

func (f *followFixture) requireLevel(t *testing.T, u *model.User, st *model.Storage, rel string, want acl.Level, why string) {
	t.Helper()
	got, seen := f.level(t, u, st, rel)
	require.Equal(t, want.String(), got.String(), "%s: %s at %s://%s", why, u.Email, st.Name, rel)
	require.Equal(t, want != acl.LevelNone, seen, "%s: whether %s sees %s://%s", why, u.Email, st.Name, rel)
}

func TestGrantsFollowARenameOrAMove(t *testing.T) {
	t.Run("a renamed folder keeps its grants and the old name gets none", func(t *testing.T) {
		f := newFollowFixture(t)
		f.file(t, f.team, "Team/Acme/plan.txt")
		f.grant(t, "Team/Acme", true, model.GrantEditor)
		f.groupGrant(t, "Team/Acme", model.GrantViewer)

		f.sy.MoveRows(f.ctx, f.team, "Team/Acme", "Team/Acme 2")

		// The security half first: a new folder under the old name.
		f.sy.Mkdir(f.ctx, f.team, "Team/Acme")
		f.file(t, f.team, "Team/Acme/salaries.xlsx")
		f.requireLevel(t, f.ada, f.team, "Team/Acme/salaries.xlsx", acl.LevelNone, "a new folder under the moved one's name")
		f.requireLevel(t, f.cem, f.team, "Team/Acme", acl.LevelNone, "a new folder under the moved one's name, for the group")

		f.requireLevel(t, f.ada, f.team, "Team/Acme 2", acl.LevelEditor, "her grant on the folder")
		f.requireLevel(t, f.ada, f.team, "Team/Acme 2/plan.txt", acl.LevelEditor, "inherited inside it")
		f.requireLevel(t, f.cem, f.team, "Team/Acme 2", acl.LevelViewer, "the group's grant")
	})

	t.Run("a folder moved into another folder keeps its grants", func(t *testing.T) {
		f := newFollowFixture(t)
		f.file(t, f.team, "Team/Acme/plan.txt")
		f.file(t, f.team, "Archive/old.txt")
		f.grant(t, "Team/Acme", true, model.GrantViewer)
		f.groupGrant(t, "Team/Acme", model.GrantEditor)

		f.sy.MoveRows(f.ctx, f.team, "Team/Acme", "Archive/Acme")

		f.requireLevel(t, f.ada, f.team, "Archive/Acme/plan.txt", acl.LevelViewer, "moved")
		f.requireLevel(t, f.cem, f.team, "Archive/Acme", acl.LevelEditor, "moved, for the group")
		f.requireLevel(t, f.ada, f.team, "Archive/old.txt", acl.LevelNone, "the folder it moved into is not hers")
		f.sy.Mkdir(f.ctx, f.team, "Team/Acme")
		f.requireLevel(t, f.ada, f.team, "Team/Acme", acl.LevelNone, "the old place")
	})

	t.Run("a grant on a file inside a renamed folder follows it", func(t *testing.T) {
		f := newFollowFixture(t)
		f.file(t, f.team, "Team/Beta/b.txt")
		f.file(t, f.team, "Team/Beta/c.txt")
		f.grant(t, "Team/Beta/b.txt", false, model.GrantViewer)

		f.sy.MoveRows(f.ctx, f.team, "Team/Beta", "Team/Gamma")

		f.requireLevel(t, f.ada, f.team, "Team/Gamma/b.txt", acl.LevelViewer, "her file")
		f.requireLevel(t, f.ada, f.team, "Team/Gamma/c.txt", acl.LevelNone, "a file grant covers that file only")
		f.file(t, f.team, "Team/Beta/b.txt")
		f.requireLevel(t, f.ada, f.team, "Team/Beta/b.txt", acl.LevelNone, "a new file under the old path")
	})

	// Access a folder grant gives to what is INSIDE the folder belongs to the
	// folder: an item moved out leaves it, an item moved in takes it. Only
	// the grants on the item itself (and below it) travel with it.
	t.Run("an item moved out of or into a granted folder takes that folder's access", func(t *testing.T) {
		f := newFollowFixture(t)
		f.file(t, f.team, "Shared/out.txt")
		f.file(t, f.team, "Private/in.txt")
		f.grant(t, "Shared", true, model.GrantViewer)

		f.sy.MoveRows(f.ctx, f.team, "Shared/out.txt", "Private/out.txt")
		f.sy.MoveRows(f.ctx, f.team, "Private/in.txt", "Shared/in.txt")

		f.requireLevel(t, f.ada, f.team, "Private/out.txt", acl.LevelNone, "moved out of the folder she holds")
		f.requireLevel(t, f.ada, f.team, "Shared/in.txt", acl.LevelViewer, "moved into the folder she holds")
		f.requireLevel(t, f.ada, f.team, "Shared", acl.LevelViewer, "the folder's own grant did not move")
	})

	// A folder nobody has browsed has no catalogue row, and the bytes have
	// moved all the same: the grants follow the path, not the row.
	t.Run("the grants follow a folder the catalogue has no row for", func(t *testing.T) {
		f := newFollowFixture(t)
		f.grant(t, "Team/Uncatalogued", true, model.GrantEditor)

		require.False(t, f.sy.MoveRows(f.ctx, f.team, "Team/Uncatalogued", "Team/Elsewhere"), "no row moved")

		f.requireLevel(t, f.ada, f.team, "Team/Elsewhere", acl.LevelEditor, "moved without a row")
		f.requireLevel(t, f.ada, f.team, "Team/Uncatalogued", acl.LevelNone, "the old place")
	})
}
