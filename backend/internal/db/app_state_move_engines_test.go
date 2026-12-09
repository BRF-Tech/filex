package db_test

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

// Task #425: an app's per-file records (state_set, app_plugin_state) are
// keyed by the file's path, and up to 0.65.1 nothing ever re-keyed them. A
// renamed or moved file lost its records, and a new file made under the old
// name answered with them. These pin the store half on every engine: the
// records go where their file goes (app_state_move_sql.go).

// stateRecords answers every record in the table as "storage:rel=value",
// sorted, and checks on the way that each one is keyed where its path says:
// a record whose path_hash and rel disagree is found by neither state_get nor
// a move.
func stateRecords(t *testing.T, sqlDB *sql.DB, names map[int64]string) []string {
	t.Helper()
	rows, err := sqlDB.Query(`SELECT plugin_id, storage_id, path_hash, rel, value FROM app_plugin_state`)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var plugin, storageID int64
		var hash, rel, value string
		require.NoError(t, rows.Scan(&plugin, &storageID, &hash, &rel, &value))
		require.Equal(t, pathkey.Hash(storageID, "/"+rel), hash, "the record of %q is keyed on its path", rel)
		out = append(out, fmt.Sprintf("%s:%s=%s", names[storageID], rel, value))
	}
	require.NoError(t, rows.Err())
	sort.Strings(out)
	return out
}

// setState writes one record the way state_set does (wasmplugin stateKeyRel:
// the hash of "/"+rel, rel without the leading slash).
func setState(t *testing.T, store db.Store, plugin, storageID int64, rel, key, value string) {
	t.Helper()
	require.NoError(t, store.SetAppPluginState(context.Background(), plugin, storageID, pathkey.Hash(storageID, "/"+rel), rel, key, value))
}

// getState answers one record the way state_get reads it.
func getState(t *testing.T, store db.Store, plugin, storageID int64, rel, key string) (string, bool) {
	t.Helper()
	v, ok, err := store.GetAppPluginState(context.Background(), plugin, storageID, pathkey.Hash(storageID, "/"+rel), key)
	require.NoError(t, err)
	return v, ok
}

