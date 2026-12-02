package trash_test

// Issue #383: the deleted folders the purge keeps.
//
// ⚠⚠ Measured on a live install (2026-12-02, read only): nine folder rows on
// one object store were soft-deleted WHERE THEY STOOD in one scan of 0.45.1
// (its listing came back short; the folders had no Stat of their own then,
// the files had and passed it), 194 files stayed live under them, and the
// next scan catalogued each folder again as a NEW row. The files kept naming
// the deleted rows as their parent - the scan finds a row by its path and
// never asked about its parent - so the file manager, which lists by parent,
// showed nine empty folders. From the day their retention ran out, the daily
// purge refused each one (#104's guard, rightly) and logged it as a WARN with
// an `err`: nine events a day in the error tracker, and no screen that showed
// an administrator anything or offered a way out.

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/trash"
)

// heldLogs keeps every slog record so a test can assert on the level - what
// the error tracker keys on (observability: WARN and ERROR with an error
// attribute become events, INFO never does).
type heldLogs struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *heldLogs) Enabled(context.Context, slog.Level) bool { return true }
func (h *heldLogs) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}
func (h *heldLogs) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *heldLogs) WithGroup(string) slog.Handler      { return h }

func (h *heldLogs) at(level slog.Level) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, r := range h.records {
		if r.Level >= level {
			out = append(out, r.Message)
		}
	}
	return out
}

func (h *heldLogs) messages(level slog.Level, part string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, r := range h.records {
		if r.Level == level && strings.Contains(r.Message, part) {
			out = append(out, r.Message)
		}
	}
	return out
}

func captureHeldLogs(t *testing.T) *heldLogs {
	t.Helper()
	h := &heldLogs{}
	prev := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return h
}

// liveInstallShape builds what the live install had, under /dtc: folder
// /dtc/playbooks deleted where it stood, two files live under the deleted
// row and on the disk, and the folder's NEW row at the same path (the next
// scan's), with nothing under it.
func (r *purgeRig) liveInstallShape(t *testing.T) (parent, held, twin *model.Node, files []*model.Node) {
	t.Helper()
	ctx := context.Background()
	parent = r.row(t, "/dtc", model.NodeTypeDirectory)
	held = r.child(t, parent, "/dtc/playbooks", model.NodeTypeDirectory)
	files = []*model.Node{
		r.child(t, held, "/dtc/playbooks/site.yml", model.NodeTypeFile),
		r.child(t, held, "/dtc/playbooks/hosts.yml", model.NodeTypeFile),
	}
	r.write(t, "dtc/playbooks/site.yml", "nobody deleted me")
	r.write(t, "dtc/playbooks/hosts.yml", "nor me")
	require.NoError(t, r.store.SoftDeleteNode(ctx, held.ID))
	twin = r.child(t, parent, "/dtc/playbooks", model.NodeTypeDirectory)
	return parent, held, twin, files
}

func liveIDs(t *testing.T, r *purgeRig, parent *int64) []int64 {
	t.Helper()
	kids, err := r.store.ListNodesByParent(context.Background(), r.sid, parent)
	require.NoError(t, err)
	ids := make([]int64, 0, len(kids))
	for _, k := range kids {
		ids = append(ids, k.ID)
	}
	return ids
}

// The purge keeps the folder, counts it as held (and failed, as before), and
// says so ONCE per run at INFO - never a WARN, which the error tracker files.
func TestHeld_PurgeKeepsTheFolderAndSaysItOnceAtInfo(t *testing.T) {
	logs := captureHeldLogs(t)
	r := newPurgeRig(t)
	ctx := context.Background()
	_, held, _, files := r.liveInstallShape(t)
	// A second held folder: still one line for the run.
	other := r.row(t, "/fish", model.NodeTypeDirectory)
	cv := r.child(t, other, "/fish/cv", model.NodeTypeDirectory)
	r.child(t, cv, "/fish/cv/.keepdir", model.NodeTypeFile)
	require.NoError(t, r.store.SoftDeleteNode(ctx, cv.ID))

	res, err := r.svc.EmptyOlderThan(ctx, 0, r.sid)
	require.NoError(t, err)

	assert.Equal(t, 2, res.Held)
	assert.Equal(t, 2, res.Failed, "a held folder was not purged, and still counts as failed")
	for _, id := range []int64{held.ID, cv.ID, files[0].ID, files[1].ID} {
		_, err := r.store.GetNode(ctx, id)
		assert.NoError(t, err, "row %d went", id)
	}
	assert.Empty(t, logs.at(slog.LevelWarn), "a held folder is not a WARN: the error tracker took one event per folder per day")
	assert.Len(t, logs.messages(slog.LevelInfo, "kept folders"), 1, "one INFO line for the run, naming the held folders")
}

