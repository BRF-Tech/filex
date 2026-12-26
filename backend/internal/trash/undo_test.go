package trash

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// objDrv is an object store whose moves refuse says no to.
type objDrv struct {
	*memCore
	refuse func(src, dst string) bool
}

var errRefused = errors.New("the storage refused it")

func (d objDrv) WalkTree(context.Context, string, func(storage.Object) error) error {
	return errors.New("not used by these tests")
}

func (d objDrv) Move(_ context.Context, s, t string) error {
	if d.refuse(s, t) {
		return errRefused
	}
	return d.move(s, t)
}

func (d objDrv) Delete(_ context.Context, p string) error { return d.del(p) }

func TestPut_AFolderThatFailsHalfWayIsPutBack(t *testing.T) {
	all := []string{"f/a.txt", "f/b.txt", "f/c.txt", "f/sub/d.txt"}
	drv := objDrv{newCore(all...), func(s, _ string) bool { return s == "f/c.txt" }}

	out, err := Put(context.Background(), drv, "/f/")

	require.ErrorIs(t, err, errRefused)
	require.False(t, out.Trashed)
	require.Empty(t, out.Left)
	require.Equal(t, all, drv.keys())
}

func TestPut_WhatCannotGoBackIsAnswered(t *testing.T) {
	drv := objDrv{newCore("f/a.txt", "f/b.txt", "f/c.txt"), func(s, d string) bool {
		return s == "f/c.txt" || d == "f/a.txt"
	}}

	out, err := Put(context.Background(), drv, "f")

	require.ErrorIs(t, err, errRefused)
	require.Len(t, out.Left, 1)
	require.Equal(t, "f/a.txt", out.Left[0].From)
	require.True(t, out.Left[0].Gone)
	require.True(t, strings.HasPrefix(out.Left[0].Key, Prefix+"/") && strings.HasSuffix(out.Left[0].Key, "__f/a.txt"), out.Left[0].Key)
	require.Equal(t, []string{out.Left[0].Key, "f/b.txt", "f/c.txt"}, drv.keys())
}

func TestUndo_NothingIsWrittenOver(t *testing.T) {
	const key = Prefix + "/1-a__f"
	drv := objDrv{newCore(), func(string, string) bool { return false }}
	drv.files = map[string][]byte{
		key + "/copied.txt":                []byte("the same"),
		"f/copied.txt":                     []byte("the same"),
		key + "/taken.txt":                 []byte("deleted"),
		"f/taken.txt":                      []byte("somebody's new one"),
		key + "/begins.txt":                []byte("some"),
		"f/begins.txt":                     []byte("something else"),
		key + "/gone.txt":                  []byte("gone"),
		key + "/" + storage.EmptyMarker:    nil,
		key + "/e/" + storage.EmptyMarker:  nil,
		Prefix + "/2-b__other/untouched.x": []byte("x"),
	}

	left := Undo(context.Background(), drv, "f", key)

	require.ElementsMatch(t, []Stray{
		{From: "f/copied.txt", Key: key + "/copied.txt", Size: 8},
		{From: "f/taken.txt", Key: key + "/taken.txt", Size: 7},
		{From: "f/begins.txt", Key: key + "/begins.txt", Size: 4},
	}, left)
	require.Equal(t, map[string][]byte{
		"f/copied.txt":                     []byte("the same"),
		"f/taken.txt":                      []byte("somebody's new one"),
		"f/begins.txt":                     []byte("something else"),
		"f/gone.txt":                       []byte("gone"),
		"f/" + storage.EmptyMarker:         nil,
		"f/e/" + storage.EmptyMarker:       nil,
		key + "/copied.txt":                []byte("the same"),
		key + "/taken.txt":                 []byte("deleted"),
		key + "/begins.txt":                []byte("some"),
		Prefix + "/2-b__other/untouched.x": []byte("x"),
	}, drv.files)
}

// A storage that no longer answers is not asked for every file of the folder.
func TestUndo_AStorageThatIsGoneIsNotAskedForEachFile(t *testing.T) {
	const key = Prefix + "/1-a__f"
	asked := 0
	drv := objDrv{newCore(), func(string, string) bool { asked++; return true }}
	for _, n := range strings.Split("abcdefghij", "") {
		drv.files[key+"/"+n] = []byte(n)
	}

	left := Undo(context.Background(), drv, "f", key)

	require.Len(t, left, 10)
	for _, l := range left {
		require.True(t, l.Gone, l.From)
	}
	require.Equal(t, undoTries, asked)
}

// keeps is an object store that copies and does not delete.
type keeps struct{ objDrv }

func (d keeps) Move(_ context.Context, s, t string) error {
	if err := d.copy(s, t); err != nil {
		return err
	}
	return errRefused
}

func (d keeps) Delete(context.Context, string) error { return errRefused }

func TestPut_AFileThatIsStillInPlaceIsNotGone(t *testing.T) {
	drv := keeps{objDrv{memCore: newCore("f/a.txt")}}

	out, err := Put(context.Background(), drv, "f")

	require.ErrorIs(t, err, errRefused)
	require.Len(t, out.Left, 1)
	require.Equal(t, "f/a.txt", out.Left[0].From)
	require.False(t, out.Left[0].Gone, "the file is in its folder")
	require.Equal(t, []string{out.Left[0].Key, "f/a.txt"}, drv.keys())
}

