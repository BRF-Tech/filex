package db_test

import (
	"context"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

// TestGrantsFollowAMoveOnEveryEngine pins the store half of task #403: a
// grant names a path, so a rename or a move inside one storage rewrites the
// grants at and below the item (MoveFileGrants), and a move to another
// storage removes them from the source (DeleteFileGrantsUnder). Before 0.64
// neither existed and the grants stayed where the item had been: the people
// it was shared with lost it, and a new folder under the old name got them.
//
// Both tables (a person's and a group's), and the subtree is matched as a
// path, byte for byte: a sibling whose name only starts the same, differs in
// case, or would match a LIKE pattern (`_`) is not taken along.
func TestGrantsFollowAMoveOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()

			st, err := store.CreateStorage(ctx, &model.Storage{Name: "team", Driver: "local", MountPath: "/team",
				ConfigJSON: []byte(`{"root":"/nowhere"}`), Enabled: true, RBACEnabled: true})
			require.NoError(t, err)
			other, err := store.CreateStorage(ctx, &model.Storage{Name: "other", Driver: "local", MountPath: "/other",
				ConfigJSON: []byte(`{"root":"/elsewhere"}`), Enabled: true, RBACEnabled: true})
			require.NoError(t, err)
			ada, err := store.CreateUser(ctx, "ada@example.test", "x", model.RoleUser, "en", "UTC")
			require.NoError(t, err)
			bob, err := store.CreateUser(ctx, "bob@example.test", "x", model.RoleUser, "en", "UTC")
			require.NoError(t, err)
			crew, err := store.CreateGroup(ctx, &model.Group{Name: "crew"})
			require.NoError(t, err)

			person := func(s *model.Storage, p string, u *model.User, level string, dir bool) *model.FileGrant {
				g, err := store.CreateFileGrant(ctx, &model.FileGrant{StorageID: s.ID, PathPrefix: p, IsDir: dir, UserID: u.ID, Level: level})
				require.NoError(t, err)
				return g
			}
			adaFolder := person(st, "Team/A_c", ada, model.GrantEditor, true)
			adaFile := person(st, "Team/A_c/sub/r.txt", ada, model.GrantViewer, false)
			person(st, "Team/A_c 2", bob, model.GrantViewer, true)
			person(st, "Team/ABc/f", bob, model.GrantViewer, true)
			person(st, "team/a_c", bob, model.GrantViewer, true)
			person(other, "Team/A_c", bob, model.GrantViewer, true)
			// Left on the destination path, with nothing there: the moved
			// grant of the same person replaces it.
			stale := person(st, "Archive/A_c", ada, model.GrantOwner, true)
			group, err := store.CreateGroupFileGrant(ctx, &model.FileGrant{StorageID: st.ID, PathPrefix: "Team/A_c", IsDir: true, GroupID: crew.ID, Level: model.GrantViewer})
			require.NoError(t, err)

			paths := func(s *model.Storage) []string {
				var out []string
				gs, err := store.ListFileGrantsByStorage(ctx, s.ID)
				require.NoError(t, err)
				for _, g := range gs {
					out = append(out, "user:"+g.PathPrefix+"="+g.Level)
				}
				gg, err := store.ListGroupFileGrantsByStorage(ctx, s.ID)
				require.NoError(t, err)
				for _, g := range gg {
					out = append(out, "group:"+g.PathPrefix+"="+g.Level)
				}
				sort.Strings(out)
				return out
			}

			// No rename or move does these: nothing changes.
			for _, c := range [][2]string{{"", "Team/X"}, {"Team/A_c", ""}, {"Team/A_c", "/Team/A_c/"}, {"Team/A_c", "Team/A_c/in"}, {"Team/A_c/sub", "Team/A_c"}} {
				res, err := store.MoveFileGrants(ctx, st.ID, c[0], c[1])
				require.NoError(t, err)
				require.Zero(t, res.Moved, "%q -> %q", c[0], c[1])
			}

			// The spellings a caller has (protocolsync's "/a/b", a trailing
			// slash) are all the same path.
			res, err := store.MoveFileGrants(ctx, st.ID, "/Team/A_c", "Archive/A_c/")
			require.NoError(t, err)
			require.Equal(t, 3, res.Moved, "the folder's grant, the file's under it, and the group's")
			require.Len(t, res.Replaced, 1)
			require.Equal(t, stale.ID, res.Replaced[0].ID)
			require.Equal(t, ada.ID, res.Replaced[0].UserID)
			require.Equal(t, model.GrantOwner, res.Replaced[0].Level, "the replaced row is returned as it was, for the audit log")

			require.Equal(t, []string{
				"group:Archive/A_c=viewer",
				"user:Archive/A_c/sub/r.txt=viewer",
				"user:Archive/A_c=editor",
				"user:Team/ABc/f=viewer",
				"user:Team/A_c 2=viewer",
				"user:team/a_c=viewer",
			}, paths(st))
			require.Equal(t, []string{"user:Team/A_c=viewer"}, paths(other), "another storage's grants are not touched")

			// The rows keep their ids: a link to a grant by id (task #400's own
			// folder) still names it.
			g, err := store.GetFileGrant(ctx, adaFolder.ID)
			require.NoError(t, err)
			require.Equal(t, "Archive/A_c", g.PathPrefix)
			require.True(t, g.IsDir)
			g, err = store.GetFileGrant(ctx, adaFile.ID)
			require.NoError(t, err)
			require.Equal(t, "Archive/A_c/sub/r.txt", g.PathPrefix)
			require.False(t, g.IsDir)
			gg, err := store.GetGroupFileGrant(ctx, group.ID)
			require.NoError(t, err)
			require.Equal(t, "Archive/A_c", gg.PathPrefix)
			_, err = store.GetFileGrant(ctx, stale.ID)
			require.Error(t, err, "the replaced grant is gone")

			// A move to another storage: the source's grants go, and are
			// returned for the audit log. The storage root is never removed.
			gone, err := store.DeleteFileGrantsUnder(ctx, st.ID, "")
			require.NoError(t, err)
			require.Empty(t, gone)
			gone, err = store.DeleteFileGrantsUnder(ctx, st.ID, "/Archive/A_c/")
			require.NoError(t, err)
			require.Len(t, gone, 3)
			var users, groups int
			for _, g := range gone {
				if g.GroupID != 0 {
					groups++
					require.Equal(t, crew.ID, g.GroupID)
				} else {
					users++
					require.Equal(t, ada.ID, g.UserID)
				}
			}
			require.Equal(t, 2, users)
			require.Equal(t, 1, groups)
			require.Equal(t, []string{
				"user:Team/ABc/f=viewer",
				"user:Team/A_c 2=viewer",
				"user:team/a_c=viewer",
			}, paths(st))
		})
	}
}