// HeldFolders lists the live install's shape: where the folder was, how many
// live rows are under it, deleted where it stood, and the folder found again.
func TestHeld_HeldFoldersListsTheLiveInstallShape(t *testing.T) {
	r := newPurgeRig(t)
	ctx := context.Background()
	_, held, twin, _ := r.liveInstallShape(t)
	r.child(t, twin, "/dtc/playbooks/new.yml", model.NodeTypeFile)

	got, err := r.svc.HeldFolders(ctx, nil, 0)
	require.NoError(t, err)
	require.Len(t, got, 1)
	e := got[0]
	assert.Equal(t, held.ID, e.ID)
	assert.Equal(t, r.sid, e.StorageID)
	assert.Equal(t, "s", e.StorageName)
	assert.Equal(t, "/dtc/playbooks", e.Path)
	assert.Equal(t, 2, e.LiveRows)
	assert.False(t, e.InTrash, "deleted where it stood")
	require.NotNil(t, e.ReplacedBy)
	assert.Equal(t, twin.ID, *e.ReplacedBy)
	assert.Equal(t, 1, e.ReplacedRows, "what the folder found again holds itself: a delete of the path takes it too")

	// Outside the caller's reach: nothing.
	none, err := r.svc.HeldFolders(ctx, []int64{r.sid + 1000}, 0)
	require.NoError(t, err)
	assert.Empty(t, none)
}

// Put back, with the folder found again: the live rows move under it - only
// their parent changes - the held row is left alone, and the next purge takes
// it without touching the files on the disk at its path.
func TestHeld_ReattachMovesTheRowsUnderTheFolderFoundAgain(t *testing.T) {
	r := newPurgeRig(t)
	ctx := context.Background()
	_, held, twin, files := r.liveInstallShape(t)

	res, err := r.svc.Reattach(ctx, held.ID)
	require.NoError(t, err)
	assert.Equal(t, trash.ReattachResult{FolderID: twin.ID, Moved: 2}, res)

	assert.ElementsMatch(t, []int64{files[0].ID, files[1].ID}, liveIDs(t, r, &twin.ID),
		"the file manager lists the folder by parent: the files are in it now")
	for _, f := range files {
		got, err := r.store.GetNode(ctx, f.ID)
		require.NoError(t, err)
		assert.Nil(t, got.DeletedAt)
		assert.Equal(t, f.Path, got.Path, "a reattach changes no path")
		assert.Equal(t, f.PathHash, got.PathHash)
	}
	h, err := r.store.GetNode(ctx, held.ID)
	require.NoError(t, err)
	assert.NotNil(t, h.DeletedAt, "the held row is left as it was")

	none, err := r.svc.HeldFolders(ctx, nil, 0)
	require.NoError(t, err)
	assert.Empty(t, none, "nothing is held any more")

	res2, err := r.svc.EmptyOlderThan(ctx, 0, r.sid)
	require.NoError(t, err)
	assert.Zero(t, res2.Held)
	_, err = r.store.GetNode(ctx, held.ID)
	assert.Error(t, err, "with nothing under it, the held row is purged")
	for _, f := range files {
		_, err := r.store.GetNode(ctx, f.ID)
		assert.NoError(t, err, "the purge of the old row took a file with it")
	}
	assert.True(t, r.exists("dtc/playbooks/site.yml"), "the purge of a row deleted where it stood deleted the live folder's files")
	assert.True(t, r.exists("dtc/playbooks/hosts.yml"))
}

// A live row under the held folder whose path names ANOTHER live folder goes
// under that one; one whose path names no live folder stays (Skipped).
func TestHeld_ReattachFollowsEachRowsOwnPath(t *testing.T) {
	r := newPurgeRig(t)
	ctx := context.Background()
	parent, held, twin, _ := r.liveInstallShape(t)
	roles := r.child(t, parent, "/dtc/roles", model.NodeTypeDirectory)
	// Rows bound to the held folder whose paths are not under it: the shape
	// the live install also had (rows bound to a neighbouring folder's row).
	stray := r.child(t, held, "/dtc/roles/main.yml", model.NodeTypeFile)
	orphan := r.child(t, held, "/nowhere/x.txt", model.NodeTypeFile)

	res, err := r.svc.Reattach(ctx, held.ID)
	require.NoError(t, err)
	assert.Equal(t, twin.ID, res.FolderID)
	assert.Equal(t, 3, res.Moved)
	assert.Equal(t, 1, res.Skipped)

	assert.Contains(t, liveIDs(t, r, &roles.ID), stray.ID, "a row goes under the folder its own path names")
	o, err := r.store.GetNode(ctx, orphan.ID)
	require.NoError(t, err)
	require.NotNil(t, o.ParentID)
	assert.Equal(t, held.ID, *o.ParentID, "a row whose folder is not catalogued stays where it was")
}