// TestAppStateFollowsAMoveOnEveryEngine: a rename or a move rewrites every
// app's records at and below the item, to another storage too, and whatever
// stood at the destination loses its records. The subtree is matched as a
// path, byte for byte: a sibling whose name only starts the same, differs in
// case (MySQL compares the column without regard to case), or would match a
// LIKE pattern (`_`) keeps its records.
func TestAppStateFollowsAMoveOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			mk := func(name string) *model.Storage {
				st, err := store.CreateStorage(ctx, &model.Storage{Name: name, Driver: "local", MountPath: "/" + name,
					ConfigJSON: []byte(`{"root":"/nowhere"}`), Enabled: true})
				require.NoError(t, err)
				return st
			}
			st, other := mk("team"), mk("other")
			names := map[int64]string{st.ID: "team", other.ID: "other"}

			setState(t, store, 7, st.ID, "Team/A_c", "status", "folder")
			setState(t, store, 7, st.ID, "Team/A_c/doc.txt", "status", "waiting")
			setState(t, store, 8, st.ID, "Team/A_c/doc.txt", "runs", "3")
			setState(t, store, 7, st.ID, "Team/A_c/sub/r.txt", "status", "signed")
			setState(t, store, 7, st.ID, "Team/A_c 2/x.txt", "status", "sibling")
			setState(t, store, 7, st.ID, "Team/ABc/f.txt", "status", "like")
			setState(t, store, 7, st.ID, "team/a_c/y.txt", "status", "case")
			setState(t, store, 7, other.ID, "Team/A_c/doc.txt", "status", "other storage")
			// Left on the destination by what stood there before.
			setState(t, store, 7, st.ID, "Archive/A_c/doc.txt", "status", "stale")
			setState(t, store, 9, st.ID, "Archive/A_c/old.txt", "status", "stale too")

			// No rename or move does these: nothing changes.
			for _, c := range [][2]string{{"", "Team/X"}, {"Team/A_c", ""}, {"Team/A_c", "/Team/A_c/"}, {"Team/A_c", "Team/A_c/in"}, {"Team/A_c/sub", "Team/A_c"}} {
				res, err := store.MoveAppPluginState(ctx, st.ID, c[0], st.ID, c[1])
				require.NoError(t, err)
				require.Zero(t, res.Moved+res.Dropped, "%q -> %q", c[0], c[1])
			}

			// The spellings a caller has (protocolsync's "/a/b", a trailing
			// slash) are all the same path.
			res, err := store.MoveAppPluginState(ctx, st.ID, "/Team/A_c", st.ID, "Archive/A_c/")
			require.NoError(t, err)
			require.Equal(t, db.AppStateMoved{Moved: 4, Dropped: 2}, res)
			require.Equal(t, []string{
				"other:Team/A_c/doc.txt=other storage",
				"team:Archive/A_c/doc.txt=3",
				"team:Archive/A_c/doc.txt=waiting",
				"team:Archive/A_c/sub/r.txt=signed",
				"team:Archive/A_c=folder",
				"team:Team/ABc/f.txt=like",
				"team:Team/A_c 2/x.txt=sibling",
				"team:team/a_c/y.txt=case",
			}, stateRecords(t, sqlDB, names))

			v, ok := getState(t, store, 7, st.ID, "Archive/A_c/doc.txt", "status")
			require.True(t, ok)
			require.Equal(t, "waiting", v, "state_get finds it at the new path")
			v, ok = getState(t, store, 8, st.ID, "Archive/A_c/doc.txt", "runs")
			require.True(t, ok)
			require.Equal(t, "3", v, "every app's records moved, not one app's")
			_, ok = getState(t, store, 7, st.ID, "Team/A_c/doc.txt", "status")
			require.False(t, ok, "a new file under the old path answers with nothing")
			_, ok = getState(t, store, 9, st.ID, "Archive/A_c/old.txt", "status")
			require.False(t, ok, "what stood at the destination is gone, and its records with it")

			// A file renamed on its own.
			res, err = store.MoveAppPluginState(ctx, st.ID, "Archive/A_c/doc.txt", st.ID, "Archive/A_c/doc (final).txt")
			require.NoError(t, err)
			require.Equal(t, db.AppStateMoved{Moved: 2}, res)

			// To another storage: the records go there, and replace what that
			// storage had at the destination.
			res, err = store.MoveAppPluginState(ctx, st.ID, "Archive/A_c", other.ID, "Team/A_c")
			require.NoError(t, err)
			require.Equal(t, db.AppStateMoved{Moved: 4, Dropped: 1}, res)
			v, ok = getState(t, store, 7, other.ID, "Team/A_c/doc (final).txt", "status")
			require.True(t, ok)
			require.Equal(t, "waiting", v)
			_, ok = getState(t, store, 7, st.ID, "Archive/A_c/doc (final).txt", "status")
			require.False(t, ok, "nothing is left on the storage it left")

			// A delete for good takes the records at the path and below, and
			// nothing beside it.
			gone, err := store.DeleteAppPluginStateUnder(ctx, other.ID, "/Team/A_c/")
			require.NoError(t, err)
			require.Equal(t, 4, gone)
			gone, err = store.DeleteAppPluginStateUnder(ctx, st.ID, "")
			require.NoError(t, err)
			require.Zero(t, gone, "never the storage root")
			require.Equal(t, []string{
				"team:Team/ABc/f.txt=like",
				"team:Team/A_c 2/x.txt=sibling",
				"team:team/a_c/y.txt=case",
			}, stateRecords(t, sqlDB, names))
		})
	}
}

