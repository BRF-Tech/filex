package trash_test

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/trash"
)

// windowsDisk is a local storage that takes the names a Windows disk takes, on
// any host. moveErr fails every Move. A share finds the item by such a name and
// does not say under which it is held.
type windowsDisk struct {
	*local.Driver
	moveErr error
	share   bool
}

func (d windowsDisk) takes(p string) error {
	err := storage.WindowsName(p)
	if err != nil && d.share {
		return storage.ErrHeldOtherwise
	}
	return err
}

func (d windowsDisk) Stat(ctx context.Context, p string) (storage.Object, error) {
	if err := d.takes(p); err != nil {
		return storage.Object{}, err
	}
	return d.Driver.Stat(ctx, p)
}

func (d windowsDisk) List(ctx context.Context, p string) ([]storage.Object, error) {
	if err := d.takes(p); err != nil {
		return nil, err
	}
	return d.Driver.List(ctx, p)
}

func (d windowsDisk) Move(ctx context.Context, src, dst string) error {
	if err := errors.Join(d.takes(src), d.takes(dst)); err != nil {
		return err
	}
	if d.moveErr != nil {
		return d.moveErr
	}
	return d.Driver.Move(ctx, src, dst)
}

func (d windowsDisk) Delete(ctx context.Context, p string) error {
	if err := d.takes(p); err != nil {
		return err
	}
	return d.Driver.Delete(ctx, p)
}

func newWindowsRig(t *testing.T, moveErr error) *purgeRig {
	t.Helper()
	r := newPurgeRig(t)
	drv := &local.Driver{}
	require.NoError(t, drv.Init(context.Background(), map[string]any{"root": r.root}))
	disk := windowsDisk{Driver: drv, moveErr: moveErr}
	r.svc = trash.New(r.store, func(int64) (storage.Driver, error) { return disk, nil }, nil)
	return r
}

// inTrash is the row of an item an older version deleted: its path is the key
// filex asked for.
func (r *purgeRig) inTrash(t *testing.T, orig string, kind model.NodeType) *model.Node {
	t.Helper()
	ctx := context.Background()
	n := r.row(t, orig, kind)
	key := "/.filex-trash/1700000000-abc123__" + path.Base(orig)
	require.NoError(t, r.store.SoftDeleteAndRetag(ctx, n.ID, key, pathkey.Hash(r.sid, key), orig))
	n, err := r.store.GetNode(ctx, n.ID)
	require.NoError(t, err)
	return n
}

// folderInTrash is `Acme Ltd.` with a file in it; the disk made it `Acme Ltd`.
func (r *purgeRig) folderInTrash(t *testing.T) (dir, file *model.Node) {
	t.Helper()
	ctx := context.Background()
	child, err := r.store.CreateNode(ctx, &model.Node{
		StorageID: r.sid, Name: "offer.txt", Path: "/Acme Ltd./offer.txt", StorageKey: "/Acme Ltd./offer.txt",
		PathHash: pathkey.Hash(r.sid, "/Acme Ltd./offer.txt"), Type: model.NodeTypeFile, Size: 5,
	})
	require.NoError(t, err)
	dir = r.inTrash(t, "/Acme Ltd.", model.NodeTypeDirectory)
	r.write(t, ".filex-trash/1700000000-abc123__Acme Ltd/offer.txt", "offer")
	child, err = r.store.GetNode(ctx, child.ID)
	require.NoError(t, err)
	require.NotNil(t, child.DeletedAt, "fixture check: the file went with its folder")
	return dir, child
}

func (r *purgeRig) live(t *testing.T, id int64) string {
	t.Helper()
	n, err := r.store.GetNode(context.Background(), id)
	require.NoError(t, err)
	require.Nil(t, n.DeletedAt)
	return n.Path
}

func (r *purgeRig) stillInTrash(t *testing.T, id int64) {
	t.Helper()
	n, err := r.store.GetNode(context.Background(), id)
	require.NoError(t, err)
	require.NotNil(t, n.DeletedAt, "the row came back without its bytes")
	assert.True(t, trash.IsTrashPath(n.Path))
}

func TestRestore_AFileComesBackUnderTheNameTheDiskHolds(t *testing.T) {
	r := newWindowsRig(t, nil)
	n := r.inTrash(t, "/Notes.", model.NodeTypeFile)
	r.write(t, ".filex-trash/1700000000-abc123__Notes", "notes")

	require.Equal(t, "/Notes", r.svc.Place(context.Background(), n))
	require.NoError(t, r.svc.Restore(context.Background(), n.ID))
	assert.Equal(t, "/Notes", r.live(t, n.ID))
	assert.True(t, r.exists("Notes"))
	assert.False(t, r.exists(".filex-trash/1700000000-abc123__Notes"))
}

