package acl_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
	"github.com/brf-tech/filex/backend/internal/trash"
)

// The trash and the grants (task #403). A delete into the trash carries the
// item's grants to its trash key (acl_trash_carry_test.go); a restore brings
// them back, and a purge (one entry, the whole trash, the retention run) takes
// them, each written to the audit log.

func (f *followFixture) trashService() *trash.Service {
	svc := trash.New(f.store, f.resolve, nil)
	svc.GrantsGone = protocolsync.TrashGrantsGone(f.store) // as internal/server wires it
	return svc
}

// trashGrants answers the grants of the team storage by path, a group's
// marked " (group)".
func (f *followFixture) trashGrants(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	mine, err := f.store.ListFileGrantsByStorage(f.ctx, f.team.ID)
	require.NoError(t, err)
	theirs, err := f.store.ListGroupFileGrantsByStorage(f.ctx, f.team.ID)
	require.NoError(t, err)
	for _, g := range mine {
		out[g.PathPrefix] = g.Level
	}
	for _, g := range theirs {
		out[g.PathPrefix+" (group)"] = g.Level
	}
	return out
}

func TestTheTrashKeepsGrantsUntilItsPurge(t *testing.T) {
	t.Run("a purged entry takes its grants and a new folder under its name gets none", func(t *testing.T) {
		f := newFollowFixture(t)
		svc := f.trashService()
		f.onDisk(t, "Team/Acme/plan.txt")
		f.onDisk(t, "Team/Acme 2/keep.txt")
		f.grant(t, "Team/Acme", true, model.GrantEditor)
		f.grant(t, "Team/Acme 2", true, model.GrantViewer)
		f.groupGrant(t, "Team/Acme", model.GrantViewer)
		purger, err := f.store.CreateUser(f.ctx, "purger@example.test", "x", model.RoleUser, "en", "UTC")
		require.NoError(t, err)

		id := f.trashed(t, svc, "Team/Acme")
		require.NoError(t, svc.PurgeOne(quotastore.WithActor(f.ctx, purger.ID), id))

		f.onDisk(t, "Team/Acme/salaries.xlsx")
		f.requireLevel(t, f.ada, f.team, "Team/Acme/salaries.xlsx", acl.LevelNone, "a new folder under the purged one's name")
		f.requireLevel(t, f.cem, f.team, "Team/Acme", acl.LevelNone, "the same, for the group")
		f.requireLevel(t, f.ada, f.team, "Team/Acme 2/keep.txt", acl.LevelViewer, "a sibling whose name only starts the same")
		require.Equal(t, map[string]string{"Team/Acme 2": model.GrantViewer}, f.trashGrants(t), "nothing is left in the trash either")

		entries, err := f.store.ListAuditRecent(f.ctx, 20)
		require.NoError(t, err)
		got := map[string]int{}
		for _, e := range entries {
			if e.Metadata["reason"] != "purged" {
				continue
			}
			got[e.Action]++
			require.NotNil(t, e.UserID)
			require.Equal(t, purger.ID, *e.UserID)
			require.Equal(t, "trash", e.Metadata["origin"])
			// Written as every screen shows it (trash.GrantPlaces): the path
			// the grant was given on, marked in the trash, never the key.
			require.Equal(t, "Team/Acme", e.Metadata["path"], "the path the grant was given on")
			require.Equal(t, true, e.Metadata["in_trash"])
			require.NotZero(t, e.Metadata["trash_entry_id"])
			for k, v := range e.Metadata {
				require.NotContains(t, fmt.Sprint(v), ".filex-trash", "metadata %s", k)
			}
		}
		require.Equal(t, map[string]int{"grants.delete": 1, "group_grant.delete": 1}, got)
	})

	t.Run("emptying the trash takes the grants too", func(t *testing.T) {
		f := newFollowFixture(t)
		dbtest.NoProtection(t, f.store)
		svc := f.trashService()
		f.onDisk(t, "Team/Old/a.txt")
		f.grant(t, "Team/Old", true, model.GrantViewer)
		f.grant(t, "Team/Old/a.txt", false, model.GrantEditor)
		f.trashed(t, svc, "Team/Old")

		res, err := svc.RunEmpty(f.ctx, trash.EmptyJob{Before: time.Now().Add(time.Minute), StorageID: f.team.ID}, nil, nil)
		require.NoError(t, err)
		require.Positive(t, res.Deleted)

		require.Empty(t, f.trashGrants(t))
		f.sy.Mkdir(f.ctx, f.team, "Team/Old")
		f.requireLevel(t, f.ada, f.team, "Team/Old", acl.LevelNone, "a new folder after the trash was emptied")
	})

	// The new folder's own grants are not the entry's: the purge leaves them,
	// and until then they reach the new folder alone.
	t.Run("a folder made while the old one is in the trash keeps its own grants through the purge", func(t *testing.T) {
		f := newFollowFixture(t)
		svc := f.trashService()
		f.onDisk(t, "Team/Acme/plan.txt")
		f.grant(t, "Team/Acme", true, model.GrantEditor)
		id := f.trashed(t, svc, "Team/Acme")
		f.onDisk(t, "Team/Acme/new.txt")
		f.grant(t, "Team/Acme", true, model.GrantViewer)

		f.requireLevel(t, f.ada, f.team, "Team/Acme/new.txt", acl.LevelViewer, "what she was given on the new folder, not the old one's editor")
		require.NoError(t, svc.PurgeOne(f.ctx, id))
		f.requireLevel(t, f.ada, f.team, "Team/Acme/new.txt", acl.LevelViewer, "the purge leaves the new folder's grant")
	})

	// A sub-folder trashed on its own before its folder: purging the folder's
	// entry leaves what the sub-folder comes back with.
	t.Run("a purge leaves the grants another trash entry comes back with", func(t *testing.T) {
		f := newFollowFixture(t)
		svc := f.trashService()
		f.onDisk(t, "Team/Acme/sub/s.txt")
		f.onDisk(t, "Team/Acme/a.txt")
		f.grant(t, "Team/Acme", true, model.GrantViewer)
		f.grant(t, "Team/Acme/sub", true, model.GrantEditor)
		subID := f.trashed(t, svc, "Team/Acme/sub")
		id := f.trashed(t, svc, "Team/Acme")

		require.NoError(t, svc.PurgeOne(f.ctx, id))
		require.NoError(t, svc.Restore(f.ctx, subID))

		f.requireLevel(t, f.ada, f.team, "Team/Acme/sub/s.txt", acl.LevelEditor, "the sub-folder came back with its access")
		require.Equal(t, map[string]string{"Team/Acme/sub": model.GrantEditor}, f.trashGrants(t), "the purged folder's own grant is gone")
	})
}