// trashFixture is a storage on one engine with a person and a group to grant
// to, and the helpers the trash tests below share.
type trashFixture struct {
	t     *testing.T
	ctx   context.Context
	store db.Store
	st    *model.Storage
	ada   *model.User
	crew  *model.Group
}

func newTrashFixture(t *testing.T, e engine) *trashFixture {
	sqlDB, drv := openMigrated(t, e)
	f := &trashFixture{t: t, ctx: context.Background(), store: drv.NewStore(sqlDB)}
	f.st = createEngineStorage(t, f.store)
	var err error
	f.ada, err = f.store.CreateUser(f.ctx, "ada@example.test", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	f.crew, err = f.store.CreateGroup(f.ctx, &model.Group{Name: "crew"})
	require.NoError(t, err)
	return f
}

func (f *trashFixture) node(p string, typ model.NodeType, parent *int64) *model.Node {
	n, err := f.store.CreateNode(f.ctx, &model.Node{
		StorageID: f.st.ID, ParentID: parent, Name: lastSegment(p), Path: p,
		PathHash: pathkey.Hash(f.st.ID, p), StorageKey: p, Type: typ, Size: 1,
	})
	require.NoError(f.t, err, "create %s", p)
	return n
}

func (f *trashFixture) toTrash(n *model.Node, key string) {
	require.NoError(f.t, f.store.SoftDeleteAndRetag(f.ctx, n.ID, key, pathkey.Hash(f.st.ID, key), n.Path))
}

func (f *trashFixture) grant(p string, dir bool, level string) {
	_, err := f.store.CreateFileGrant(f.ctx, &model.FileGrant{StorageID: f.st.ID, PathPrefix: p, IsDir: dir, UserID: f.ada.ID, Level: level})
	require.NoError(f.t, err)
}

func (f *trashFixture) groupGrant(p, level string) {
	_, err := f.store.CreateGroupFileGrant(f.ctx, &model.FileGrant{StorageID: f.st.ID, PathPrefix: p, IsDir: true, GroupID: f.crew.ID, Level: level})
	require.NoError(f.t, err)
}

// grants answers every grant of the storage as "path level", a group's
// marked "(group)", sorted.
func (f *trashFixture) grants() []string {
	mine, err := f.store.ListFileGrantsByStorage(f.ctx, f.st.ID)
	require.NoError(f.t, err)
	theirs, err := f.store.ListGroupFileGrantsByStorage(f.ctx, f.st.ID)
	require.NoError(f.t, err)
	var out []string
	for _, g := range mine {
		out = append(out, g.PathPrefix+" "+g.Level)
	}
	for _, g := range theirs {
		out = append(out, g.PathPrefix+" "+g.Level+" (group)")
	}
	sort.Strings(out)
	return out
}

// TestGrantsGoIntoTheTrashAndBackOnEveryEngine pins the store half of the
// trash in task #403: a delete into the trash (SoftDeleteAndRetag) carries the
// grants at the item's path and below to its trash key, where a rename, a
// move or a purge of what stands at the old path no longer reaches them; a
// restore (RestoreFileGrants) brings them to wherever the item lands, and an
// item restored on its own out of a folder still in the trash comes back with
// the folder's access given on itself. Up to 0.63 the grants stayed on the
// path, and a new item made there while the old one was in the trash was
// reached through them.
func TestGrantsGoIntoTheTrashAndBackOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			f := newTrashFixture(t, e)
			ctx, store, st := f.ctx, f.store, f.st

			a := f.node("/Team/A", model.NodeTypeDirectory, nil)
			sub := f.node("/Team/A/sub", model.NodeTypeDirectory, &a.ID)
			f.node("/Team/A/sub/f.txt", model.NodeTypeFile, &sub.ID)
			gone := f.node("/Team/A/gone", model.NodeTypeDirectory, &a.ID)
			f.grant("Team/A", true, model.GrantViewer)
			f.grant("Team/A/sub", true, model.GrantEditor)
			f.grant("Team/A/sub/f.txt", false, model.GrantOwner)
			f.grant("Team/A/gone", true, model.GrantViewer)
			f.groupGrant("Team/A/sub", model.GrantViewer)

			const subKey = ".filex-trash/1700000000-ab12__sub"
			f.toTrash(sub, "/"+subKey)
			require.NoError(t, store.SoftDeleteNode(ctx, gone.ID), "deleted where it stood: gone outside filex")
			require.Equal(t, []string{
				subKey + " editor", subKey + " viewer (group)", subKey + "/f.txt owner",
				"Team/A viewer", "Team/A/gone viewer",
			}, f.grants(), "the sub-folder's grants went into the trash with it; the vanished one's stay")

			res, err := store.MoveFileGrants(ctx, st.ID, "/Team/A", "/Team/B")
			require.NoError(t, err)
			require.Equal(t, 2, res.Moved, "the folder's own grant and the one on what vanished from it")
			removed, err := store.DeleteFileGrantsUnder(ctx, st.ID, "Team/B")
			require.NoError(t, err)
			require.Len(t, removed, 2, "a purge of the folder leaves what is in the trash from it")

			// Restored under another name (where the restore lands is the
			// caller's): the grants go there.
			back, err := store.RestoreFileGrants(ctx, st.ID, "/"+subKey, "Team/A/sub (2)", true)
			require.NoError(t, err)
			require.Equal(t, [2]int{3, 0}, [2]int{back.Moved, back.Given}, "moved, given")
			require.Equal(t, []string{
				"Team/A/sub (2) editor", "Team/A/sub (2) viewer (group)", "Team/A/sub (2)/f.txt owner",
			}, f.grants())

			// A file restored on its own out of a folder still in the trash:
			// the folder's access is given on the file (or raises what it
			// brought), and the folder keeps its grants.
			c := f.node("/Team/C", model.NodeTypeDirectory, nil)
			x := f.node("/Team/C/x", model.NodeTypeDirectory, &c.ID)
			f.node("/Team/C/x/y.txt", model.NodeTypeFile, &x.ID)
			f.grant("Team/C", true, model.GrantEditor)
			f.grant("Team/C/x/y.txt", false, model.GrantViewer)
			f.groupGrant("Team/C", model.GrantViewer)
			const cKey = ".filex-trash/1700000001-cd34__C"
			f.toTrash(c, cKey)
			back, err = store.RestoreFileGrants(ctx, st.ID, cKey+"/x/y.txt", "/Team/C/x/y.txt", false)
			require.NoError(t, err)
			require.Equal(t, [2]int{1, 2}, [2]int{back.Moved, back.Given},
				"her own file grant moved and raised to the folder's editor; the group given the folder's viewer")
			require.Equal(t, []string{
				cKey + " editor", cKey + " viewer (group)",
				"Team/A/sub (2) editor", "Team/A/sub (2) viewer (group)", "Team/A/sub (2)/f.txt owner",
				"Team/C/x/y.txt editor", "Team/C/x/y.txt viewer (group)",
			}, f.grants())
			mine, err := store.ListFileGrantsByStorage(ctx, st.ID)
			require.NoError(t, err)
			for _, g := range mine {
				if g.PathPrefix == "Team/C/x/y.txt" {
					require.False(t, g.IsDir, "a file's grant")
				}
			}

			removed, err = store.DeleteFileGrantsUnder(ctx, st.ID, cKey)
			require.NoError(t, err)
			require.Len(t, removed, 2, "the purge of the folder's entry takes what it holds")
		})
	}
}