func TestRestore_AFolderComesBackUnderTheNameTheDiskHolds(t *testing.T) {
	r := newWindowsRig(t, nil)
	dir, file := r.folderInTrash(t)

	require.NoError(t, r.svc.Restore(context.Background(), dir.ID))
	assert.Equal(t, "/Acme Ltd", r.live(t, dir.ID))
	assert.Equal(t, "/Acme Ltd/offer.txt", r.live(t, file.ID))
	assert.True(t, r.exists("Acme Ltd/offer.txt"))
}

func TestRestore_TheNameTheDiskHoldsIsTaken(t *testing.T) {
	r := newWindowsRig(t, nil)
	n := r.inTrash(t, "/Notes.", model.NodeTypeFile)
	r.write(t, ".filex-trash/1700000000-abc123__Notes", "notes")
	r.write(t, "Notes", "another file")

	var taken *trash.ConflictError
	require.ErrorAs(t, r.svc.Restore(context.Background(), n.ID), &taken)
	assert.Equal(t, "/Notes", taken.Path)
	r.stillInTrash(t, n.ID)
	assert.True(t, r.exists(".filex-trash/1700000000-abc123__Notes"))
}

// The row is what names the bytes: it comes back with them or not at all.
func TestRestore_TheRowStaysWhenTheBytesDo(t *testing.T) {
	ctx := context.Background()

	t.Run("the move failed", func(t *testing.T) {
		away := errors.New("the disk is busy")
		r := newWindowsRig(t, away)
		n := r.inTrash(t, "/notes.txt", model.NodeTypeFile)
		r.write(t, ".filex-trash/1700000000-abc123__notes.txt", "notes")
		require.ErrorIs(t, r.svc.Restore(ctx, n.ID), away)
		r.stillInTrash(t, n.ID)
	})
	t.Run("the disk has no such name", func(t *testing.T) {
		r := newWindowsRig(t, nil)
		n := r.inTrash(t, "/a:b/notes.txt", model.NodeTypeFile)
		r.write(t, ".filex-trash/1700000000-abc123__notes.txt", "notes")
		err := r.svc.Restore(ctx, n.ID)
		require.Equal(t, leafname.Host, leafname.Reason(err), "%v", err)
		r.stillInTrash(t, n.ID)
		assert.True(t, r.exists(".filex-trash/1700000000-abc123__notes.txt"))
	})
	t.Run("the storage is not there", func(t *testing.T) {
		r := newWindowsRig(t, nil)
		n := r.inTrash(t, "/notes.txt", model.NodeTypeFile)
		away := errors.New("offline")
		r.svc = trash.New(r.store, func(int64) (storage.Driver, error) { return nil, away }, nil)
		require.ErrorIs(t, r.svc.Restore(ctx, n.ID), away)
		r.stillInTrash(t, n.ID)
	})
	t.Run("nothing is in the trash", func(t *testing.T) {
		r := newWindowsRig(t, nil)
		n := r.inTrash(t, "/notes.txt", model.NodeTypeFile)
		require.NoError(t, r.svc.Restore(ctx, n.ID))
		assert.Equal(t, "/notes.txt", r.live(t, n.ID))
	})
}

func TestPurge_AFileGoesUnderTheNameTheDiskHolds(t *testing.T) {
	r := newWindowsRig(t, nil)
	ctx := context.Background()
	n := r.inTrash(t, "/Notes.", model.NodeTypeFile)
	r.write(t, ".filex-trash/1700000000-abc123__Notes", "notes")

	require.NoError(t, r.svc.PurgeOne(ctx, n.ID))
	assert.False(t, r.exists(".filex-trash/1700000000-abc123__Notes"), "the bytes were left with no row to name them")
	_, err := r.store.GetNode(ctx, n.ID)
	assert.Error(t, err)
}

func TestPurge_AFolderGoesUnderTheNameTheDiskHolds(t *testing.T) {
	r := newWindowsRig(t, nil)
	ctx := context.Background()
	dir, file := r.folderInTrash(t)

	require.NoError(t, r.svc.PurgeOne(ctx, dir.ID))
	assert.False(t, r.exists(".filex-trash/1700000000-abc123__Acme Ltd"))
	for _, id := range []int64{dir.ID, file.ID} {
		_, err := r.store.GetNode(ctx, id)
		assert.Error(t, err)
	}
}

// A file below a folder in the trash, purged on its own.
func TestPurge_AFileInAFolderGoesUnderTheNameTheDiskHolds(t *testing.T) {
	r := newWindowsRig(t, nil)
	_, file := r.folderInTrash(t)

	require.NoError(t, r.svc.PurgeOne(context.Background(), file.ID))
	assert.False(t, r.exists(".filex-trash/1700000000-abc123__Acme Ltd/offer.txt"))
}