// Put back, with NO folder found again: the folder deleted where it stood
// comes back - that row alone. A row under its path that the scan deleted
// because its file IS gone stays deleted (RestoreNodeAt would have revived it
// with the trash's subtree rule).
func TestHeld_ReattachRevivesTheFolderRowAloneWhenNothingStandsThere(t *testing.T) {
	r := newPurgeRig(t)
	ctx := context.Background()
	parent := r.row(t, "/dtc", model.NodeTypeDirectory)
	held := r.child(t, parent, "/dtc/toplanti", model.NodeTypeDirectory)
	live := r.child(t, held, "/dtc/toplanti/kayit.txt", model.NodeTypeFile)
	gone := r.child(t, held, "/dtc/toplanti/gitti.txt", model.NodeTypeFile)
	r.write(t, "dtc/toplanti/kayit.txt", "here")
	require.NoError(t, r.store.SoftDeleteNode(ctx, gone.ID))
	require.NoError(t, r.store.SoftDeleteNode(ctx, held.ID))

	res, err := r.svc.Reattach(ctx, held.ID)
	require.NoError(t, err)
	assert.Equal(t, trash.ReattachResult{FolderID: held.ID, Revived: true}, res)

	h, err := r.store.GetNode(ctx, held.ID)
	require.NoError(t, err)
	assert.Nil(t, h.DeletedAt, "the folder is back")
	require.NotNil(t, h.ParentID)
	assert.Equal(t, parent.ID, *h.ParentID)
	assert.Contains(t, liveIDs(t, r, &held.ID), live.ID)
	g, err := r.store.GetNode(ctx, gone.ID)
	require.NoError(t, err)
	assert.NotNil(t, g.DeletedAt, "a row whose file is gone was revived with the folder")
}

// The folder's own parent is the live folder its path names, whatever row it
// named before: here the parent's row was itself found again as a new one.
func TestHeld_ReattachRehomesARevivedFolderUnderTheLiveParent(t *testing.T) {
	r := newPurgeRig(t)
	ctx := context.Background()
	oldParent := r.row(t, "/fish", model.NodeTypeDirectory)
	held := r.child(t, oldParent, "/fish/thnk", model.NodeTypeDirectory)
	r.child(t, held, "/fish/thnk/a.pdf", model.NodeTypeFile)
	r.write(t, "fish/thnk/a.pdf", "pdf")
	require.NoError(t, r.store.SoftDeleteNode(ctx, held.ID))
	require.NoError(t, r.store.SoftDeleteNode(ctx, oldParent.ID))
	newParent := r.row(t, "/fish", model.NodeTypeDirectory)

	_, err := r.svc.Reattach(ctx, held.ID)
	require.NoError(t, err)
	h, err := r.store.GetNode(ctx, held.ID)
	require.NoError(t, err)
	require.NotNil(t, h.ParentID)
	assert.Equal(t, newParent.ID, *h.ParentID)
}

// The storage does not have the folder any more, or its parent is not
// catalogued: nothing changes, and the refusal says which.
func TestHeld_ReattachRefusesAFolderTheStorageNoLongerHas(t *testing.T) {
	r := newPurgeRig(t)
	ctx := context.Background()
	parent := r.row(t, "/dtc", model.NodeTypeDirectory)
	held := r.child(t, parent, "/dtc/eski", model.NodeTypeDirectory)
	kid := r.child(t, held, "/dtc/eski/a.txt", model.NodeTypeFile)
	require.NoError(t, r.store.SoftDeleteNode(ctx, held.ID))

	_, err := r.svc.Reattach(ctx, held.ID)
	assert.ErrorIs(t, err, trash.ErrFolderNotThere)
	h, err := r.store.GetNode(ctx, held.ID)
	require.NoError(t, err)
	assert.NotNil(t, h.DeletedAt)
	k, err := r.store.GetNode(ctx, kid.ID)
	require.NoError(t, err)
	assert.Equal(t, held.ID, *k.ParentID)

	// On the disk, but its parent is not in the catalogue.
	r.write(t, "dtc/eski/a.txt", "a")
	require.NoError(t, r.store.SoftDeleteNode(ctx, parent.ID))
	_, err = r.svc.Reattach(ctx, held.ID)
	assert.ErrorIs(t, err, trash.ErrFolderNotThere)
}

// Not a held folder: a live folder, a file, a deleted folder with nothing live
// under it, a row that is not there.
func TestHeld_ReattachRefusesWhatIsNotHeld(t *testing.T) {
	r := newPurgeRig(t)
	ctx := context.Background()
	live := r.row(t, "/canli", model.NodeTypeDirectory)
	r.child(t, live, "/canli/a.txt", model.NodeTypeFile)
	file := r.tombstone(t, "/dosya.txt", model.NodeTypeFile)
	empty := r.tombstone(t, "/bos", model.NodeTypeDirectory)

	for name, id := range map[string]int64{"live folder": live.ID, "file": file.ID, "empty folder": empty.ID, "missing": 999999} {
		_, err := r.svc.Reattach(ctx, id)
		assert.ErrorIs(t, err, trash.ErrNotHeld, name)
	}
}