// TestAppStateGoesIntoTheTrashAndBackOnEveryEngine: a delete into the trash
// (SoftDeleteAndRetag) carries the records at the item's path and below to
// its trash key, so a new item made at the old path starts with none; a
// restore brings them to wherever the item lands (trash.Service does it with
// MoveAppPluginState), a purge removes them (DeleteAppPluginStateUnder). A
// row deleted where it stood went outside filex, and keeps its records on its
// path, as its grants do.
func TestAppStateGoesIntoTheTrashAndBackOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			f := &trashFixture{t: t, ctx: context.Background(), store: drv.NewStore(sqlDB)}
			f.st = createEngineStorage(t, f.store)
			ctx, store, st := f.ctx, f.store, f.st
			names := map[int64]string{st.ID: "s"}

			a := f.node("/Team/A", model.NodeTypeDirectory, nil)
			sub := f.node("/Team/A/sub", model.NodeTypeDirectory, &a.ID)
			f.node("/Team/A/sub/f.txt", model.NodeTypeFile, &sub.ID)
			gone := f.node("/Team/A/gone.txt", model.NodeTypeFile, &a.ID)
			setState(t, store, 7, st.ID, "Team/A/sub", "status", "sub")
			setState(t, store, 7, st.ID, "Team/A/sub/f.txt", "status", "waiting")
			setState(t, store, 8, st.ID, "Team/A/sub/f.txt", "runs", "2")
			setState(t, store, 7, st.ID, "Team/A/gone.txt", "status", "vanished")
			setState(t, store, 7, st.ID, "Team/A/sub 2.txt", "status", "sibling")

			const subKey = ".filex-trash/1700000000-ab12__sub"
			f.toTrash(sub, "/"+subKey)
			require.NoError(t, store.SoftDeleteNode(ctx, gone.ID), "deleted where it stood: gone outside filex")
			require.Equal(t, []string{
				"s:" + subKey + "/f.txt=2",
				"s:" + subKey + "/f.txt=waiting",
				"s:" + subKey + "=sub",
				"s:Team/A/gone.txt=vanished",
				"s:Team/A/sub 2.txt=sibling",
			}, stateRecords(t, sqlDB, names), "the sub-folder's records went into the trash with it; the vanished one's stay")
			_, ok := getState(t, store, 7, st.ID, "Team/A/sub/f.txt", "status")
			require.False(t, ok, "a new file at the old path answers with nothing while the old one is in the trash")

			// Not a trash entry's root, or from inside the trash: no carry.
			store.AppStateIntoTrash(ctx, st.ID, "Team/A/sub 2.txt", subKey+"/inner")
			store.AppStateIntoTrash(ctx, st.ID, subKey+"/f.txt", ".filex-trash/1700000005-ff__f.txt")
			_, ok = getState(t, store, 7, st.ID, "Team/A/sub 2.txt", "status")
			require.True(t, ok)
			_, ok = getState(t, store, 7, st.ID, subKey+"/f.txt", "status")
			require.True(t, ok)

			// Restored under another name (where the restore lands is the
			// trash service's): the records go there.
			res, err := store.MoveAppPluginState(ctx, st.ID, "/"+subKey, st.ID, "Team/A/sub (2)")
			require.NoError(t, err)
			require.Equal(t, 3, res.Moved)
			v, ok := getState(t, store, 7, st.ID, "Team/A/sub (2)/f.txt", "status")
			require.True(t, ok)
			require.Equal(t, "waiting", v)

			// Another folder into the trash, then purged.
			c := f.node("/Team/C", model.NodeTypeDirectory, nil)
			f.node("/Team/C/y.txt", model.NodeTypeFile, &c.ID)
			setState(t, store, 7, st.ID, "Team/C/y.txt", "status", "c")
			const cKey = ".filex-trash/1700000001-cd34__C"
			f.toTrash(c, cKey)
			_, ok = getState(t, store, 7, st.ID, cKey+"/y.txt", "status")
			require.True(t, ok, "carried to the key, written without the leading slash")
			n, err := store.DeleteAppPluginStateUnder(ctx, st.ID, cKey)
			require.NoError(t, err)
			require.Equal(t, 1, n, "the purge of the entry takes what it holds")
			require.Equal(t, []string{
				"s:Team/A/gone.txt=vanished",
				"s:Team/A/sub (2)/f.txt=2",
				"s:Team/A/sub (2)/f.txt=waiting",
				"s:Team/A/sub (2)=sub",
				"s:Team/A/sub 2.txt=sibling",
			}, stateRecords(t, sqlDB, names))
		})
	}
}

