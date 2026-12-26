package ops_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil/opswait"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// whole is every file of abcd under dir.
func whole(dir string) map[string]string {
	want := map[string]string{}
	for n, body := range abcd {
		want[dir+"/"+n] = body
	}
	return want
}

// live says that the rows of src and its files are where they were.
func (f *restartFixture) live(t *testing.T, dir string) {
	t.Helper()
	assert.Nil(t, f.row(t, dir).DeletedAt)
	for n := range abcd {
		if !strings.Contains(n, "/") {
			assert.Nil(t, f.row(t, dir+"/"+n).DeletedAt, n)
		}
	}
}

// A folder goes to an object store's trash one object at a time. A delete that
// is cancelled in the middle leaves none of it there without a row.
func TestDelete_ACancelledFolderIsPutBack(t *testing.T) {
	for name, half := range map[string]bool{"between two files": false, "between a copy and its removal": true} {
		t.Run(name, func(t *testing.T) {
			onRestart(t, func(t *testing.T, f *restartFixture) {
				f.seedFolder(t, "src", abcd)
				f.drv.arm(2, half)
				id := f.submit(t, ops.OpDelete, []string{"src"}, "")
				f.run()
				f.held(t)
				ok, err := f.svc.Cancel(context.Background(), id)
				require.NoError(t, err)
				require.True(t, ok)
				f.drv.arm(-1, false)
				end := statusWithin(t, f.svc, id, opswait.Budget)
				assert.Equal(t, ops.StatusCancelled, end.Status)
				assert.Equal(t, whole("src"), f.tree(t, false))
				f.live(t, "src")
				// The removal that was under way when the cancel came may still
				// reach the storage: the copy stays, and is listed.
				entries, _, err := f.store.ListTrashed(context.Background(), &f.st.ID, 100, 0)
				require.NoError(t, err)
				assert.Len(t, entries, len(f.tree(t, true)), "left in the trash, where no row names it")
				if half {
					assert.Len(t, entries, 1)
				} else {
					assert.Empty(t, entries)
				}
			})
		})
	}
}

func TestDelete_AFolderTheStorageRefusesInTheMiddleIsPutBack(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		f.seedFolder(t, "src", abcd)
		f.drv.refuse = func(src, _ string) error {
			if src == "src/c.txt" {
				return errors.New("the storage refused it")
			}
			return nil
		}
		id := f.submit(t, ops.OpDelete, []string{"src"}, "")
		f.run()
		end := statusWithin(t, f.svc, id, opswait.Budget)
		assert.Equal(t, ops.StatusFailed, end.Status)
		assert.Equal(t, whole("src"), f.tree(t, false))
		assert.Empty(t, f.tree(t, true), "left in the trash, where no row names it")
		f.live(t, "src")
	})
}

// What the storage does not take back either is in the trash's list, and comes
// back from there.
func TestDelete_WhatCannotGoBackIsInTheTrashList(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		ctx := context.Background()
		f.seedFolder(t, "src", abcd)
		f.drv.refuse = func(src, dst string) error {
			if src == "src/c.txt" || strings.HasPrefix(dst, "src/") {
				return errors.New("the storage refused it")
			}
			return nil
		}
		id := f.submit(t, ops.OpDelete, []string{"src"}, "")
		f.run()
		end := statusWithin(t, f.svc, id, opswait.Budget)
		assert.Equal(t, ops.StatusFailed, end.Status)
		f.stop()
		require.NotEmpty(t, f.tree(t, true), "nothing was left in the trash: the test does not show what it is for")

		f.drv.refuse = nil
		svc := trash.New(f.store, func(int64) (storage.Driver, error) { return f.as, nil }, nil)
		entries, _, err := svc.List(ctx, &f.st.ID, 100, 0)
		require.NoError(t, err)
		assert.Len(t, entries, len(f.tree(t, true)), "every file in the trash has its entry")
		for _, e := range entries {
			require.NoError(t, svc.Restore(ctx, e.ID), e.Path)
		}
		assert.Equal(t, whole("src"), f.tree(t, false))
		assert.Empty(t, f.tree(t, true))
		f.live(t, "src")
	})
}

// A server killed while it puts a cancelled delete back goes on with that.
func TestDelete_PuttingBackGoesOnAfterARestart(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		f.seedFolder(t, "src", abcd)
		f.seed(t, "later.txt", "later")
		f.setup = func(s *ops.Service) { s.SetDeleteWorkers(1) }
		f.boot(t)
		f.drv.arm(2, false)
		id := f.submit(t, ops.OpDelete, []string{"src", "later.txt"}, "")
		f.stopInside(t)
		require.NotEmpty(t, f.tree(t, true))
		f.step(t, id, "cancelled", "done")
		end := f.restart(t, id)
		assert.Equal(t, ops.StatusCancelled, end.Status)
		want := whole("src")
		want["later.txt"] = "later"
		assert.Equal(t, want, f.tree(t, false))
		assert.Empty(t, f.tree(t, true))
		f.live(t, "src")
	})
}

// One item whose name stays in use does not keep the others in the trash, and
// is not forgotten there: the job goes on with it later, also when it is
// cancelled once more in between.
func TestDelete_PuttingBackPassesOverANameInUse(t *testing.T) {
	onRestart(t, func(t *testing.T, f *restartFixture) {
		ctx := context.Background()
		items := []string{"one.txt", "two.txt", "three.txt"}
		for _, n := range items {
			f.seed(t, n, n)
		}
		id := f.submit(t, ops.OpDelete, items, "")
		// Killed while a cancelled delete was being put back: all three are in
		// the trash, and no row says so.
		require.NoError(t, f.drv.Driver.Mkdir(ctx, strings.Trim(ops.TrashPrefix, "/")))
		for _, n := range items {
			key := trash.NewKey(n)
			require.NoError(t, f.drv.Driver.Move(ctx, n, key))
			f.step(t, id, "trash:"+n, key)
		}
		f.step(t, id, "cancelled", "done")
		done, err := writehook.Turn(ctx, f.st.ID, "one.txt")
		require.NoError(t, err)
		defer done()

		again := func() {
			ok, err := f.svc.Cancel(ctx, id)
			require.NoError(t, err)
			assert.True(t, ok, "it is being cancelled")
			op, err := f.svc.Get(ctx, id)
			require.NoError(t, err)
			assert.Contains(t, []string{ops.StatusRunning, ops.StatusPending}, op.Status, "the job ended with an item still in the trash")
		}
		again() // it waits for its turn, as it does between two tries

		f.run()
		require.Eventually(t, func() bool { return len(f.tree(t, false)) == 2 }, opswait.Budget, 20*time.Millisecond,
			"the others stayed in the trash")
		assert.Equal(t, map[string]string{"two.txt": "two.txt", "three.txt": "three.txt"}, f.tree(t, false))
		again()
		f.stop()
		done()

		assert.Equal(t, ops.StatusCancelled, f.restart(t, id).Status)
		assert.Equal(t, map[string]string{"one.txt": "one.txt", "two.txt": "two.txt", "three.txt": "three.txt"}, f.tree(t, false))
		assert.Empty(t, f.tree(t, true))
		for _, n := range items {
			require.NotNil(t, f.row(t, n), n)
		}
	})
}