// TestTrashedGrantsOfAnOlderVersionAreCarriedOnEveryEngine: up to 0.63 the
// grants of a trash entry stayed on the path it came from. CarryTrashedGrants
// (once, at the upgrade) carries the ones given before the entry was deleted
// to its trash key; a row deleted where it stood is no trash entry, and keeps
// its grants.
func TestTrashedGrantsOfAnOlderVersionAreCarriedOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			f := newTrashFixture(t, e)
			ctx, store, st := f.ctx, f.store, f.st

			l := f.node("/Team/L", model.NodeTypeDirectory, nil)
			f.node("/Team/L/in.txt", model.NodeTypeFile, &l.ID)
			v := f.node("/Team/V", model.NodeTypeDirectory, nil)
			f.grant("Team/L", true, model.GrantEditor)
			f.grant("Team/L/in.txt", false, model.GrantOwner)
			f.groupGrant("Team/L", model.GrantViewer)
			f.grant("Team/V", true, model.GrantViewer)
			const lKey = ".filex-trash/1700000002-ef56__L"
			f.toTrash(l, "/"+lKey)
			require.NoError(t, store.SoftDeleteNode(ctx, v.ID))
			// What 0.63 left: the entry's grants on the path it came from.
			_, err := store.MoveFileGrants(ctx, st.ID, lKey, "Team/L")
			require.NoError(t, err)
			require.Equal(t, []string{"Team/L editor", "Team/L viewer (group)", "Team/L/in.txt owner", "Team/V viewer"}, f.grants())

			res, err := store.CarryTrashedGrants(ctx)
			require.NoError(t, err)
			require.Equal(t, 3, res.Moved)
			require.Equal(t, []string{lKey + " editor", lKey + " viewer (group)", lKey + "/in.txt owner", "Team/V viewer"}, f.grants())

			res, err = store.CarryTrashedGrants(ctx)
			require.NoError(t, err)
			require.Zero(t, res.Moved, "nothing left to carry")
		})
	}
}