func TestPurge_ANameTheDiskDoesNotTakeKeepsItsRow(t *testing.T) {
	r := newWindowsRig(t, nil)
	ctx := context.Background()
	n := r.inTrash(t, "/a:b", model.NodeTypeFile)

	require.Error(t, r.svc.PurgeOne(ctx, n.ID))
	r.stillInTrash(t, n.ID)
}

// An item catalogued under both names went to the trash with its folder: the
// bytes are the entry's whose name the disk holds.
func TestTrash_TheSecondEntryOfAnItemHoldsNoBytes(t *testing.T) {
	r := newWindowsRig(t, nil)
	ctx := context.Background()
	second := r.inTrash(t, "/Notes.", model.NodeTypeFile)
	first := r.inTrash(t, "/Notes", model.NodeTypeFile)
	r.write(t, ".filex-trash/1700000000-abc123__Notes", "notes")

	require.ErrorIs(t, r.svc.Restore(ctx, second.ID), trash.ErrNotInTrash)
	require.NoError(t, r.svc.PurgeOne(ctx, second.ID))
	assert.True(t, r.exists(".filex-trash/1700000000-abc123__Notes"), "the other entry's bytes went")
	require.NoError(t, r.svc.Restore(ctx, first.ID))
	assert.True(t, r.exists("Notes"))
}

func TestTrash_AShareFindsTheItemAndDoesNotSayItsName(t *testing.T) {
	ctx := context.Background()
	r := newPurgeRig(t)
	drv := &local.Driver{}
	require.NoError(t, drv.Init(ctx, map[string]any{"root": r.root}))
	r.svc = trash.New(r.store, func(int64) (storage.Driver, error) { return windowsDisk{Driver: drv, share: true}, nil }, nil)

	n := r.inTrash(t, "/Notes.", model.NodeTypeFile)
	r.write(t, ".filex-trash/1700000000-abc123__Notes", "notes")
	require.NoError(t, r.svc.Restore(ctx, n.ID))
	assert.Equal(t, "/Notes", r.live(t, n.ID))
	assert.True(t, r.exists("Notes"))

	n = r.inTrash(t, "/Plan.", model.NodeTypeFile)
	r.write(t, ".filex-trash/1700000000-abc123__Plan", "plan")
	require.NoError(t, r.svc.PurgeOne(ctx, n.ID))
	assert.False(t, r.exists(".filex-trash/1700000000-abc123__Plan"))
}

// stuckDisk does not let go of one file: neither it nor the folder it is in can
// be renamed.
type stuckDisk struct {
	*local.Driver
	stuck *string
}

func (d stuckDisk) Move(ctx context.Context, src, dst string) error {
	if *d.stuck != "" && (strings.Trim(src, "/") == *d.stuck || strings.HasPrefix(*d.stuck, strings.Trim(src, "/")+"/")) {
		return errors.New("the file is in use")
	}
	return d.Driver.Move(ctx, src, dst)
}

func TestRestore_AFolderThatStoppedHalfWayComesBackOnTheNextTry(t *testing.T) {
	ctx := context.Background()
	r := newPurgeRig(t)
	drv := &local.Driver{}
	require.NoError(t, drv.Init(ctx, map[string]any{"root": r.root}))
	const key = ".filex-trash/1700000000-abc123__Offers"
	stuck := key + "/drafts/b.txt"
	r.svc = trash.New(r.store, func(int64) (storage.Driver, error) { return stuckDisk{drv, &stuck}, nil }, nil)
	n := r.inTrash(t, "/Offers", model.NodeTypeDirectory)
	r.write(t, key+"/a.txt", "a")
	r.write(t, key+"/drafts/b.txt", "b")

	require.ErrorContains(t, r.svc.Restore(ctx, n.ID), "in use")
	r.stillInTrash(t, n.ID)
	assert.True(t, r.exists(key+"/a.txt"))
	assert.True(t, r.exists(key+"/drafts/b.txt"))
	assert.False(t, r.exists("Offers"), "what is left there stands in the way of the next try")

	stuck = ""
	require.NoError(t, r.svc.Restore(ctx, n.ID))
	assert.Equal(t, "/Offers", r.live(t, n.ID))
	assert.True(t, r.exists("Offers/a.txt"))
	assert.True(t, r.exists("Offers/drafts/b.txt"))
}

// listedDisk counts its listings.
type listedDisk struct {
	*local.Driver
	listed *int
}

func (d listedDisk) List(ctx context.Context, p string) ([]storage.Object, error) {
	*d.listed++
	return d.Driver.List(ctx, p)
}

