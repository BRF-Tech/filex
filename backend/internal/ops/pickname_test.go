package ops_test

import (
	"context"
	"errors"
	"path"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil/gatetest"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// numbered is a pick over names that are never taken on any storage: the first
// of a, b, c ... that taken does not say is held.
func numbered(taken ops.Taken) (string, error) {
	for _, n := range []string{"a", "b", "c", "d"} {
		if !taken(n) {
			return n, nil
		}
	}
	return "", errors.New("no free name")
}

// Nothing is ever put at the names here, so all that keeps two callers apart
// is that the first holds the one it was given.
func TestPickName_TwoAreNeverGivenOneName(t *testing.T) {
	defer ops.SetPickWait(50 * time.Millisecond)()
	ctx := context.Background()
	first, done, err := ops.PickName(ctx, 71, "", numbered)
	require.NoError(t, err)
	defer done()
	second, done2, err := ops.PickName(ctx, 71, "", numbered)
	require.NoError(t, err)
	defer done2()
	assert.Equal(t, []string{"a", "b"}, []string{first, second})
	elsewhere, done3, err := ops.PickName(ctx, 72, "", numbered)
	require.NoError(t, err)
	defer done3()
	assert.Equal(t, "a", elsewhere, "another storage's name")
}

// A name that was free when it was asked and is taken once it is held is asked
// for again.
func TestPickName_AsksAgainUnderTheName(t *testing.T) {
	asked := 0
	dst, done, err := ops.PickName(context.Background(), 73, "", func(ops.Taken) (string, error) {
		if asked++; asked == 1 {
			return "a", nil
		}
		return "a-copy", nil
	})
	require.NoError(t, err)
	assert.Equal(t, "a-copy", dst)
	done()
	free, err := writehook.Onto(context.Background(), time.Second, 73, "a")
	require.NoError(t, err, "the first name was left held")
	free()
}

func TestPickName_StayingPutHoldsNothing(t *testing.T) {
	stay := func(ops.Taken) (string, error) { return "/x/a.txt", nil }
	dst, _, err := ops.PickName(context.Background(), 74, "x/a.txt", stay)
	require.NoError(t, err)
	assert.Equal(t, "/x/a.txt", dst)
	free, err := writehook.Onto(context.Background(), time.Second, 74, "x/a.txt")
	require.NoError(t, err)
	free()
}

// Every job of the queue waits for the names it changes, and for a file being
// written where it puts something.
func TestOpsWorker_WaitsForTheNamesItChanges(t *testing.T) {
	for _, c := range []struct {
		name, kind string
		source     string
		dest       string
		rel        string
		writer     bool
	}{
		{"a rename, its new name", ops.OpRename, "a.txt", "b.txt", "b.txt", true},
		{"a rename, its old name", ops.OpRename, "a.txt", "b.txt", "a.txt", false},
		{"a move, where it goes", ops.OpMove, "a.txt", "dest/", "dest/a.txt", true},
		{"a move, what it takes away", ops.OpMove, "a.txt", "dest/", "a.txt", false},
		{"a copy, where it goes", ops.OpCopy, "a.txt", "dest/", "dest/a.txt", true},
		{"a delete", ops.OpDelete, "a.txt", "", "a.txt", false},
		{"a restore, where it goes back", ops.OpRestore, "a.txt", "", "a.txt", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			run := func(wait func(*testing.T, int64, string, func())) {
				f := newOpsFixture(t)
				f.withRestorer()
				f.seedDir(t, "dest")
				f.seedFile(t, "a.txt", "one")
				sources := []string{c.source}
				if c.kind == ops.OpRestore {
					sources = f.trashAll(t, "a.txt")
				}
				var op *ops.Op
				wait(t, f.st.ID, c.rel, func() { op = f.runOp(t, c.kind, sources, c.dest) })
				require.NotNil(t, op)
				assert.Equal(t, ops.StatusOK, op.Status, "op error: %s", op.Error)
			}
			run(gatetest.WaitsForName)
			if c.writer {
				run(gatetest.WaitsForWriter)
			}
		})
	}
}

// Between two storages the name it arrives at is held on that one, and the
// source's while it is removed.
func TestCross_WaitsForTheNamesItChanges(t *testing.T) {
	for _, c := range []struct {
		name, kind string
		source     bool
	}{
		{"a copy", ops.OpCopy, false}, {"a move", ops.OpMove, false}, {"a move, its source", ops.OpMove, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newCrossFixture(t, nil)
			writeA(t, f, "gezegen.txt", "merhaba")
			st, rel := f.stB, "gezegen.txt"
			if c.source {
				st = f.stA
			}
			var op *ops.Op
			gatetest.WaitsForName(t, st.ID, rel, func() { op = f.run(t, c.kind, []string{"gezegen.txt"}, "/") })
			require.NotNil(t, op)
			assert.Equal(t, ops.StatusOK, op.Status, "op error: %s", op.Error)
			assert.Equal(t, "merhaba", readB(t, f, "gezegen.txt"))
		})
	}
}

