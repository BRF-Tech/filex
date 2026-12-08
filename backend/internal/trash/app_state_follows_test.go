package trash_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
	"github.com/brf-tech/filex/backend/internal/trash"
)

// Task #425: an app's per-file records (state_set) go where their file goes.
// The page about them promised it ("they move and vanish with it",
// docs/PLUGIN-KIT.md); up to 0.65.1 nothing moved them. A renamed or moved
// file lost its records, and a new file made under the old name - after a
// rename, a move, a delete into the trash or a delete for good - answered
// with the old one's: "waiting for your signature" on a document nobody asked
// to sign, another person's to-do on a file of yours.
//
// These run the paths every surface ends in: protocolsync.MoveRows (the
// explorer, the queue, WebDAV, SFTP, FTPS, NFS, the AI/MCP tools), Discard and
// TrashRows (every delete into the trash), DeleteRows (every delete for good),
// AppStateLeave (a move to another storage), and the trash's restore and
// purge.

type stateRig struct {
	ctx   context.Context
	db    *sql.DB
	store db.Store
	sy    *protocolsync.Syncer
	svc   *trash.Service
	drv   storage.Driver
	team  *model.Storage
	other *model.Storage
}

func newStateRig(t *testing.T) *stateRig {
	t.Helper()
	ctx := context.Background()
	sqlDB, store := dbtest.NewTestDB(t)
	root := t.TempDir()
	drv := &local.Driver{}
	require.NoError(t, drv.Init(ctx, map[string]any{"root": root}))
	mk := func(name, root string) *model.Storage {
		st, err := store.CreateStorage(ctx, &model.Storage{Name: name, Driver: "local", MountPath: "/" + name,
			ConfigJSON: []byte(`{"root":"` + strings.ReplaceAll(root, `\`, `\\`) + `"}`), Enabled: true})
		require.NoError(t, err)
		return st
	}
	r := &stateRig{ctx: ctx, db: sqlDB, store: store, sy: protocolsync.New(store, nil, nil, "test"), drv: drv,
		team: mk("team", root), other: mk("other", "/nowhere")}
	r.svc = trash.New(store, func(id int64) (storage.Driver, error) {
		if id == r.team.ID {
			return drv, nil
		}
		return nil, errors.New("no driver for this storage")
	}, nil)
	return r
}

// onDisk writes rel's bytes on the team storage and catalogues them.
func (r *stateRig) onDisk(t *testing.T, rel string) {
	t.Helper()
	require.NoError(t, r.drv.(storage.Writer).Write(r.ctx, rel, strings.NewReader("abc"), 3))
	require.True(t, r.sy.Write(r.ctx, r.team, rel, 3, "text/plain"))
}

// set writes a record the way state_set does (wasmplugin stateKeyRel).
func (r *stateRig) set(t *testing.T, st *model.Storage, rel, value string) {
	t.Helper()
	require.NoError(t, r.store.SetAppPluginState(r.ctx, 7, st.ID, pathkey.Hash(st.ID, "/"+rel), rel, "status", value))
}

// get reads a record the way state_get does.
func (r *stateRig) get(t *testing.T, st *model.Storage, rel string) string {
	t.Helper()
	v, ok, err := r.store.GetAppPluginState(r.ctx, 7, st.ID, pathkey.Hash(st.ID, "/"+rel), "status")
	require.NoError(t, err)
	if !ok {
		return "(none)"
	}
	return v
}

// count answers how many records the table holds, the trash's included.
func (r *stateRig) count(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, r.db.QueryRow(`SELECT COUNT(*) FROM app_plugin_state`).Scan(&n))
	return n
}

// trashed puts rel in the team storage's trash, bytes and rows, the way every
// delete surface does, and answers its trash entry.
func (r *stateRig) trashed(t *testing.T, rel string) int64 {
	t.Helper()
	out, err := r.sy.Discard(r.ctx, r.team, r.drv, rel)
	require.NoError(t, err)
	require.True(t, out.Trashed, "%s went to the trash", rel)
	entries, _, err := r.svc.List(r.ctx, &r.team.ID, 50, 0)
	require.NoError(t, err)
	for _, e := range entries {
		if strings.Trim(e.Path, "/") == rel {
			return e.ID
		}
	}
	t.Fatalf("no trash entry for %s", rel)
	return 0
}

func TestAnAppsRecordsGoWhereTheFileGoes(t *testing.T) {
	t.Run("a renamed file keeps its records and a new file under the old name has none", func(t *testing.T) {
		r := newStateRig(t)
		r.onDisk(t, "Docs/contract.pdf")
		r.set(t, r.team, "Docs/contract.pdf", "waiting for a signature")

		r.sy.MoveRows(r.ctx, r.team, "Docs/contract.pdf", "Docs/contract (signed).pdf")

		require.Equal(t, "waiting for a signature", r.get(t, r.team, "Docs/contract (signed).pdf"), "the record went with the file")
		r.onDisk(t, "Docs/contract.pdf")
		require.Equal(t, "(none)", r.get(t, r.team, "Docs/contract.pdf"), "a new file under the old name starts with nothing")
	})

	t.Run("a moved folder carries its children's records, and nothing beside it", func(t *testing.T) {
		r := newStateRig(t)
		r.onDisk(t, "Team/Acme/a.txt")
		r.onDisk(t, "Team/Acme/sub/b.txt")
		r.onDisk(t, "Team/Acme 2/c.txt")
		r.set(t, r.team, "Team/Acme", "folder")
		r.set(t, r.team, "Team/Acme/a.txt", "a")
		r.set(t, r.team, "Team/Acme/sub/b.txt", "b")
		r.set(t, r.team, "Team/Acme 2/c.txt", "sibling")

		r.sy.MoveRows(r.ctx, r.team, "Team/Acme", "Archive/Acme")

		require.Equal(t, "folder", r.get(t, r.team, "Archive/Acme"))
		require.Equal(t, "a", r.get(t, r.team, "Archive/Acme/a.txt"))
		require.Equal(t, "b", r.get(t, r.team, "Archive/Acme/sub/b.txt"))
		require.Equal(t, "sibling", r.get(t, r.team, "Team/Acme 2/c.txt"), "a sibling whose name only starts the same")
		r.onDisk(t, "Team/Acme/a.txt")
		require.Equal(t, "(none)", r.get(t, r.team, "Team/Acme/a.txt"), "a new folder under the old name")
		require.Equal(t, "(none)", r.get(t, r.team, "Team/Acme"))
	})

	// A folder nobody has browsed has no catalogue row, and its bytes have
	// moved all the same: the records follow the path, not the row.
	t.Run("the records follow a folder the catalogue has no row for", func(t *testing.T) {
		r := newStateRig(t)
		r.set(t, r.team, "Team/Uncatalogued/x.txt", "x")

		require.False(t, r.sy.MoveRows(r.ctx, r.team, "Team/Uncatalogued", "Team/Elsewhere"), "no row moved")

		require.Equal(t, "x", r.get(t, r.team, "Team/Elsewhere/x.txt"))
		require.Equal(t, "(none)", r.get(t, r.team, "Team/Uncatalogued/x.txt"))
	})

	t.Run("a move replaces what stood at the destination", func(t *testing.T) {
		r := newStateRig(t)
		r.onDisk(t, "In/new.txt")
		r.set(t, r.team, "In/new.txt", "new")
		r.set(t, r.team, "Out/new.txt", "what a protocol's rename replaced")

		r.sy.MoveRows(r.ctx, r.team, "In/new.txt", "Out/new.txt")

		require.Equal(t, "new", r.get(t, r.team, "Out/new.txt"))
		require.Equal(t, 1, r.count(t))
	})

	t.Run("a delete for good removes the records", func(t *testing.T) {
		r := newStateRig(t)
		r.onDisk(t, "Team/Acme/a.txt")
		r.onDisk(t, "Team/Acme 2/c.txt")
		r.set(t, r.team, "Team/Acme", "folder")
		r.set(t, r.team, "Team/Acme/a.txt", "a")
		r.set(t, r.team, "Team/Acme 2/c.txt", "sibling")

		r.sy.DeleteRows(r.ctx, r.team, "Team/Acme")

		r.onDisk(t, "Team/Acme/a.txt")
		require.Equal(t, "(none)", r.get(t, r.team, "Team/Acme/a.txt"), "a new file under the deleted one's name")
		require.Equal(t, "(none)", r.get(t, r.team, "Team/Acme"))
		require.Equal(t, "sibling", r.get(t, r.team, "Team/Acme 2/c.txt"))
		require.Equal(t, 1, r.count(t), "nothing of the deleted folder is kept anywhere")
	})

	t.Run("a trashed folder takes its records into the trash and the restore brings them back", func(t *testing.T) {
		r := newStateRig(t)
		r.onDisk(t, "Team/Acme/plan.txt")
		r.set(t, r.team, "Team/Acme", "folder")
		r.set(t, r.team, "Team/Acme/plan.txt", "approved")

		id := r.trashed(t, "Team/Acme")
		require.Equal(t, "(none)", r.get(t, r.team, "Team/Acme/plan.txt"), "nothing answers at the old path while it is in the trash")
		require.Equal(t, 2, r.count(t), "kept, in the trash, for the restore")

		require.NoError(t, r.svc.Restore(r.ctx, id))
		require.Equal(t, "approved", r.get(t, r.team, "Team/Acme/plan.txt"), "back with the item")
		require.Equal(t, "folder", r.get(t, r.team, "Team/Acme"))
		require.Equal(t, 2, r.count(t))
	})

	t.Run("a purged entry takes its records and a new folder under its name gets none", func(t *testing.T) {
		r := newStateRig(t)
		r.onDisk(t, "Team/Acme/plan.txt")
		r.set(t, r.team, "Team/Acme/plan.txt", "approved")

		id := r.trashed(t, "Team/Acme")
		require.NoError(t, r.svc.PurgeOne(r.ctx, id))

		r.onDisk(t, "Team/Acme/plan.txt")
		require.Equal(t, "(none)", r.get(t, r.team, "Team/Acme/plan.txt"))
		require.Zero(t, r.count(t), "nothing is left in the trash either")
	})

	// A file a scan never reached has no row for SoftDeleteAndRetag to retag;
	// its bytes are in the trash all the same.
	t.Run("an item trashed without a catalogue row still takes its records along", func(t *testing.T) {
		r := newStateRig(t)
		r.set(t, r.team, "Loose/x.txt", "x")
		const key = ".filex-trash/1700000000-aa11__x.txt"

		_, retagged := r.sy.TrashRows(r.ctx, r.team, "Loose/x.txt", key)
		require.False(t, retagged, "no row to retag")

		require.Equal(t, "(none)", r.get(t, r.team, "Loose/x.txt"))
		require.Equal(t, "x", r.get(t, r.team, key), "on the trash key")
	})

	t.Run("a move to another storage carries the records there", func(t *testing.T) {
		r := newStateRig(t)
		r.onDisk(t, "Team/Acme/a.txt")
		r.set(t, r.team, "Team/Acme/a.txt", "a")

		r.sy.AppStateLeave(r.ctx, r.team, "Team/Acme", r.other.ID, "In/Acme")

		require.Equal(t, "a", r.get(t, r.other, "In/Acme/a.txt"))
		require.Equal(t, "(none)", r.get(t, r.team, "Team/Acme/a.txt"))
	})
}
