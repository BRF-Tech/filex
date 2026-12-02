package sync_test

// Issue #383: a row the catalogue finds by its path is put back under the
// folder its path is in.
//
// ⚠⚠ Measured on a live install (2026-12-02, read only). The catalogue finds a
// row by its PATH and never asked about its parent; the file manager, the
// folder sizes and the path lookups find rows by their PARENT. Three shapes
// had rows whose two disagree, every one on the storage and in search and
// missing from its folder in the file manager, pass after pass:
//
//   - 194 files bound to nine folder rows a 0.45.1 scan had deleted where they
//     stood (its listing came back short), while the next scan catalogued each
//     folder again as a new row: nine folders shown empty, and nine purges a
//     day refused with a warning;
//   - 248 files bound to a neighbouring live folder's row;
//   - 49 rows at the root with paths below it.
//
// These tests are written against the code before the fix, where every
// assertion on ParentID fails.

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

func parentOf(t *testing.T, store db.Store, id int64) *int64 {
	t.Helper()
	n, err := store.GetNode(context.Background(), id)
	require.NoError(t, err)
	require.Nil(t, n.DeletedAt, "row %d is deleted", id)
	return n.ParentID
}

// bindTo makes row n name parent as its own (nil: the root), path untouched:
// what an earlier version left behind.
func bindTo(t *testing.T, store db.Store, n *model.Node, parent *int64) {
	t.Helper()
	require.NoError(t, store.MoveNode(context.Background(), n.ID, parent, n.Name, n.Path, n.PathHash))
}

// The live install's shape, on an object store: the folder's row deleted where
// it stood, its files live under that row, and a new row for the folder at
// the same path. One pass puts the files in the folder the file manager
// shows, and the deleted row, with nothing under it, goes.
func TestSyncPutsFilesBackUnderTheFolderFoundAgain(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	st, _, bucket := objStorage(t, store)
	bucket.objs["dtc/playbooks/site.yml"] = []byte("a")
	bucket.objs["dtc/playbooks/hosts.yml"] = []byte("b")
	_, first := runSync(t, store, st)
	require.Equal(t, "ok", first.Status, first.Error)

	dtc := node(t, store, st.ID, "/dtc")
	held := node(t, store, st.ID, "/dtc/playbooks")
	site := node(t, store, st.ID, "/dtc/playbooks/site.yml")
	hosts := node(t, store, st.ID, "/dtc/playbooks/hosts.yml")
	require.NotNil(t, held)
	require.NoError(t, store.SoftDeleteNode(ctx, held.ID))
	twin, err := store.CreateNode(ctx, &model.Node{
		StorageID: st.ID, ParentID: &dtc.ID, Name: "playbooks", Path: "/dtc/playbooks",
		PathHash: pathkey.Hash(st.ID, "/dtc/playbooks"), StorageKey: "/dtc/playbooks", Type: model.NodeTypeDirectory,
	})
	require.NoError(t, err)
	stuck, err := store.ListHeldFolders(ctx, st.ID, 0)
	require.NoError(t, err)
	require.Len(t, stuck, 1, "precondition: the purge would keep the deleted folder")

	waitPastSecondBoundary()
	_, run := runSync(t, store, st)
	require.Equal(t, "ok", run.Status, run.Error)

	for _, f := range []*model.Node{site, hosts} {
		p := parentOf(t, store, f.ID)
		require.NotNil(t, p, "%s went to the root", f.Path)
		assert.Equal(t, twin.ID, *p, "%s still names the deleted folder: the file manager shows the folder empty", f.Path)
	}
	stuck, err = store.ListHeldFolders(ctx, st.ID, 0)
	require.NoError(t, err)
	assert.Empty(t, stuck, "nothing is held any more")
	_, err = store.GetNode(ctx, held.ID)
	assert.Error(t, err, "the deleted folder row, with nothing under it and no bytes of its own, is dropped")
	assert.Equal(t, []byte("a"), bucket.objs["dtc/playbooks/site.yml"], "the storage was not touched")
}

