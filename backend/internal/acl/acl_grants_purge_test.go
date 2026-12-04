package acl_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/trash"
)

// Task #403, the purge: an item filex deletes for good (no trash to keep it,
// a protocol client's delete for good, an agent's) took its rows, shares,
// comments and versions with it, and up to 0.63 left its grants on the path.
// A folder made later under the same name answered with them: the people the
// deleted folder had been given to were let into the new one. Every such
// delete ends in protocolsync.DeleteRows, and the grants go there now, each
// one written to the audit log. The trash's own purge is in
// acl_trash_grants_test.go.
func TestGrantsGoWithAnItemDeletedForGood(t *testing.T) {
	t.Run("a folder deleted for good gives a new folder under its name nothing", func(t *testing.T) {
		f := newFollowFixture(t)
		f.file(t, f.team, "Team/Acme/plan.txt")
		f.file(t, f.team, "Team/Acme 2/keep.txt")
		f.grant(t, "Team/Acme", true, model.GrantEditor)
		f.grant(t, "Team/Acme/plan.txt", false, model.GrantViewer)
		f.grant(t, "Team/Acme 2", true, model.GrantViewer)
		f.groupGrant(t, "Team/Acme", model.GrantViewer)
		deleter, err := f.store.CreateUser(f.ctx, "deleter@example.test", "x", model.RoleUser, "en", "UTC")
		require.NoError(t, err)

		// What WebDAV, SFTP, FTPS, NFS and the S3 gateway do on a delete for
		// good: the bytes, then the rows (and now the grants).
		require.NoError(t, f.sy.Purge(quotastore.WithActor(f.ctx, deleter.ID), f.team, "Team/Acme",
			func(context.Context) error { return nil }))

		f.sy.Mkdir(f.ctx, f.team, "Team/Acme")
		f.file(t, f.team, "Team/Acme/plan.txt")
		f.requireLevel(t, f.ada, f.team, "Team/Acme/plan.txt", acl.LevelNone, "a new folder under the deleted one's name")
		f.requireLevel(t, f.cem, f.team, "Team/Acme", acl.LevelNone, "the same, for the group")
		f.requireLevel(t, f.ada, f.team, "Team/Acme 2/keep.txt", acl.LevelViewer, "a sibling whose name only starts the same")

		entries, err := f.store.ListAuditRecent(f.ctx, 20)
		require.NoError(t, err)
		got := map[string]int{}
		for _, e := range entries {
			if e.Metadata["reason"] != "purged" {
				continue
			}
			got[e.Action]++
			require.NotNil(t, e.UserID, "the person the delete was done for")
			require.Equal(t, deleter.ID, *e.UserID)
		}
		require.Equal(t, map[string]int{"grants.delete": 2, "group_grant.delete": 1}, got,
			"each grant the delete removed is in the audit log")
	})

	// A folder nobody has browsed has no catalogue row; the grants on it go
	// all the same (the explorer's delete on a storage that keeps no trash,
	// the queue's, an agent's: Manager.dropGoneRows, aiOps.dropCacheRow).
	t.Run("a folder the catalogue has no row for", func(t *testing.T) {
		f := newFollowFixture(t)
		f.grant(t, "Team/Uncatalogued", true, model.GrantOwner)

		f.sy.DeleteRows(f.ctx, f.team, "Team/Uncatalogued")

		f.sy.Mkdir(f.ctx, f.team, "Team/Uncatalogued")
		f.requireLevel(t, f.ada, f.team, "Team/Uncatalogued", acl.LevelNone, "a new folder under the deleted one's name")
	})

	// A sub-folder put in the trash before its folder was deleted for good is
	// still restorable: the grants it took into the trash stay with it. The
	// folder's own go.
	t.Run("a grant something in the trash comes back with stays", func(t *testing.T) {
		f := newFollowFixture(t)
		f.file(t, f.team, "Team/Acme/sub/s.txt")
		f.file(t, f.team, "Team/Acme/a.txt")
		f.grant(t, "Team/Acme", true, model.GrantViewer)
		f.grant(t, "Team/Acme/sub", true, model.GrantEditor)
		f.sy.Trash(f.ctx, f.team, "Team/Acme/sub", trash.NewKey("sub"))

		f.sy.DeleteRows(f.ctx, f.team, "Team/Acme")

		grants, err := f.store.ListFileGrantsByStorage(f.ctx, f.team.ID)
		require.NoError(t, err)
		require.Len(t, grants, 1, "the folder's grant is still there: a new Team/Acme would get it")
		require.True(t, strings.HasPrefix(grants[0].PathPrefix, ".filex-trash/"),
			"the trashed sub-folder's grant stays with it in the trash, for its restore: %s", grants[0].PathPrefix)
		require.True(t, strings.HasSuffix(grants[0].PathPrefix, "__sub"), grants[0].PathPrefix)
	})
}
