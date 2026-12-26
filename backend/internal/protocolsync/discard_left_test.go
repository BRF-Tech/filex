package protocolsync_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil/gatetest"
)

// oneWay has no object at a folder's name, and refuses to move Leon/b.txt away
// and Leon/a.txt back.
type oneWay struct{ *gatetest.Driver }

func (d oneWay) Move(ctx context.Context, src, dst string) error {
	switch {
	case strings.Trim(src, "/") == "Leon":
		return storage.ErrNotFound
	case src == "Leon/b.txt", dst == "Leon/a.txt":
		return errors.New("the storage refused it")
	}
	return d.Driver.Move(ctx, src, dst)
}

// A file a failed delete leaves in the trash is an entry there.
func TestDiscard_WhatAFailedDeleteLeavesInTheTrashHasItsRow(t *testing.T) {
	f := newGatedFixture(t)
	f.drv.Arm(false)
	ctx := context.Background()
	require.NoError(t, f.drv.Write(ctx, "Leon/b.txt", strings.NewReader("b"), 1))
	b, _, ok := f.sy.WriteRows(ctx, f.st, "Leon/b.txt", 1, "text/plain")
	require.True(t, ok)

	out, err := f.sy.Discard(ctx, f.st, oneWay{f.drv}, "Leon")

	require.Error(t, err)
	require.False(t, out.Trashed)
	row, err := f.store.GetNode(ctx, f.row.ID)
	require.NoError(t, err)
	require.NotNil(t, row.DeletedAt, "the file is in the trash and its row says it is in the folder")
	require.Equal(t, "Leon/a.txt", strings.Trim(row.StorageKey, "/"))
	_, err = f.drv.Stat(ctx, strings.Trim(row.Path, "/"))
	require.NoError(t, err, "the entry's bytes are not where it says")
	require.NotNil(t, f.live("Leon"))
	require.Equal(t, b.ID, f.live("Leon/b.txt").ID)
}

// halfway has no object at a folder's name and calls move for each file.
type halfway struct {
	*gatetest.Driver
	move func(ctx context.Context, src, dst string) error
}

func (d halfway) Move(ctx context.Context, src, dst string) error {
	if strings.Trim(src, "/") == "Leon" {
		return storage.ErrNotFound
	}
	return d.move(ctx, src, dst)
}

func (d halfway) Delete(_ context.Context, p string) error {
	return errors.New("the storage does not delete " + p)
}

// entries is the storage's trash: the original path of each entry and what its
// bytes are.
func (f *gatedFixture) entries(t *testing.T) map[string]string {
	t.Helper()
	ctx := context.Background()
	rows, _, err := f.store.ListTrashed(ctx, &f.st.ID, 100, 0)
	require.NoError(t, err)
	out := map[string]string{}
	for _, n := range rows {
		out[n.StorageKey] = f.body(t, n.Path)
	}
	require.Len(t, out, len(rows), "one file has two entries")
	return out
}

func (f *gatedFixture) body(t *testing.T, p string) string {
	t.Helper()
	r, err := f.drv.Read(context.Background(), strings.Trim(p, "/"))
	require.NoError(t, err)
	defer r.Close()
	b, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(b)
}

// The storage copied the file and removes neither the file nor the copy: the
// file is in its folder, and so is its row.
func TestDiscard_AFileThatStayedInPlaceKeepsItsRow(t *testing.T) {
	f := newGatedFixture(t)
	f.drv.Arm(false)
	ctx := context.Background()
	drv := halfway{Driver: f.drv, move: func(ctx context.Context, src, dst string) error {
		if err := f.drv.Copy(ctx, src, dst); err != nil {
			return err
		}
		return errors.New("the storage did not remove " + src)
	}}

	out, err := f.sy.Discard(ctx, f.st, drv, "Leon")

	require.Error(t, err)
	row := f.live("Leon/a.txt")
	require.NotNil(t, row, "the file is in its folder and in no list")
	require.Equal(t, f.row.ID, row.ID)
	require.Equal(t, "a", f.body(t, "Leon/a.txt"))
	require.Equal(t, map[string]string{"/Leon/a.txt": "a"}, f.entries(t), "the copy is listed, so that it can be purged")

	// A server killed while it puts a delete back does it again.
	f.sy.Left(ctx, f.st, out.Left)
	require.Len(t, f.entries(t), 1)
}

// Somebody saved a new file where the deleted one was, before it could go back.
func TestDiscard_ANewFileInThePlaceKeepsTheRow(t *testing.T) {
	f := newGatedFixture(t)
	f.drv.Arm(false)
	ctx := context.Background()
	require.NoError(t, f.drv.Write(ctx, "Leon/b.txt", strings.NewReader("b"), 1))
	b, _, ok := f.sy.WriteRows(ctx, f.st, "Leon/b.txt", 1, "text/plain")
	require.True(t, ok)
	drv := halfway{Driver: f.drv, move: func(ctx context.Context, src, dst string) error {
		if src != "Leon/b.txt" {
			return f.drv.Driver.Move(ctx, src, dst)
		}
		if err := f.drv.Write(ctx, "Leon/a.txt", strings.NewReader("new"), 3); err != nil {
			return err
		}
		return errors.New("the storage refused it")
	}}

	_, err := f.sy.Discard(ctx, f.st, drv, "Leon")

	require.Error(t, err)
	row := f.live("Leon/a.txt")
	require.NotNil(t, row, "the new file is in its folder and in no list")
	require.Equal(t, f.row.ID, row.ID)
	require.Equal(t, b.ID, f.live("Leon/b.txt").ID)
	require.Equal(t, "new", f.body(t, "Leon/a.txt"))
	require.Equal(t, map[string]string{"/Leon/a.txt": "a"}, f.entries(t))
}