// A file bound to a neighbouring LIVE folder goes under the folder its path is
// in; so does a row at the root whose path is below it. Ids stay.
func TestSyncPutsRowsBoundToTheWrongFolderBackUnderTheirOwn(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	st, _, root := localStorage(t, store)
	writeUnder(t, root, "ss/2026-07-29/ekran-1.png", "x")
	writeUnder(t, root, "ss/2026-07-29/ekran-2.png", "y")
	writeUnder(t, root, "ss/other/z.txt", "z")
	_, first := runSync(t, store, st)
	require.Equal(t, "ok", first.Status, first.Error)

	day := node(t, store, st.ID, "/ss/2026-07-29")
	other := node(t, store, st.ID, "/ss/other")
	wrong := node(t, store, st.ID, "/ss/2026-07-29/ekran-1.png")
	atRoot := node(t, store, st.ID, "/ss/2026-07-29/ekran-2.png")
	bindTo(t, store, wrong, &other.ID)
	bindTo(t, store, atRoot, nil)

	waitPastSecondBoundary()
	_, run := runSync(t, store, st)
	require.Equal(t, "ok", run.Status, run.Error)

	for _, id := range []int64{wrong.ID, atRoot.ID} {
		p := parentOf(t, store, id)
		require.NotNil(t, p)
		assert.Equal(t, day.ID, *p)
	}
	kids, err := store.ListNodesByParent(ctx, st.ID, &day.ID)
	require.NoError(t, err)
	assert.Len(t, kids, 2, "the folder lists both of its files again")
	assert.Equal(t, wrong.ID, node(t, store, st.ID, "/ss/2026-07-29/ekran-1.png").ID, "the row kept its id")
}

// A rescan of one folder (and so the lazy catalogue's reconcile, the copy
// mirror: one per-entry rule, catalogueEntry) puts its rows back too.
func TestRescanFolderPutsItsRowsBackUnderIt(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	st, _, root := localStorage(t, store)
	writeUnder(t, root, "a/x.txt", "x")
	writeUnder(t, root, "b/y.txt", "y")
	w, first := runSync(t, store, st)
	require.Equal(t, "ok", first.Status, first.Error)
	a := node(t, store, st.ID, "/a")
	b := node(t, store, st.ID, "/b")
	x := node(t, store, st.ID, "/a/x.txt")
	bindTo(t, store, x, &b.ID)

	waitPastSecondBoundary()
	res, err := w.RescanFolder(ctx, st.ID, "/a")
	require.NoError(t, err)
	assert.Equal(t, 1, res.Updated, "the row put back counts as updated")
	p := parentOf(t, store, x.ID)
	require.NotNil(t, p)
	assert.Equal(t, a.ID, *p)
}

// A pass over a catalogue with nothing out of place changes nothing.
func TestSyncLeavesRowsInTheRightFolderAlone(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	st, _, root := localStorage(t, store)
	writeUnder(t, root, "a/x.txt", "x")
	_, first := runSync(t, store, st)
	require.Equal(t, "ok", first.Status, first.Error)

	waitPastSecondBoundary()
	_, run := runSync(t, store, st)
	require.Equal(t, "ok", run.Status, run.Error)
	assert.Zero(t, run.Updated, "nothing was out of place, nothing was written")
}

// withRepair writes the storage's own catalogue repair into its config, the
// way the storage form and the admin API do.
func withRepair(t *testing.T, store db.Store, st *model.Storage, mode string) {
	t.Helper()
	cfg := map[string]any{}
	require.NoError(t, json.Unmarshal(st.ConfigJSON, &cfg))
	cfg[storage.CatalogueRepairKey] = mode
	b, err := json.Marshal(cfg)
	require.NoError(t, err)
	st.ConfigJSON = b
	require.NoError(t, store.UpdateStorage(context.Background(), st))
}