// TestAppStateOfAnOlderVersionIsSettledOnEveryEngine: up to 0.65.1 a record
// stayed on the path its file had when it was written. The catalogue's half of
// the settling (SettleLegacyAppPluginState, once): a record of an item in the
// trash, written before it was deleted, goes to the item's trash key; one
// written there afterwards is about whatever was made there since, and stays;
// a record from before migration 00048 on a catalogued file gets its path.
// What is left where the catalogue has no live row is listed
// (UnplacedAppPluginState) for the storage to answer, and removed only where
// it says nothing stands (DropUnplacedAppPluginState) - never a record
// written after the pass began, never one a file has been catalogued at
// since. The storage root's records and the trash's are never listed.
func TestAppStateOfAnOlderVersionIsSettledOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			f := &trashFixture{t: t, ctx: context.Background(), store: drv.NewStore(sqlDB)}
			f.st = createEngineStorage(t, f.store)
			ctx, store, st := f.ctx, f.store, f.st
			names := map[int64]string{st.ID: "s"}
			exec := func(q string) {
				t.Helper()
				_, err := sqlDB.Exec(q)
				require.NoError(t, err, q)
			}

			f.node("/Docs/keep.txt", model.NodeTypeFile, nil)
			setState(t, store, 7, st.ID, "Docs/keep.txt", "status", "keep")
			// Written before migration 00048 kept the path beside the hash:
			// one on a file the catalogue has, one where no file stands.
			f.node("/Docs/Old/era.txt", model.NodeTypeFile, nil)
			setState(t, store, 7, st.ID, "Docs/Old/era.txt", "status", "old era")
			setState(t, store, 7, st.ID, "Docs/Old/gone.txt", "status", "old era, gone")
			exec(`UPDATE app_plugin_state SET rel='' WHERE value='old era' OR value='old era, gone'`)
			setState(t, store, 7, st.ID, "docs/keep.txt", "status", "case")
			setState(t, store, 7, st.ID, "", "status", "root")
			setState(t, store, 7, st.ID, ".filex-trash/1700000009-zz__T/a.txt", "status", "in the trash")
			setState(t, store, 7, st.ID, "Gone/old.txt", "status", "renamed away")
			setState(t, store, 8, st.ID, "Gone/old.txt", "runs", "2")
			moved := f.node("/Moved/x.txt", model.NodeTypeFile, nil)
			setState(t, store, 7, st.ID, "Moved/x.txt", "status", "deleted where it stood")
			require.NoError(t, store.SoftDeleteNode(ctx, moved.ID))

			l := f.node("/Team/L", model.NodeTypeDirectory, nil)
			f.node("/Team/L/in.txt", model.NodeTypeFile, &l.ID)
			setState(t, store, 7, st.ID, "Team/L", "status", "L")
			setState(t, store, 7, st.ID, "Team/L/in.txt", "status", "L-in")
			const lKey = ".filex-trash/1700000002-ef56__L"
			f.toTrash(l, "/"+lKey)
			// What 0.65.1 left: the entry's records on the path it came from.
			_, err := store.MoveAppPluginState(ctx, st.ID, lKey, st.ID, "Team/L")
			require.NoError(t, err)
			// A folder made at the old name since, with records of its own,
			// written after the delete.
			l2 := f.node("/Team/L", model.NodeTypeDirectory, nil)
			f.node("/Team/L/new.txt", model.NodeTypeFile, &l2.ID)
			setState(t, store, 8, st.ID, "Team/L", "status", "L-new")
			setState(t, store, 7, st.ID, "Team/L/new.txt", "status", "new")
			exec(fmt.Sprintf(`UPDATE nodes SET deleted_at='2026-01-02 00:00:00' WHERE id=%d`, l.ID))
			exec(`UPDATE app_plugin_state SET updated_at='2026-01-01 00:00:00'`)
			exec(`UPDATE app_plugin_state SET updated_at='2026-01-03 00:00:00' WHERE rel='Team/L/new.txt' OR value='L-new'`)

			res, err := store.SettleLegacyAppPluginState(ctx)
			require.NoError(t, err)
			require.Equal(t, db.AppStateSettled{Entries: 1, Carried: 2, Filled: 1}, res)
			res, err = store.SettleLegacyAppPluginState(ctx)
			require.NoError(t, err)
			require.Equal(t, db.AppStateSettled{Entries: 1}, res, "nothing left for the catalogue")

			// Given its path, the old record follows a move of its folder.
			_, err = store.MoveAppPluginState(ctx, st.ID, "Docs/Old", st.ID, "Archive/Old")
			require.NoError(t, err)
			_, ok := getState(t, store, 7, st.ID, "Archive/Old/era.txt", "status")
			require.True(t, ok)
			_, err = store.MoveAppPluginState(ctx, st.ID, "Archive/Old", st.ID, "Docs/Old")
			require.NoError(t, err)

			// What is left for the storage to answer, a page at a time, each
			// place once: no live row, outside the trash, off the root.
			var places []db.AppStatePlace
			after := ""
			for {
				page, err := store.UnplacedAppPluginState(ctx, st.ID, after, 2)
				require.NoError(t, err)
				places = append(places, page...)
				if len(page) < 2 {
					break
				}
				after = page[len(page)-1].Hash
			}
			byRel := map[string]int{}
			hashOf := map[string]string{}
			for _, pl := range places {
				byRel[pl.Rel] = pl.Records
				hashOf[pl.Rel] = pl.Hash
			}
			require.Equal(t, map[string]int{
				"":              1, // from before 00048, no catalogued file gave it a path
				"Gone/old.txt":  2,
				"Moved/x.txt":   1,
				"docs/keep.txt": 1,
			}, byRel)
			require.Equal(t, pathkey.Hash(st.ID, "/Docs/Old/gone.txt"), hashOf[""])
			n, err := store.CountUnplacedAppPluginState(ctx, st.ID, "")
			require.NoError(t, err)
			require.Equal(t, 5, n, "records, not places")
			other, err := store.UnplacedAppPluginState(ctx, st.ID+1000, "", 10)
			require.NoError(t, err)
			require.Empty(t, other, "one storage at a time")
			ids, err := store.AppPluginStateStorages(ctx)
			require.NoError(t, err)
			require.Equal(t, []int64{st.ID}, ids)

			// The storage said nothing stands at three of them; one of those
			// was written after the pass began, and one has had a file
			// catalogued at it since.
			exec(`UPDATE app_plugin_state SET updated_at='2026-01-05 00:00:00' WHERE value='case'`)
			f.node("/Moved/x.txt", model.NodeTypeFile, nil)
			began := time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC)
			gone, err := store.DropUnplacedAppPluginState(ctx, st.ID,
				[]string{hashOf["Gone/old.txt"], hashOf["docs/keep.txt"], hashOf["Moved/x.txt"], hashOf[""]}, began)
			require.NoError(t, err)
			require.Equal(t, 3, gone, "both of Gone/old.txt's and the one with no path")
			require.Equal(t, []string{
				"s:.filex-trash/1700000002-ef56__L/in.txt=L-in",
				"s:.filex-trash/1700000002-ef56__L=L",
				"s:.filex-trash/1700000009-zz__T/a.txt=in the trash",
				"s:=root",
				"s:Docs/Old/era.txt=old era",
				"s:Docs/keep.txt=keep",
				"s:Moved/x.txt=deleted where it stood",
				"s:Team/L/new.txt=new",
				"s:Team/L=L-new",
				"s:docs/keep.txt=case",
			}, stateRecords(t, sqlDB, names))
		})
	}
}