// A move that waited while the name it wanted was taken steps aside.
func TestOpsWorker_Move_TheNameIsTakenWhileItWaits(t *testing.T) {
	f := newOpsFixture(t)
	f.seedDir(t, "dest")
	f.seedFile(t, "a.txt", "mine")
	held, err := writehook.Onto(context.Background(), time.Second, f.st.ID, "dest/a.txt")
	require.NoError(t, err)
	go func() {
		defer held()
		time.Sleep(200 * time.Millisecond)
		f.seedFile(t, "dest/a.txt", "theirs")
	}()
	op := f.runOp(t, ops.OpMove, []string{"a.txt"}, "dest/")
	require.Equal(t, ops.StatusOK, op.Status, "op error: %s", op.Error)
	assert.Equal(t, "theirs", readAll(t, f, "dest/a.txt"))
	assert.Equal(t, "mine", readAll(t, f, "dest/a-copy.txt"))
	_, err = f.drv.Stat(context.Background(), "a.txt")
	assert.ErrorIs(t, err, storage.ErrNotFound)
}

// stagedRow is an upload on its way to the storage: its row is there, its bytes
// are not (upload_staged.go). It answers a check that nothing took the row's
// place.
func stagedRow(t *testing.T, store db.Store, st *model.Storage, rel string) (kept func()) {
	t.Helper()
	ctx := context.Background()
	n, err := store.CreateNode(ctx, &model.Node{
		StorageID: st.ID, Name: path.Base(rel), Path: "/" + rel, PathHash: opsPathHash(st.ID, rel),
		StorageKey: "/" + rel, Type: model.NodeTypeFile, Size: 7, TransferState: model.TransferStateStaged,
	})
	require.NoError(t, err)
	return func() {
		t.Helper()
		row, err := store.GetNodeByPath(ctx, st.ID, opsPathHash(st.ID, rel))
		require.NoError(t, err, "the upload on its way to %s lost its row", rel)
		assert.Equal(t, n.ID, row.ID, "another file has the row's place")
		assert.Equal(t, model.TransferStateStaged, row.TransferState)
	}
}

// The storage says a name is free while an upload is on its way to it. A queued
// move dropped the upload's row, and a copy was written over by the upload.
func TestOpsWorker_StepsAsideForAnUploadOnItsWay(t *testing.T) {
	for _, kind := range []string{ops.OpMove, ops.OpCopy} {
		t.Run(kind, func(t *testing.T) {
			f := newOpsFixture(t)
			f.seedDir(t, "dest")
			f.seedFile(t, "a.txt", "mine")
			kept := stagedRow(t, f.store, f.st, "dest/a.txt")
			op := f.runOp(t, kind, []string{"a.txt"}, "dest/")
			require.Equal(t, ops.StatusOK, op.Status, "op error: %s", op.Error)
			kept()
			assert.Equal(t, "mine", readAll(t, f, "dest/a-copy.txt"))
			_, err := f.drv.Stat(context.Background(), "dest/a.txt")
			assert.ErrorIs(t, err, storage.ErrNotFound, "the job wrote where the upload is going")
		})
	}
}

func TestCross_StepsAsideForAnUploadOnItsWay(t *testing.T) {
	for _, kind := range []string{ops.OpMove, ops.OpCopy} {
		t.Run(kind, func(t *testing.T) {
			f := newCrossFixture(t, nil)
			writeA(t, f, "gezegen.txt", "merhaba")
			kept := stagedRow(t, f.store, f.stB, "gezegen.txt")
			op := f.run(t, kind, []string{"gezegen.txt"}, "/")
			require.Equal(t, ops.StatusOK, op.Status, "op error: %s", op.Error)
			kept()
			assert.Equal(t, "merhaba", readB(t, f, "gezegen-copy.txt"))
			_, err := f.drvB.Stat(context.Background(), "gezegen.txt")
			assert.ErrorIs(t, err, storage.ErrNotFound, "the job wrote where the upload is going")
		})
	}
}

// A name that stays somebody else's for longer than a job waits is passed over,
// and the job ends: it used to choose the first name again under the gate and
// go round until that one was let go.
func TestOpsWorker_Move_PassesOverANameThatStaysHeld(t *testing.T) {
	defer ops.SetPickWait(50 * time.Millisecond)()
	f := newOpsFixture(t)
	f.seedDir(t, "dest")
	f.seedFile(t, "a.txt", "mine")
	held, err := writehook.Onto(context.Background(), time.Second, f.st.ID, "dest/a.txt")
	require.NoError(t, err)
	// Not held for the whole budget of runOp: a job that goes round ends too,
	// at the wrong name.
	late := time.AfterFunc(5*time.Second, held)
	defer func() { late.Stop(); held() }()
	op := f.runOp(t, ops.OpMove, []string{"a.txt"}, "dest/")
	require.Equal(t, ops.StatusOK, op.Status, "op error: %s", op.Error)
	assert.Equal(t, "mine", readAll(t, f, "dest/a-copy.txt"))
	_, err = f.drv.Stat(context.Background(), "dest/a.txt")
	assert.ErrorIs(t, err, storage.ErrNotFound)
}
