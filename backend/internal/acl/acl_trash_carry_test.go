package acl_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/trash"
)

// Task #403, the trash: up to 0.63 a delete into the trash left the item's
// grants on the path it came from, for the restore. Until the purge, a folder
// made under the same name answered with them: the people the deleted folder
// had been given to were let into the new one. Now the grants go into the
// trash with the item and come back with it.

// trashed puts rel in the team storage's trash, bytes and rows, the way every
// delete surface does (protocolsync.Discard), and answers its trash entry.
func (f *followFixture) trashed(t *testing.T, svc *trash.Service, rel string) int64 {
	t.Helper()
	out, err := f.sy.Discard(f.ctx, f.team, f.drv, rel)
	require.NoError(t, err)
	require.True(t, out.Trashed, "%s went to the trash", rel)
	return f.entry(t, svc, rel)
}

// entry answers the trash entry that came from rel.
func (f *followFixture) entry(t *testing.T, svc *trash.Service, rel string) int64 {
	t.Helper()
	entries, _, err := svc.List(f.ctx, &f.team.ID, 50, 0)
	require.NoError(t, err)
	for _, e := range entries {
		if strings.Trim(e.Path, "/") == rel {
			return e.ID
		}
	}
	t.Fatalf("no trash entry for %s", rel)
	return 0
}

// onDisk writes rel's bytes on the team storage and catalogues them.
func (f *followFixture) onDisk(t *testing.T, rel string) {
	t.Helper()
	require.NoError(t, f.drv.(storage.Writer).Write(f.ctx, rel, strings.NewReader("abc"), 3))
	f.file(t, f.team, rel)
}

func TestATrashedItemsGrantsGoIntoTheTrashWithIt(t *testing.T) {
	t.Run("a new folder under the name of one in the trash gets none of its grants", func(t *testing.T) {
		f := newFollowFixture(t)
		svc := trash.New(f.store, f.resolve, nil)
		f.onDisk(t, "Team/Acme/plan.txt")
		f.onDisk(t, "Team/Acme 2/keep.txt")
		f.grant(t, "Team/Acme", true, model.GrantEditor)
		f.grant(t, "Team/Acme 2", true, model.GrantViewer)
		f.groupGrant(t, "Team/Acme", model.GrantViewer)

		f.trashed(t, svc, "Team/Acme")

		f.onDisk(t, "Team/Acme/salaries.xlsx")
		f.requireLevel(t, f.ada, f.team, "Team/Acme/salaries.xlsx", acl.LevelNone, "a new folder under the name of one in the trash")
		f.requireLevel(t, f.cem, f.team, "Team/Acme", acl.LevelNone, "the same, for the group")
		f.requireLevel(t, f.ada, f.team, "Team/Acme 2/keep.txt", acl.LevelViewer, "a sibling whose name only starts the same")
	})

	// Pins what was already right: the grants come back with the item.
	t.Run("a folder restored from the trash has its access back", func(t *testing.T) {
		f := newFollowFixture(t)
		svc := trash.New(f.store, f.resolve, nil)
		f.onDisk(t, "Team/Acme/sub/plan.txt")
		f.grant(t, "Team/Acme", true, model.GrantEditor)
		f.grant(t, "Team/Acme/sub/plan.txt", false, model.GrantOwner)
		f.groupGrant(t, "Team/Acme", model.GrantViewer)

		id := f.trashed(t, svc, "Team/Acme")
		require.NoError(t, svc.Restore(f.ctx, id))

		f.requireLevel(t, f.ada, f.team, "Team/Acme", acl.LevelEditor, "restored")
		f.requireLevel(t, f.ada, f.team, "Team/Acme/sub/plan.txt", acl.LevelOwner, "a file grant inside it, restored")
		f.requireLevel(t, f.cem, f.team, "Team/Acme", acl.LevelViewer, "restored, for the group")
	})

	// The trash lists what was in a deleted folder as entries of their own,
	// and a person may restore one of them alone. It comes back reaching who
	// it reached through the folder; the folder's grants stay with the folder,
	// so nothing else made at the old path is reached through them.
	t.Run("a file restored on its own out of a folder in the trash keeps the folder's access", func(t *testing.T) {
		f := newFollowFixture(t)
		svc := trash.New(f.store, f.resolve, nil)
		f.onDisk(t, "Team/Acme/sub/report.pdf")
		f.onDisk(t, "Team/Acme/a.txt")
		f.grant(t, "Team/Acme", true, model.GrantEditor)
		f.groupGrant(t, "Team/Acme", model.GrantViewer)
		f.trashed(t, svc, "Team/Acme")

		require.NoError(t, svc.Restore(f.ctx, f.entry(t, svc, "Team/Acme/sub/report.pdf")))

		f.requireLevel(t, f.ada, f.team, "Team/Acme/sub/report.pdf", acl.LevelEditor, "the restored file")
		f.requireLevel(t, f.cem, f.team, "Team/Acme/sub/report.pdf", acl.LevelViewer, "the restored file, for the group")
		f.onDisk(t, "Team/Acme/new.txt")
		f.requireLevel(t, f.ada, f.team, "Team/Acme/new.txt", acl.LevelNone, "a new file where the folder was")
	})
}