// The way back can stop between its copy and the removal too.
func TestUndo_AFileThatWasCopiedBackIsNotGone(t *testing.T) {
	const key = Prefix + "/1-a__a.txt"
	drv := keeps{objDrv{memCore: newCore(key)}}

	left := Undo(context.Background(), drv, "a.txt", key)

	require.Len(t, left, 1)
	require.False(t, left[0].Gone)
	require.Equal(t, []string{key, "a.txt"}, drv.keys())
}

// silent does not answer about anything outside the trash.
type silent struct {
	objDrv
	asked *int
}

func (d silent) Stat(ctx context.Context, p string) (storage.Object, error) {
	if !IsTrashPath(p) {
		*d.asked++
		return storage.Object{}, errRefused
	}
	return d.objDrv.Stat(ctx, p)
}

func TestUndo_WhatNobodyCanSayIsNotGone(t *testing.T) {
	const key = Prefix + "/1-a__f"
	asked := 0
	drv := silent{objDrv{memCore: newCore()}, &asked}
	for _, n := range strings.Split("abcdefghij", "") {
		drv.files[key+"/"+n] = []byte(n)
	}

	left := Undo(context.Background(), drv, "f", key)

	require.Len(t, left, 10)
	for _, l := range left {
		require.False(t, l.Gone, l.From)
	}
	require.Equal(t, undoTries, asked)
}

// unlisted does not list one folder.
type unlisted struct {
	objDrv
	dir string
}

func (d unlisted) List(ctx context.Context, p string) ([]storage.Object, error) {
	if p == d.dir {
		return nil, errRefused
	}
	return d.objDrv.List(ctx, p)
}

func TestUndo_AFolderThatIsNotListedIsAnsweredWhole(t *testing.T) {
	const key = Prefix + "/1-a__f"
	drv := unlisted{objDrv{newCore(key+"/a.txt", key+"/sub/b.txt"), func(string, string) bool { return false }}, key + "/sub"}

	left := Undo(context.Background(), drv, "f", key)

	require.Equal(t, []Stray{{From: "f/sub", Key: key + "/sub", Dir: true}}, left)
	require.Equal(t, []string{key + "/sub/b.txt", "f/a.txt"}, drv.keys())
}

// late is an object store whose answer to the removal of a moved file's old
// object does not come in time.
type late struct{ objDrv }

func (d late) Move(_ context.Context, s, t string) error {
	if err := d.copy(s, t); err != nil {
		return err
	}
	return context.DeadlineExceeded
}

func TestPut_ACopyIsKeptWhenTheRemovalMayStillComeThrough(t *testing.T) {
	drv := late{objDrv{memCore: newCore("f/a.txt")}}
	body := string(drv.files["f/a.txt"])

	out, err := Put(context.Background(), drv, "f")

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Len(t, out.Left, 1)
	require.False(t, out.Left[0].Gone)
	require.NoError(t, drv.del("f/a.txt")) // the storage does it after all
	require.Equal(t, []string{out.Left[0].Key}, drv.keys())
	require.Equal(t, body, string(drv.files[out.Left[0].Key]))
}

// folderDrv is a storage with real folders: a copy can stop in the middle.
type folderDrv struct{ *memCore }

func (d folderDrv) Move(_ context.Context, s, t string) error { return d.move(s, t) }
func (d folderDrv) Delete(_ context.Context, p string) error  { return d.del(p) }

func TestUndo_OnlyACopyThatStoppedInTheMiddleIsDeleted(t *testing.T) {
	const key = Prefix + "/1-a__f"
	drv := folderDrv{newCore()}
	drv.files = map[string][]byte{
		"f/half.txt": []byte("the whole file"), key + "/half.txt": []byte("the wh"),
		"f/whole.txt": []byte("the same"), key + "/whole.txt": []byte("the same"),
	}

	left := Undo(context.Background(), drv, "f", key)

	require.Equal(t, []Stray{{From: "f/whole.txt", Key: key + "/whole.txt", Size: 8}}, left)
	require.Equal(t, []string{key + "/whole.txt", "f/half.txt", "f/whole.txt"}, drv.keys())
}

// renamed answers a move as a storage does that holds the file under another
// spelling (storage.NotThere): it is there, and did not go back.
type renamed struct{ objDrv }

func (d renamed) Move(context.Context, string, string) error {
	return errors.Join(storage.ErrNotFound, storage.ErrHeldOtherwise)
}

func TestUndo_AFileHeldUnderAnotherNameDidNotGoBack(t *testing.T) {
	const key = Prefix + "/1-a__f"
	drv := renamed{objDrv{newCore(key + "/a.txt"), func(string, string) bool { return false }}}

	left := Undo(context.Background(), drv, "f", key)
	require.Len(t, left, 1)
	require.Equal(t, key+"/a.txt", left[0].Key)
}