// Catalogue repair `warn` (the storage's own setting): the scan leaves a row
// filed under another folder where it is and writes nothing for it.
func TestSyncWithCatalogueRepairWarnLeavesRowsWhereTheyAre(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	st, _, root := localStorage(t, store)
	writeUnder(t, root, "a/x.txt", "x")
	writeUnder(t, root, "b/y.txt", "y")
	_, first := runSync(t, store, st)
	require.Equal(t, "ok", first.Status, first.Error)
	b := node(t, store, st.ID, "/b")
	x := node(t, store, st.ID, "/a/x.txt")
	bindTo(t, store, x, &b.ID)
	withRepair(t, store, st, storage.CatalogueRepairWarn)

	waitPastSecondBoundary()
	_, run := runSync(t, store, st)
	require.Equal(t, "ok", run.Status, run.Error)
	assert.Zero(t, run.Updated, "warn only: nothing was written")
	p := parentOf(t, store, x.ID)
	require.NotNil(t, p)
	assert.Equal(t, b.ID, *p, "warn only: the row stays where it was")
}

// The live install's shape under `warn`: the deleted folder keeps its files,
// so it stays held and Admin -> Trash keeps listing it with Put back and Move
// to trash - the way out the operator chose instead of the scan's.
func TestSyncWithCatalogueRepairWarnKeepsTheFolderHeldForTheTrashPage(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	st, _, bucket := objStorage(t, store)
	bucket.objs["dtc/playbooks/site.yml"] = []byte("a")
	_, first := runSync(t, store, st)
	require.Equal(t, "ok", first.Status, first.Error)
	dtc := node(t, store, st.ID, "/dtc")
	held := node(t, store, st.ID, "/dtc/playbooks")
	site := node(t, store, st.ID, "/dtc/playbooks/site.yml")
	require.NoError(t, store.SoftDeleteNode(ctx, held.ID))
	_, err := store.CreateNode(ctx, &model.Node{
		StorageID: st.ID, ParentID: &dtc.ID, Name: "playbooks", Path: "/dtc/playbooks",
		PathHash: pathkey.Hash(st.ID, "/dtc/playbooks"), StorageKey: "/dtc/playbooks", Type: model.NodeTypeDirectory,
	})
	require.NoError(t, err)
	withRepair(t, store, st, storage.CatalogueRepairWarn)

	waitPastSecondBoundary()
	_, run := runSync(t, store, st)
	require.Equal(t, "ok", run.Status, run.Error)

	p := parentOf(t, store, site.ID)
	require.NotNil(t, p)
	assert.Equal(t, held.ID, *p, "warn only: the file still names the deleted folder")
	stuck, err := store.ListHeldFolders(ctx, st.ID, 0)
	require.NoError(t, err)
	require.Len(t, stuck, 1, "the folder stays held, so the trash page keeps listing it")
	assert.Equal(t, held.ID, stuck[0].ID)
}

// The server's default (FILEX_CATALOGUE_REPAIR) reaches a storage that states
// none of its own, and a storage's own value beats it.
//
// ⚠ Sets a process-wide default; restored on cleanup, and no test in this
// package runs in parallel.
func TestSyncCatalogueRepairServerDefaultAndTheStoragesOwn(t *testing.T) {
	t.Cleanup(func() { storage.SetCatalogueRepairDefault("") })
	require.True(t, storage.SetCatalogueRepairDefault(storage.CatalogueRepairWarn))

	_, store := dbtest.NewTestDB(t)
	st, _, root := localStorage(t, store)
	writeUnder(t, root, "a/x.txt", "x")
	writeUnder(t, root, "b/y.txt", "y")
	_, first := runSync(t, store, st)
	require.Equal(t, "ok", first.Status, first.Error)
	a := node(t, store, st.ID, "/a")
	b := node(t, store, st.ID, "/b")
	x := node(t, store, st.ID, "/a/x.txt")
	bindTo(t, store, x, &b.ID)

	waitPastSecondBoundary()
	_, run := runSync(t, store, st)
	require.Equal(t, "ok", run.Status, run.Error)
	p := parentOf(t, store, x.ID)
	require.NotNil(t, p)
	assert.Equal(t, b.ID, *p, "the server says warn and the storage says nothing: left")

	withRepair(t, store, st, storage.CatalogueRepairAutomatic)
	waitPastSecondBoundary()
	_, run = runSync(t, store, st)
	require.Equal(t, "ok", run.Status, run.Error)
	p = parentOf(t, store, x.ID)
	require.NotNil(t, p)
	assert.Equal(t, a.ID, *p, "the storage's own automatic beats the server's warn")
}