// Who sees an entry in the trash, and who may restore it, is judged at the
// path it came from with the grants it took into the trash
// (acl.Set.ForTrashed): a grant given at that path since is somebody else's.
func TestATrashEntryIsJudgedByTheGrantsItTook(t *testing.T) {
	f := newFollowFixture(t)
	svc := trash.New(f.store, f.resolve, nil)
	f.onDisk(t, "Team/Acme/sub/report.pdf")
	f.grant(t, "Team/Acme", true, model.GrantEditor)
	f.trashed(t, svc, "Team/Acme")
	dan, err := f.store.CreateUser(f.ctx, "dan@example.test", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	f.onDisk(t, "Team/Acme/new.txt")
	_, err = f.store.CreateFileGrant(f.ctx, &model.FileGrant{StorageID: f.team.ID, PathPrefix: "Team/Acme", IsDir: true, UserID: dan.ID, Level: model.GrantOwner})
	require.NoError(t, err)

	entries, _, err := svc.List(f.ctx, &f.team.ID, 50, 0)
	require.NoError(t, err)
	judged := 0
	for _, e := range entries {
		if !strings.HasPrefix(strings.Trim(e.Path, "/"), "Team/Acme") {
			continue
		}
		judged++
		on := func(u *model.User) acl.Level {
			set, err := f.r.LoadSet(f.ctx, u, f.team)
			require.NoError(t, err)
			return set.ForTrashed(e.Path, e.At).Effective(e.Path)
		}
		require.Equal(t, acl.LevelEditor.String(), on(f.ada).String(), "her grant went into the trash with %s", e.Path)
		require.Equal(t, acl.LevelNone.String(), on(dan).String(), "his is on the new folder, not on %s", e.Path)
	}
	require.Equal(t, 3, judged, "the folder, the sub-folder and the file")
}

// Up to 0.63 the grants stayed on the path an entry came from. The upgrade
// carries them into the trash once (trash.CarryLegacyGrants): the ones given
// before the entry was deleted. One given there later belongs to what was made
// there since.
func TestAnEntryAnOlderVersionTrashedGetsItsGrants(t *testing.T) {
	f := newFollowFixture(t)
	svc := f.trashService()
	f.onDisk(t, "Team/Acme/plan.txt")
	f.onDisk(t, "Team/Beta/b.txt")
	f.grant(t, "Team/Acme", true, model.GrantEditor)
	f.grant(t, "Team/Beta", true, model.GrantEditor)
	f.grant(t, "Team/Beta/b.txt", false, model.GrantOwner)
	f.groupGrant(t, "Team/Beta", model.GrantViewer)
	acme := f.trashed(t, svc, "Team/Acme")
	beta := f.trashed(t, svc, "Team/Beta")

	// What 0.63 left: the grants on the path each entry came from.
	f.olderVersion(t, "Team/Acme", "Team/Beta")
	require.Equal(t, map[string]string{
		"Team/Acme": model.GrantEditor, "Team/Beta": model.GrantEditor, "Team/Beta/b.txt": model.GrantOwner,
		"Team/Beta (group)": model.GrantViewer,
	}, f.trashGrants(t))
	// A folder made at Acme's path since, given to dan later.
	dan, err := f.store.CreateUser(f.ctx, "dan@example.test", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	f.onDisk(t, "Team/Acme/new.txt")
	given, err := f.store.CreateFileGrant(f.ctx, &model.FileGrant{StorageID: f.team.ID, PathPrefix: "Team/Acme", IsDir: true, UserID: dan.ID, Level: model.GrantViewer})
	require.NoError(t, err)
	_, err = f.db.ExecContext(f.ctx, `UPDATE file_grants SET created_at=? WHERE id=?`,
		time.Now().UTC().Add(time.Hour).Format("2006-01-02 15:04:05"), given.ID)
	require.NoError(t, err)
	f.requireLevel(t, f.ada, f.team, "Team/Acme/new.txt", acl.LevelEditor, "0.63: the new folder answers with the old one's grant")

	res, ran, err := trash.CarryLegacyGrants(f.ctx, f.store)
	require.NoError(t, err)
	require.True(t, ran)
	require.Equal(t, 4, res.Moved, "ada's two, the file grant and the group's")
	_, ran, err = trash.CarryLegacyGrants(f.ctx, f.store)
	require.NoError(t, err)
	require.False(t, ran, "once")

	f.requireLevel(t, f.ada, f.team, "Team/Acme/new.txt", acl.LevelNone, "the new folder no longer answers with the old one's grant")
	f.requireLevel(t, dan, f.team, "Team/Acme/new.txt", acl.LevelViewer, "the grant given on it stays")

	require.NoError(t, svc.PurgeOne(f.ctx, acme))
	require.NoError(t, svc.Restore(f.ctx, beta))
	f.requireLevel(t, f.ada, f.team, "Team/Acme/new.txt", acl.LevelNone, "after the purge")
	f.requireLevel(t, f.ada, f.team, "Team/Beta", acl.LevelEditor, "restored with its access")
	f.requireLevel(t, f.ada, f.team, "Team/Beta/b.txt", acl.LevelOwner, "and the file grant in it")
	f.requireLevel(t, f.cem, f.team, "Team/Beta", acl.LevelViewer, "and the group's")
	require.Equal(t, map[string]string{
		"Team/Acme": model.GrantViewer, "Team/Beta": model.GrantEditor, "Team/Beta/b.txt": model.GrantOwner,
		"Team/Beta (group)": model.GrantViewer,
	}, f.trashGrants(t), "dan's on the new Acme, and Beta's back on Beta")
}

// olderVersion puts the grants each trash entry took back on the path it came
// from, where 0.63 left them.
func (f *followFixture) olderVersion(t *testing.T, origs ...string) {
	t.Helper()
	for _, orig := range origs {
		n := f.trashRow(t, orig)
		for _, table := range []string{"file_grants", "group_file_grants"} {
			rows, err := f.db.QueryContext(f.ctx, `SELECT id, path_prefix FROM `+table+` WHERE storage_id=?`, f.team.ID)
			require.NoError(t, err)
			moves := map[int64]string{}
			for rows.Next() {
				var id int64
				var p string
				require.NoError(t, rows.Scan(&id, &p))
				if p == n || strings.HasPrefix(p, n+"/") {
					moves[id] = orig + strings.TrimPrefix(p, n)
				}
			}
			require.NoError(t, rows.Err())
			rows.Close()
			for id, p := range moves {
				_, err := f.db.ExecContext(f.ctx, `UPDATE `+table+` SET path_prefix=? WHERE id=?`, p, id)
				require.NoError(t, err)
			}
		}
	}
}

// trashRow answers the trash key of the entry that came from orig.
func (f *followFixture) trashRow(t *testing.T, orig string) string {
	t.Helper()
	var at string
	require.NoError(t, f.db.QueryRowContext(f.ctx,
		`SELECT path FROM nodes WHERE storage_id=? AND deleted_at IS NOT NULL AND (storage_key=? OR storage_key=?)`,
		f.team.ID, orig, "/"+orig).Scan(&at))
	return strings.Trim(at, "/")
}