// A folder comes back with one rename however much is in it.
func TestRestore_AFolderIsNotListedWhereItIsRenamed(t *testing.T) {
	ctx := context.Background()
	r := newPurgeRig(t)
	drv := &local.Driver{}
	require.NoError(t, drv.Init(ctx, map[string]any{"root": r.root}))
	listed := 0
	r.svc = trash.New(r.store, func(int64) (storage.Driver, error) { return listedDisk{drv, &listed}, nil }, nil)
	n := r.inTrash(t, "/Offers", model.NodeTypeDirectory)
	r.write(t, ".filex-trash/1700000000-abc123__Offers/a.txt", "a")

	require.NoError(t, r.svc.Restore(ctx, n.ID))
	assert.True(t, r.exists("Offers/a.txt"))
	assert.Zero(t, listed)
}

// What an older version put in the trash has its entry under the key filex asked
// for, whatever name the disk gave it.
func TestStrays_AnEntryStandsForWhatTheDiskRenamed(t *testing.T) {
	ctx := context.Background()
	const top = ".filex-trash/1700000000-abc123__"
	for name, share := range map[string]bool{"a disk": false, "a share": true} {
		t.Run(name, func(t *testing.T) {
			r := newWindowsRig(t, nil)
			drv := &local.Driver{}
			require.NoError(t, drv.Init(ctx, map[string]any{"root": r.root}))
			r.svc = trash.New(r.store, func(int64) (storage.Driver, error) { return windowsDisk{Driver: drv, share: share}, nil }, nil)
			dir, _ := r.folderInTrash(t)
			// Nobody had catalogued this one: the folder's entry stands for it.
			r.write(t, top+"Acme Ltd/sub/late.txt", "late")
			file := r.inTrash(t, "/Notes. ", model.NodeTypeFile)
			r.write(t, top+"Notes", "notes")
			// The same delete's time and random part, and nobody's name.
			r.write(t, top+"Other", "other")

			l, err := r.svc.Strays(ctx, r.sid, "")
			require.NoError(t, err)
			require.Len(t, l.Entries, 1)
			assert.Equal(t, top+"Other", l.Entries[0].Key)
			held := []string{top + "Acme Ltd/offer.txt", top + "Acme Ltd/sub/late.txt", top + "Notes"}
			for _, key := range held {
				_, err := r.svc.Stray(ctx, r.sid, key)
				require.ErrorIs(t, err, trash.ErrNotStray, key)
				require.ErrorIs(t, r.svc.PurgeStray(ctx, r.sid, key), trash.ErrNotStray, key)
				require.ErrorIs(t, r.svc.TakeStray(ctx, r.sid, key, "out.txt"), trash.ErrNotStray, key)
				assert.True(t, r.exists(key), key)
			}
			require.NoError(t, r.svc.PurgeStray(ctx, r.sid, top+"Other"))
			require.NoError(t, r.svc.Restore(ctx, dir.ID))
			require.NoError(t, r.svc.Restore(ctx, file.ID))
			assert.True(t, r.exists("Acme Ltd/sub/late.txt"))
			assert.True(t, r.exists("Notes"))
		})
	}
}

// A row of its own below a folder without one, under the name filex gave it.
func TestStrays_AnEntryBelowAFolderStandsForWhatTheDiskRenamed(t *testing.T) {
	ctx := context.Background()
	r := newWindowsRig(t, nil)
	const top = ".filex-trash/1700000000-abc123__Offers"
	n := r.row(t, "/"+top+"/plan.", model.NodeTypeFile)
	require.NoError(t, r.store.SoftDeleteNode(ctx, n.ID))
	r.write(t, top+"/plan", "plan")
	r.write(t, top+"/nobody.txt", "x")

	l, err := r.svc.Strays(ctx, r.sid, "")
	require.NoError(t, err)
	require.Len(t, l.Entries, 1)
	assert.Equal(t, top+"/nobody.txt", l.Entries[0].Key)
	require.ErrorIs(t, r.svc.PurgeStray(ctx, r.sid, top+"/plan"), trash.ErrNotStray)
}

// The emptied folder of an entry is the entry's.
func TestTidyStrays_AnEntrysFolderStays(t *testing.T) {
	ctx := context.Background()
	r := newWindowsRig(t, nil)
	r.folderInTrash(t)
	const top = ".filex-trash/1700000000-abc123__Acme Ltd"
	require.NoError(t, os.Remove(filepath.Join(r.root, filepath.FromSlash(top), "offer.txt")))

	r.svc.TidyStrays(ctx, r.sid, []string{top + "/offer.txt"})
	assert.True(t, r.exists(top))
}