// TestDeleteStorageTakesItsAppStateOnEveryEngine (task #429): app_plugin_state
// has no foreign key to storages, so up to 0.66 deleting a storage left every
// app's records on it behind - its files', and those its trash entries carry.
// They go with the storage now, in the same transaction; another storage's
// stay.
func TestDeleteStorageTakesItsAppStateOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			mk := func(name string) *model.Storage {
				st, err := store.CreateStorage(ctx, &model.Storage{Name: name, Driver: "local", MountPath: "/" + name,
					ConfigJSON: []byte(`{"root":"/nowhere"}`), Enabled: true})
				require.NoError(t, err)
				return st
			}
			gone, kept := mk("gone"), mk("kept")
			names := map[int64]string{gone.ID: "gone", kept.ID: "kept"}

			setState(t, store, 7, gone.ID, "Board/plan.pdf", "status", "waiting")
			setState(t, store, 8, gone.ID, "Board/plan.pdf", "runs", "3")
			setState(t, store, 7, gone.ID, ".filex-trash/1700000000-old.txt", "status", "trashed")
			setState(t, store, 7, kept.ID, "Board/plan.pdf", "status", "signed")

			require.NoError(t, store.DeleteStorage(ctx, gone.ID))
			require.Equal(t, []string{"kept:Board/plan.pdf=signed"}, stateRecords(t, sqlDB, names))
			_, err := store.GetStorage(ctx, gone.ID)
			require.Error(t, err, "the storage's row is gone too")
		})
	}
}
