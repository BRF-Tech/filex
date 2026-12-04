package acl_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/quotastore"
)

// A move to ANOTHER storage is a copy and a delete (ops' cross-storage move,
// the AI/MCP move between storages). Before 0.64 the grants stayed on the
// source path, and a new folder made there under the old name answered with
// them. Now they go with the source (protocolsync.GrantsLeave), each one
// written to the audit log, and none is given on the destination: whoever
// moved the item need not be allowed to give access on that storage
// (task #403). The source row's shares, comments and stars already went with
// the row.
func TestGrantsLeaveWithTheSourceOfAMoveToAnotherStorage(t *testing.T) {
	f := newFollowFixture(t)
	f.file(t, f.team, "Team/Delta/x.txt")
	f.file(t, f.team, "Team/Delta 2/y.txt")
	f.grant(t, "Team/Delta", true, model.GrantEditor)
	f.grant(t, "Team/Delta 2", true, model.GrantViewer)
	f.groupGrant(t, "Team/Delta", model.GrantViewer)

	// What the queue does once the bytes are on the far side: the copy's rows
	// on the destination, then the source's grants, then its rows (DeleteRows
	// finds no grant left to remove as a purge: the log says where they went).
	f.file(t, f.other, "Delta/x.txt")
	mover, err := f.store.CreateUser(f.ctx, "mover@example.test", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	f.sy.GrantsLeave(quotastore.WithActor(f.ctx, mover.ID), f.team, "Team/Delta", f.other.ID, "Delta")
	f.sy.DeleteRows(f.ctx, f.team, "Team/Delta")

	f.sy.Mkdir(f.ctx, f.team, "Team/Delta")
	f.file(t, f.team, "Team/Delta/new.txt")
	f.requireLevel(t, f.ada, f.team, "Team/Delta/new.txt", acl.LevelNone, "a new folder under the old name on the source")
	f.requireLevel(t, f.cem, f.team, "Team/Delta", acl.LevelNone, "the same, for the group")
	f.requireLevel(t, f.ada, f.other, "Delta/x.txt", acl.LevelNone, "nothing is given on the destination")
	f.requireLevel(t, f.ada, f.team, "Team/Delta 2/y.txt", acl.LevelViewer, "a sibling whose name only starts the same")

	entries, err := f.store.ListAuditRecent(f.ctx, 20)
	require.NoError(t, err)
	var person, group int
	for _, e := range entries {
		switch e.Action {
		case "grants.delete":
			person++
			require.Equal(t, "grant", e.TargetType)
			require.EqualValues(t, f.ada.ID, e.Metadata["user_id"])
		case "group_grant.delete":
			group++
			require.Equal(t, "group_grant", e.TargetType)
			require.EqualValues(t, f.crew.ID, e.Metadata["group_id"])
		default:
			continue
		}
		require.NotNil(t, e.UserID, "the person the move was done for")
		require.Equal(t, mover.ID, *e.UserID)
		require.Equal(t, "Team/Delta", e.Metadata["path"])
		require.Equal(t, "moved_to_another_storage", e.Metadata["reason"])
		require.EqualValues(t, f.other.ID, e.Metadata["to_storage_id"])
		require.Equal(t, "Delta", e.Metadata["to_path"])
	}
	require.Equal(t, 1, person, "the person's grant is in the audit log")
	require.Equal(t, 1, group, "the group's grant is in the audit log")
}

// A grant a moved one replaced (its holder had one where the item landed) is
// a grant removed, and is written to the audit log too.
func TestAGrantAMoveReplacesIsAudited(t *testing.T) {
	f := newFollowFixture(t)
	f.file(t, f.team, "Team/Acme/plan.txt")
	f.grant(t, "Team/Acme", true, model.GrantViewer)
	f.grant(t, "Archive/Acme", true, model.GrantOwner)

	f.sy.MoveRows(f.ctx, f.team, "Team/Acme", "Archive/Acme")

	f.requireLevel(t, f.ada, f.team, "Archive/Acme/plan.txt", acl.LevelViewer, "the item brings the access it had")
	entries, err := f.store.ListAuditRecent(f.ctx, 20)
	require.NoError(t, err)
	var found bool
	for _, e := range entries {
		if e.Action != "grants.delete" {
			continue
		}
		found = true
		require.Equal(t, "replaced_by_moved_grant", e.Metadata["reason"])
		require.Equal(t, "Archive/Acme", e.Metadata["path"])
		require.Equal(t, model.GrantOwner, e.Metadata["level"])
	}
	require.True(t, found, "the replaced grant is in the audit log")
}
