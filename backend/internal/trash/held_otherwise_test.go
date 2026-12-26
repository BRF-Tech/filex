package trash

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// answersDrv answers every verb with err.
type answersDrv struct {
	*memCore
	err error
}

func (d answersDrv) Move(context.Context, string, string) error { return d.err }
func (d answersDrv) Delete(context.Context, string) error       { return d.err }
func (d answersDrv) Stat(context.Context, string) (storage.Object, error) {
	return storage.Object{}, d.err
}

// Missing lets the caller drop the item's rows for good; an item held under
// another spelling, or under a name the storage does not look for, is not
// missing.
func TestPut_HeldUnderAnotherSpellingIsNotMissing(t *testing.T) {
	for _, answer := range []error{storage.ErrHeldOtherwise, storage.WindowsName("a.txt.")} {
		out, err := Put(context.Background(), answersDrv{newCore(), answer}, "/a.txt.")
		require.ErrorIs(t, err, answer)
		require.False(t, out.Missing)
	}
	out, err := Put(context.Background(), answersDrv{newCore(), storage.ErrNotFound}, "/a.txt")
	require.NoError(t, err)
	require.True(t, out.Missing)
}

// halfStore moves a folder one object at a time, as an object store does: a copy,
// then a delete. The delete of stuck fails, and meanwhile runs after its copy.
type halfStore struct {
	objectStore
	stuck     string
	meanwhile func(dst string)
}

func (d *halfStore) WalkTree(context.Context, string, func(storage.Object) error) error { return nil }

func (d *halfStore) List(ctx context.Context, p string) ([]storage.Object, error) {
	objs, err := d.objectStore.List(ctx, p)
	return slices.DeleteFunc(objs, func(o storage.Object) bool { return o.Name == storage.EmptyMarker }), err
}

func (d *halfStore) Read(ctx context.Context, p string) (io.ReadCloser, error) {
	return d.memCore.Read(ctx, key(p))
}

func (d *halfStore) Move(_ context.Context, src, dst string) error {
	src, dst = key(src), key(dst)
	found := false
	for _, k := range d.keys() {
		if k != src && !strings.HasPrefix(k, src+"/") {
			continue
		}
		found = true
		to := dst + strings.TrimPrefix(k, src)
		if err := d.copy(k, to); err != nil {
			return err
		}
		if k == d.stuck {
			if d.meanwhile != nil {
				d.meanwhile(to)
			}
			return errors.New("the store is busy")
		}
		if err := d.del(k); err != nil {
			return err
		}
	}
	if !found {
		return storage.ErrNotFound
	}
	return nil
}

// The entry stays in the trash, so all of the folder does: what had left it
// would stand in the way of the next restore.
func TestTakeBack_AFolderThatStopsHalfWayIsWholeInTheTrash(t *testing.T) {
	const trashKey = Prefix + "/1700000000-abc123__proje"
	held := []string{trashKey + "/.empty", trashKey + "/a.txt", trashKey + "/alt/b.txt", trashKey + "/c.txt"}
	d := &halfStore{objectStore: objectStore{newCore(held...)}, stuck: trashKey + "/alt/b.txt"}

	require.ErrorContains(t, TakeBack(context.Background(), d, "/"+trashKey, "/proje"), "busy")
	require.Equal(t, held, d.keys())

	d.stuck = ""
	require.NoError(t, TakeBack(context.Background(), d, "/"+trashKey, "/proje"))
	require.Equal(t, []string{"proje/.empty", "proje/a.txt", "proje/alt/b.txt", "proje/c.txt"}, d.keys())
}

// Somebody saved onto the copy: it is not what the trash holds, and stays.
func TestTakeBack_WhatWasWrittenMeanwhileIsNotTakenBack(t *testing.T) {
	const trashKey = Prefix + "/1700000000-abc123__proje"
	for name, text := range map[string]string{
		"of another size": "a new text",
		"of its size":     strings.Repeat("x", len("içerik:"+trashKey+"/b.txt")),
	} {
		t.Run(name, func(t *testing.T) {
			d := &halfStore{objectStore: objectStore{newCore(trashKey+"/a.txt", trashKey+"/b.txt")}, stuck: trashKey + "/b.txt"}
			d.meanwhile = func(dst string) { d.files[dst] = []byte(text) }

			require.Error(t, TakeBack(context.Background(), d, "/"+trashKey, "/proje"))
			require.Equal(t, []string{trashKey + "/a.txt", trashKey + "/b.txt", "proje/b.txt"}, d.keys())
			require.Equal(t, text, string(d.files["proje/b.txt"]))
		})
	}
}

// cutStore breaks off every read after its first byte.
type cutStore struct{ *halfStore }

func (d cutStore) Read(ctx context.Context, p string) (io.ReadCloser, error) {
	r, err := d.halfStore.Read(ctx, p)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(io.MultiReader(io.LimitReader(r, 1), iotest.ErrReader(io.ErrUnexpectedEOF))), nil
}

func TestTakeBack_ACopyThatCouldNotBeReadStays(t *testing.T) {
	const trashKey = Prefix + "/1700000000-abc123__proje"
	d := cutStore{&halfStore{objectStore: objectStore{newCore(trashKey+"/a.txt", trashKey+"/b.txt")}, stuck: trashKey + "/b.txt"}}

	require.Error(t, TakeBack(context.Background(), d, "/"+trashKey, "/proje"))
	require.Equal(t, []string{trashKey + "/a.txt", trashKey + "/b.txt", "proje/b.txt"}, d.keys())
}
