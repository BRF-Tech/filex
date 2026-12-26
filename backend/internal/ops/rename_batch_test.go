package ops_test

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/nameturn"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/opswait"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

func pairsOf(names ...string) []ops.RenamePair {
	var out []ops.RenamePair
	for i := 0; i+1 < len(names); i += 2 {
		out = append(out, ops.RenamePair{From: names[i], To: names[i+1]})
	}
	return out
}

// runBatch queues pairs, runs the worker and returns the finished row.
func (f *opsFixture) runBatch(t *testing.T, pairs []ops.RenamePair) *ops.Op {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	op, err := f.svc.SubmitRenameBatch(ctx, f.st.ID, pairs)
	require.NoError(t, err)
	return f.finish(t, op.ID)
}

func (f *opsFixture) finish(t *testing.T, id int64) *ops.Op {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go f.svc.Run(ctx)
	defer f.svc.Stop()
	start := time.Now()
	for {
		cur, err := f.svc.Get(ctx, id)
		require.NoError(t, err)
		switch cur.Status {
		case ops.StatusOK, ops.StatusFailed, ops.StatusPartial:
			return cur
		}
		require.True(t, time.Now().Before(start.Add(opswait.Budget)), "op %d did not finish (status %s) %s", id, cur.Status, opswait.Waited(start))
		time.Sleep(10 * time.Millisecond)
	}
}

// idAt is the catalogue row's id at rel: a rename keeps it, and everything
// that hangs from it (versions, shares, comments).
func (f *opsFixture) idAt(t *testing.T, rel string) int64 {
	t.Helper()
	n := f.nodeAt(t, rel)
	require.NotNil(t, n, "no row at %s", rel)
	return n.ID
}

func (f *opsFixture) namesIn(t *testing.T, dir string) []string {
	t.Helper()
	objs, err := f.drv.List(context.Background(), dir)
	require.NoError(t, err)
	var out []string
	for _, o := range objs {
		out = append(out, o.Name)
	}
	return out
}

func TestRenameBatch_AHundredFilesAreOneJob_AndGoBack(t *testing.T) {
	f := newOpsFixture(t)
	f.seedDir(t, "Foto")
	var there, back []ops.RenamePair
	ids := map[string]int64{}
	for i := 1; i <= 100; i++ {
		from, to := fmt.Sprintf("Foto/IMG_%d.jpg", i), fmt.Sprintf("Foto/Tatil %03d.jpg", i)
		f.seedIn(t, "Foto", path.Base(from), from)
		ids[from] = f.idAt(t, from)
		there = append(there, ops.RenamePair{From: from, To: to})
		back = append(back, ops.RenamePair{From: to, To: from})
	}
	op := f.runBatch(t, there)
	require.Equal(t, ops.StatusOK, op.Status, op.Error)
	assert.Equal(t, 100, op.Total)
	assert.Equal(t, 100, op.Done)
	assert.Zero(t, op.Skipped)
	assert.Equal(t, there, op.Renames())
	for _, p := range there {
		assert.Equal(t, p.From, readAll(t, f, p.To))
		assert.Equal(t, ids[p.From], f.idAt(t, p.To), "%s lost its row", p.From)
		assert.Nil(t, f.nodeAt(t, p.From))
	}

	op = f.runBatch(t, back)
	require.Equal(t, ops.StatusOK, op.Status, op.Error)
	for _, p := range there {
		assert.Equal(t, p.From, readAll(t, f, p.From))
		assert.Equal(t, ids[p.From], f.idAt(t, p.From))
	}
	assert.Len(t, f.namesIn(t, "Foto"), 100)
}

// Names that are each other's: a chain in the order that cannot work as
// given, a swap, a ring of three with a tail on it, and a change of case.
func TestRenameBatch_ChainsAndRings(t *testing.T) {
	f := newOpsFixture(t)
	for _, n := range []string{"1", "2", "3", "a", "b", "x", "y", "z", "tail", "case"} {
		f.seedFile(t, n+".txt", n)
	}
	want := map[string]string{ // new name -> what was in it
		"2.txt": "1", "3.txt": "2", "4.txt": "3",
		"b.txt": "a", "a.txt": "b",
		"y.txt": "x", "z.txt": "y", "x.txt": "z",
		"tail2.txt": "tail", "Case.txt": "case",
	}
	ids := map[string]int64{}
	for to, from := range want {
		ids[to] = f.idAt(t, from+".txt")
	}
	op := f.runBatch(t, pairsOf(
		"1.txt", "2.txt", "2.txt", "3.txt", "3.txt", "4.txt",
		"a.txt", "b.txt", "b.txt", "a.txt",
		"x.txt", "y.txt", "y.txt", "z.txt", "z.txt", "x.txt",
		"tail.txt", "tail2.txt", "case.txt", "Case.txt"))
	require.Equal(t, ops.StatusOK, op.Status, op.Error)
	assert.Equal(t, 10, op.Done, "a parked item is counted once")
	for to, body := range want {
		assert.Equal(t, body, readAll(t, f, to), to)
		assert.Equal(t, ids[to], f.idAt(t, to), "%s: the row did not follow its file", to)
	}
	for _, n := range f.namesIn(t, "") {
		assert.False(t, strings.HasPrefix(n, ".filex-rename-"), "a name of the job's own was left: %s", n)
	}
}

// Two folders swap, and what is in them goes with them.
func TestRenameBatch_FoldersSwap(t *testing.T) {
	f := newOpsFixture(t)
	f.seedDir(t, "Eski")
	f.seedDir(t, "Yeni")
	f.seedIn(t, "Eski", "a.txt", "eski")
	f.seedIn(t, "Yeni", "b.txt", "yeni")
	op := f.runBatch(t, pairsOf("Eski", "Yeni", "Yeni", "Eski"))
	require.Equal(t, ops.StatusOK, op.Status, op.Error)
	assert.Equal(t, "eski", readAll(t, f, "Yeni/a.txt"))
	assert.Equal(t, "yeni", readAll(t, f, "Eski/b.txt"))
	assert.NotNil(t, f.nodeAt(t, "Yeni/a.txt"))
	assert.NotNil(t, f.nodeAt(t, "Eski/b.txt"))
	assert.Nil(t, f.nodeAt(t, "Eski/a.txt"))
}

// A name taken between the preview and the job keeps what holds it; the other
// items are renamed, and the row names the one that was not.
func TestRenameBatch_ANameTakenMeanwhile(t *testing.T) {
	f := newOpsFixture(t)
	f.seedFile(t, "a.txt", "a")
	f.seedFile(t, "b.txt", "b")
	f.seedFile(t, "new-b.txt", "somebody else's")
	op := f.runBatch(t, pairsOf("a.txt", "new-a.txt", "b.txt", "new-b.txt"))
	require.Equal(t, ops.StatusPartial, op.Status)
	assert.Equal(t, "name_taken", op.ErrorCode)
	assert.Contains(t, op.Error, `"b.txt"`)
	assert.Equal(t, 1, op.Done)
	assert.Equal(t, 1, op.Failed)
	assert.Equal(t, "somebody else's", readAll(t, f, "new-b.txt"))
	assert.Equal(t, "b", readAll(t, f, "b.txt"))
	assert.Equal(t, "a", readAll(t, f, "new-a.txt"))
}

// A ring one of whose items is gone: the item that was parked has its old
// name again, not the job's.
func TestRenameBatch_AParkedItemThatCannotGoOn_GoesHome(t *testing.T) {
	f, _ := newLaneFixture(t, func(d *local.Driver) storage.Driver { return stuck{Driver: d, path: "b.txt"} })
	f.seedFile(t, "a.txt", "a")
	f.seedFile(t, "b.txt", "b")
	id := f.idAt(t, "a.txt")
	op := f.runBatch(t, pairsOf("a.txt", "b.txt", "b.txt", "a.txt"))
	require.Equal(t, ops.StatusFailed, op.Status)
	assert.Equal(t, 2, op.Failed)
	assert.Equal(t, "a", readAll(t, f, "a.txt"))
	assert.Equal(t, id, f.idAt(t, "a.txt"))
	assert.ElementsMatch(t, []string{"a.txt", "b.txt"}, f.namesIn(t, ""))
}

// A ring of three whose middle step fails: the item already renamed gives the
// parked one's name back first, and nobody keeps a name of the job's own.
func TestRenameBatch_ARingThatCannotGoOn_IsUndoneAsAWhole(t *testing.T) {
	f, _ := newLaneFixture(t, func(d *local.Driver) storage.Driver { return stuck{Driver: d, path: "b.txt"} })
	ids := map[string]int64{}
	for _, n := range []string{"a", "b", "c", "other"} {
		f.seedFile(t, n+".txt", n)
		ids[n] = f.idAt(t, n+".txt")
	}
	// Parked: a. c takes its name, b cannot move, a cannot arrive.
	op := f.runBatch(t, pairsOf("a.txt", "b.txt", "b.txt", "c.txt", "c.txt", "a.txt", "other.txt", "new.txt"))
	require.Equal(t, ops.StatusPartial, op.Status)
	assert.Equal(t, 1, op.Done, "the item outside the ring")
	assert.Equal(t, 3, op.Failed)
	for _, n := range []string{"a", "b", "c"} {
		assert.Equal(t, n, readAll(t, f, n+".txt"))
		assert.Equal(t, ids[n], f.idAt(t, n+".txt"), n)
		assert.Contains(t, op.Error, `"`+n+`.txt"`)
	}
	assert.Equal(t, "other", readAll(t, f, "new.txt"))
	assert.ElementsMatch(t, []string{"a.txt", "b.txt", "c.txt", "new.txt"}, f.namesIn(t, ""))
}

// The parked item's old name is somebody else's by the time it goes back: it
// gets a name a person can find it under, and the job says which.
func TestRenameBatch_AParkedItemWithNoHome_GetsANameThatShows(t *testing.T) {
	f, _ := newLaneFixture(t, func(d *local.Driver) storage.Driver {
		return stuck{Driver: d, path: "b.txt", after: func(src, dst string) {
			if src == "a.txt" && dst == "c.txt" {
				_ = d.Write(context.Background(), "a.txt", strings.NewReader("somebody else's"), -1)
			}
		}}
	})
	for _, n := range []string{"a", "b", "c"} {
		f.seedFile(t, n+".txt", n)
	}
	id := f.idAt(t, "a.txt")
	op := f.runBatch(t, pairsOf("a.txt", "b.txt", "b.txt", "c.txt", "c.txt", "a.txt"))
	require.Equal(t, ops.StatusFailed, op.Status)
	assert.Equal(t, "rename_left_name", op.ErrorCode)
	assert.Contains(t, op.ErrorText, "a (2).txt")
	assert.Equal(t, "somebody else's", readAll(t, f, "a.txt"))
	assert.Equal(t, "a", readAll(t, f, "a (2).txt"))
	assert.Equal(t, id, f.idAt(t, "a (2).txt"))
	assert.ElementsMatch(t, []string{"a.txt", "a (2).txt", "b.txt", "c.txt"}, f.namesIn(t, ""))
}

// A name that is in use for longer than a job waits is looked at and found free:
// the item does not stay under the job's own name for it, which no listing
// shows. Every item that is not called what it was is named to the person.
func TestRenameBatch_AHomeThatStaysInUse_GetsANameThatShows(t *testing.T) {
	was := writehook.TurnWait
	writehook.TurnWait = 100 * time.Millisecond
	t.Cleanup(func() { writehook.TurnWait = was })
	for name, c := range map[string]struct {
		writing string // written to from the moment the ring frees it, until the end
		code    string
		names   map[string]string // new name -> what is in it
	}{
		"the parked item's": {"a.txt", "rename_left_name", map[string]string{"a (2).txt": "a"}},
		"another item's":    {"c.txt", "rename_left_names", map[string]string{"a (2).txt": "a", "a.txt": "c"}},
	} {
		t.Run(name, func(t *testing.T) {
			var f *opsFixture
			f, _ = newLaneFixture(t, func(d *local.Driver) storage.Driver {
				return stuck{Driver: d, path: "b.txt", after: func(src, dst string) {
					// Not when a.txt is parked: c.txt takes its name first.
					if src != c.writing || strings.HasPrefix(dst, ".filex-rename-") {
						return
					}
					done, err := writehook.Turn(context.Background(), f.st.ID, c.writing)
					if assert.NoError(t, err) {
						t.Cleanup(done)
					}
				}}
			})
			for _, n := range []string{"a", "b", "c"} {
				f.seedFile(t, n+".txt", n)
			}
			op := f.runBatch(t, pairsOf("a.txt", "b.txt", "b.txt", "c.txt", "c.txt", "a.txt"))
			require.Equal(t, ops.StatusFailed, op.Status)
			assert.Equal(t, c.code, op.ErrorCode, op.Error)
			for at, body := range c.names {
				assert.Equal(t, body, readAll(t, f, at))
				assert.Contains(t, op.ErrorText, at)
			}
			for _, n := range f.namesIn(t, "") {
				assert.False(t, strings.HasPrefix(n, ".filex-rename-"), "left under the job's own name: %s", n)
			}
		})
	}
}

// halfFolder is an object store that stops in the middle of one folder's move,
// and does not take the moved half back.
type halfFolder struct {
	*local.Driver
	to   string  // how the name it was moving to begins
	from *string // where the folder it stopped at was
}

func (d halfFolder) Move(ctx context.Context, src, dst string) error {
	switch {
	case strings.HasPrefix(dst, d.to) && *d.from == "":
		*d.from = src
		if err := d.Driver.Move(ctx, src+"/1.txt", dst+"/1.txt"); err != nil {
			return err
		}
		return errors.New("the storage stopped in the middle")
	case strings.HasPrefix(src, d.to) && dst == *d.from:
		return errors.New("the storage does not take it back")
	}
	return d.Driver.Move(ctx, src, dst)
}

// A folder of a ring that is in two places: the job says which two, and what
// the others are called now, and never the job's own name for one.
func TestRenameBatch_AHalfMovedFolderIsNamedWhereItIs(t *testing.T) {
	for name, c := range map[string]struct {
		pairs []ops.RenamePair
		to    string
		code  string
		files map[string]string
		says  []string
	}{
		"in the middle of the ring": {pairsOf("a", "b", "b", "c", "c", "a"), "c", "rename_half_left_names",
			map[string]string{"c/1.txt": "b1", "b/2.txt": "b2", "a/1.txt": "c1", "a (2)/1.txt": "a1"},
			[]string{"“b” is in two places", "it is at “c”", "“c” → “a”", "“a” → “a (2)”"}},
		"the parked item's own step": {pairsOf("a", "b", "b", "a"), "b", "rename_half_left_names",
			map[string]string{"b/1.txt": "a1", "a (2)/2.txt": "a2", "a/1.txt": "b1"},
			[]string{"“a (2)” is in two places", "it is at “b”", "“b” → “a”", "“a” → “a (2)”"}},
		"the first step": {pairsOf("a", "b", "b", "a"), ".filex-rename-", "rename_half_left",
			map[string]string{"a (2)/1.txt": "a1", "a/2.txt": "a2", "b/1.txt": "b1", "b/2.txt": "b2"},
			[]string{"“a” is in two places", "it is at “a (2)”"}},
		"the first step, of an item with a row": {pairsOf("a", "b", "b", "a"), ".filex-rename-", "rename_half_left",
			map[string]string{"a (2)/1.txt": "a1", "a/2.txt": "a2", "b/1.txt": "b1", "b/2.txt": "b2"},
			[]string{"“a” is in two places", "it is at “a (2)”"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := newLaneFixture(t, func(d *local.Driver) storage.Driver { return halfFolder{Driver: d, to: c.to, from: new(string)} })
			for i, p := range c.pairs {
				f.seedDir(t, p.From)
				if strings.HasSuffix(name, "with a row") {
					c.pairs[i].Node = f.idAt(t, p.From)
				}
				for _, n := range []string{"1", "2"} {
					f.seedIn(t, p.From, n+".txt", p.From+n)
				}
			}
			op := f.runBatch(t, c.pairs)
			require.Equal(t, ops.StatusFailed, op.Status)
			assert.Equal(t, c.code, op.ErrorCode, op.Error)
			for _, say := range c.says {
				assert.Contains(t, op.ErrorText, say)
			}
			assert.NotContains(t, op.ErrorText, ".filex-rename-")
			for at, body := range c.files {
				assert.Equal(t, body, readAll(t, f, at), at)
			}
		})
	}
}

// Stopped while a ring was being undone, and after its last item had arrived:
// the next start tells the two apart, and ends each the way it was going.
func TestRenameBatch_ARestartInTheMiddleOfARing(t *testing.T) {
	ctx := context.Background()
	ring := pairsOf("a.txt", "b.txt", "b.txt", "c.txt", "c.txt", "a.txt")
	for name, c := range map[string]struct {
		before func(t *testing.T, move func(from, to string, rows bool), tmp string)
		row    string
		status string
		want   map[string]string
	}{
		"the parked item is not home yet": {
			before: func(t *testing.T, move func(string, string, bool), tmp string) { move("a.txt", tmp, true) },
			row:    `failed=3, skipped=1`, status: ops.StatusFailed,
			want: map[string]string{"a.txt": "a", "b.txt": "b", "c.txt": "c"},
		},
		"two of them are not": {
			before: func(t *testing.T, move func(string, string, bool), tmp string) {
				move("a.txt", tmp, true)
				move("c.txt", "a.txt", true)
			},
			row: `failed=3, skipped=1`, status: ops.StatusFailed,
			want: map[string]string{"a.txt": "a", "b.txt": "b", "c.txt": "c"},
		},
		"home, its row not": {
			before: func(t *testing.T, move func(string, string, bool), tmp string) {
				move("a.txt", tmp, true)
				move(tmp, "a.txt", false)
			},
			row: `failed=3, skipped=1`, status: ops.StatusFailed,
			want: map[string]string{"a.txt": "a", "b.txt": "b", "c.txt": "c"},
		},
		"the last step arrived, its row not": {
			before: func(t *testing.T, move func(string, string, bool), tmp string) {
				move("a.txt", tmp, true)
				move("c.txt", "a.txt", true)
				move("b.txt", "c.txt", true)
				move(tmp, "b.txt", false)
			},
			row: `done=2, skipped=1`, status: ops.StatusOK,
			want: map[string]string{"b.txt": "a", "c.txt": "b", "a.txt": "c"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, sqlDB := newLaneFixture(t, func(d *local.Driver) storage.Driver { return d })
			ids := map[string]int64{}
			pairs := append([]ops.RenamePair(nil), ring...)
			for i, n := range []string{"a", "b", "c"} {
				f.seedFile(t, n+".txt", n)
				ids[n] = f.idAt(t, n+".txt")
				pairs[i].Node = ids[n]
			}
			op, err := f.svc.SubmitRenameBatch(ctx, f.st.ID, pairs)
			require.NoError(t, err)
			assert.Equal(t, pairs, op.Renames(), "the rows' ids are on the job")
			c.before(t, func(from, to string, rows bool) {
				require.NoError(t, f.drv.Move(ctx, from, to))
				if rows {
					f.manager(f.store).SyncRenameRows(ctx, f.st.ID, from, to)
				}
			}, fmt.Sprintf(".filex-rename-%d-0", op.ID))
			_, err = sqlDB.ExecContext(ctx, `UPDATE pending_ops SET status='running', started_at=CURRENT_TIMESTAMP, `+c.row+` WHERE id=?`, op.ID)
			require.NoError(t, err)
			require.NoError(t, f.svc.Migrate(ctx))

			done := f.finish(t, op.ID)
			assert.Equal(t, c.status, done.Status, done.Error)
			for at, body := range c.want {
				assert.Equal(t, body, readAll(t, f, at), at)
				assert.Equal(t, ids[body], f.idAt(t, at), at)
			}
			assert.Len(t, f.namesIn(t, ""), 3)
		})
	}
}

// An item of the ring was deleted by somebody else, and the server stopped
// while the others were on their way home: what is home stays, and is not
// given the deleted one's name.
func TestRenameBatch_ARestartDoesNotNameOneItemAfterAnother(t *testing.T) {
	ctx := context.Background()
	f, sqlDB := newLaneFixture(t, func(d *local.Driver) storage.Driver { return d })
	pairs := pairsOf("a.txt", "b.txt", "b.txt", "c.txt", "c.txt", "d.txt", "d.txt", "a.txt")
	for i, n := range []string{"a", "b", "c", "d"} {
		f.seedFile(t, n+".txt", n)
		pairs[i].Node = f.idAt(t, n+".txt")
	}
	op, err := f.svc.SubmitRenameBatch(ctx, f.st.ID, pairs)
	require.NoError(t, err)
	// a is parked; d and c had moved and are home again; b -> c never ran.
	tmp := fmt.Sprintf(".filex-rename-%d-0", op.ID)
	require.NoError(t, f.drv.Move(ctx, "a.txt", tmp))
	f.manager(f.store).SyncRenameRows(ctx, f.st.ID, "a.txt", tmp)
	require.NoError(t, f.drv.Delete(ctx, "b.txt"))
	require.NoError(t, f.store.SoftDeleteNode(ctx, pairs[1].Node))
	_, err = sqlDB.ExecContext(ctx, `UPDATE pending_ops SET status='running', started_at=CURRENT_TIMESTAMP, failed=4, skipped=1 WHERE id=?`, op.ID)
	require.NoError(t, err)
	require.NoError(t, f.svc.Migrate(ctx))

	assert.Equal(t, ops.StatusFailed, f.finish(t, op.ID).Status)
	assert.ElementsMatch(t, []string{"a.txt", "c.txt", "d.txt"}, f.namesIn(t, ""))
	for i, n := range map[int]string{0: "a", 2: "c", 3: "d"} {
		assert.Equal(t, n, readAll(t, f, n+".txt"))
		assert.Equal(t, pairs[i].Node, f.idAt(t, n+".txt"), n)
	}
}

// An object store that copies and then cannot delete: the file is at both
// names. The job says so, and leaves no copy under a name of its own.
func TestRenameBatch_ACopyThatStayedBehind(t *testing.T) {
	copies := func(when func(src string) bool) func(*local.Driver) storage.Driver {
		return func(d *local.Driver) storage.Driver { return halfMover{Driver: d, when: when} }
	}
	t.Run("one item", func(t *testing.T) {
		f, _ := newLaneFixture(t, copies(func(src string) bool { return src == "a.txt" }))
		f.seedFile(t, "a.txt", "a")
		op := f.runBatch(t, pairsOf("a.txt", "new.txt"))
		require.Equal(t, ops.StatusFailed, op.Status)
		assert.Equal(t, "rename_copy_left", op.ErrorCode)
		assert.Contains(t, op.ErrorText, "new.txt")
		assert.Contains(t, op.Error, `a copy of "a.txt" is at "new.txt"`)
	})
	t.Run("the parking of a ring", func(t *testing.T) {
		f, _ := newLaneFixture(t, copies(func(src string) bool { return src == "a.txt" }))
		f.seedFile(t, "a.txt", "a")
		f.seedFile(t, "b.txt", "b")
		op := f.runBatch(t, pairsOf("a.txt", "b.txt", "b.txt", "a.txt"))
		require.Equal(t, ops.StatusFailed, op.Status)
		// The storage may still carry out the delete it did not answer for:
		// the copy is then all there is of the file.
		assert.ElementsMatch(t, []string{"a.txt", "b.txt", "a (2).txt"}, f.namesIn(t, ""))
		assert.Equal(t, "a", readAll(t, f, "a (2).txt"))
		assert.Equal(t, "rename_copy_left", op.ErrorCode)
		assert.Contains(t, op.ErrorText, "a (2).txt")
	})
	t.Run("another item of a ring", func(t *testing.T) {
		f, _ := newLaneFixture(t, copies(func(src string) bool { return src == "b.txt" }))
		pairs := pairsOf("a.txt", "b.txt", "b.txt", "c.txt", "c.txt", "a.txt")
		for i, n := range []string{"a", "b", "c"} {
			f.seedFile(t, n+".txt", n)
			pairs[i].Node = f.idAt(t, n+".txt")
		}
		op := f.runBatch(t, pairs)
		require.Equal(t, ops.StatusFailed, op.Status)
		assert.ElementsMatch(t, []string{"a.txt", "b.txt", "c.txt", "b (2).txt"}, f.namesIn(t, ""), "the copy is in nobody's way home")
		for i, n := range []string{"a", "b", "c"} {
			assert.Equal(t, n, readAll(t, f, n+".txt"))
			assert.Equal(t, pairs[i].Node, f.idAt(t, n+".txt"), n)
		}
	})
	t.Run("a parking a stop cut off", func(t *testing.T) {
		ctx := context.Background()
		f, sqlDB := newLaneFixture(t, func(d *local.Driver) storage.Driver { return d })
		pairs := pairsOf("a.txt", "b.txt", "b.txt", "a.txt")
		for i, n := range []string{"a", "b"} {
			f.seedFile(t, n+".txt", n)
			pairs[i].Node = f.idAt(t, n+".txt")
		}
		op, err := f.svc.SubmitRenameBatch(ctx, f.st.ID, pairs)
		require.NoError(t, err)
		require.NoError(t, f.drv.Copy(ctx, "a.txt", fmt.Sprintf(".filex-rename-%d-0", op.ID)))
		_, err = sqlDB.ExecContext(ctx, `UPDATE pending_ops SET status='running', started_at=CURRENT_TIMESTAMP WHERE id=?`, op.ID)
		require.NoError(t, err)
		require.NoError(t, f.svc.Migrate(ctx))
		done := f.finish(t, op.ID)
		assert.Equal(t, "rename_copy_left", done.ErrorCode)
		assert.ElementsMatch(t, []string{"a.txt", "b.txt", "a (2).txt"}, f.namesIn(t, ""))
		assert.Equal(t, pairs[0].Node, f.idAt(t, "a.txt"))
	})
	t.Run("one file at two spellings is no copy", func(t *testing.T) {
		f, _ := newLaneFixture(t, func(d *local.Driver) storage.Driver { return caseBlind{d} })
		f.seedFile(t, "a.txt", "a")
		op := f.runBatch(t, pairsOf("a.txt", "A.txt"))
		require.Equal(t, ops.StatusFailed, op.Status)
		assert.NotEqual(t, "rename_copy_left", op.ErrorCode)
		assert.NotContains(t, op.Error, "a copy of")
	})
	t.Run("the way home", func(t *testing.T) {
		f, _ := newLaneFixture(t, func(d *local.Driver) storage.Driver {
			return stuckMover{halfMover: halfMover{Driver: d, when: func(src string) bool { return strings.HasPrefix(src, ".filex-rename-") }}, path: "b.txt"}
		})
		f.seedFile(t, "a.txt", "a")
		f.seedFile(t, "b.txt", "b")
		id := f.idAt(t, "a.txt")
		op := f.runBatch(t, pairsOf("a.txt", "b.txt", "b.txt", "a.txt"))
		require.Equal(t, ops.StatusFailed, op.Status)
		assert.ElementsMatch(t, []string{"a.txt", "b.txt"}, f.namesIn(t, ""))
		assert.Equal(t, "a", readAll(t, f, "a.txt"))
		assert.Equal(t, id, f.idAt(t, "a.txt"))
	})
}

// The storage moved the file and its answer was lost: moved is moved, forward
// and on the way home, and the row goes with the file.
func TestRenameBatch_AMoveWhoseAnswerWasLost(t *testing.T) {
	t.Run("forward", func(t *testing.T) {
		f, _ := newLaneFixture(t, func(d *local.Driver) storage.Driver {
			return deafMover{Driver: d, when: func(string) bool { return true }}
		})
		f.seedFile(t, "a.txt", "a")
		id := f.idAt(t, "a.txt")
		op := f.runBatch(t, pairsOf("a.txt", "new.txt"))
		assert.Equal(t, ops.StatusOK, op.Status, op.Error)
		assert.Equal(t, id, f.idAt(t, "new.txt"))
	})
	t.Run("home", func(t *testing.T) {
		f, _ := newLaneFixture(t, func(d *local.Driver) storage.Driver {
			return stuckDeaf{deafMover: deafMover{Driver: d, when: func(src string) bool { return strings.HasPrefix(src, ".filex-rename-") }}, path: "b.txt"}
		})
		f.seedFile(t, "a.txt", "a")
		f.seedFile(t, "b.txt", "b")
		id := f.idAt(t, "a.txt")
		op := f.runBatch(t, pairsOf("a.txt", "b.txt", "b.txt", "a.txt"))
		require.Equal(t, ops.StatusFailed, op.Status)
		assert.NotEqual(t, "rename_left_name", op.ErrorCode)
		assert.ElementsMatch(t, []string{"a.txt", "b.txt"}, f.namesIn(t, ""))
		assert.Equal(t, id, f.idAt(t, "a.txt"))
	})
}

// One rename at a time per name: a step waits for a rename somebody is making
// onto its new name, and then finds that name taken.
func TestRenameBatch_WaitsForARenameOfTheSameName(t *testing.T) {
	ctx := context.Background()
	f := newOpsFixture(t)
	f.seedFile(t, "x.txt", "x")
	letGo := nameturn.Renames.Wait(f.st.ID, "New.txt")
	op, err := f.svc.SubmitRenameBatch(ctx, f.st.ID, pairsOf("x.txt", "new.txt"))
	require.NoError(t, err)
	run, cancel := context.WithCancel(ctx)
	go f.svc.Run(run)
	require.Eventually(t, func() bool {
		cur, err := f.svc.Get(ctx, op.ID)
		return err == nil && cur.Status == ops.StatusRunning
	}, opsWait, 5*time.Millisecond)
	time.Sleep(150 * time.Millisecond)
	assert.True(t, storage.Exists(ctx, f.drv, "x.txt"), "the step did not wait for the name")
	f.seedFile(t, "new.txt", "somebody else's")
	letGo()
	require.Eventually(t, func() bool {
		cur, err := f.svc.Get(ctx, op.ID)
		return err == nil && cur.Status == ops.StatusFailed
	}, opsWait, 5*time.Millisecond)
	cancel()
	f.svc.Stop()
	assert.Equal(t, "x", readAll(t, f, "x.txt"))
	assert.Equal(t, "somebody else's", readAll(t, f, "new.txt"))
}

// Another item at the path by the time the job is there is not the one the
// rename was asked for.
func TestRenameBatch_LeavesAnotherItemAlone(t *testing.T) {
	f := newOpsFixture(t)
	f.seedFile(t, "a.txt", "a")
	f.seedFile(t, "b.txt", "b")
	pairs := pairsOf("a.txt", "new-a.txt", "b.txt", "new-b.txt")
	pairs[0].Node, pairs[1].Node = f.idAt(t, "a.txt")+1000, f.idAt(t, "b.txt")
	op := f.runBatch(t, pairs)
	require.Equal(t, ops.StatusPartial, op.Status)
	assert.Equal(t, "rename_other_item", op.ErrorCode)
	assert.Equal(t, "a", readAll(t, f, "a.txt"))
	assert.Equal(t, "b", readAll(t, f, "new-b.txt"))
}

// A process that died in the middle: the next start goes on at the step the
// row says, and does not take a name the job itself gave for a taken one.
func TestRenameBatch_GoesOnAfterARestart(t *testing.T) {
	ctx := context.Background()
	f, sqlDB := newLaneFixture(t, func(d *local.Driver) storage.Driver { return d })
	for _, n := range []string{"1", "2", "3"} {
		f.seedFile(t, n+".txt", n)
	}
	op, err := f.svc.SubmitRenameBatch(ctx, f.st.ID, pairsOf("1.txt", "2.txt", "2.txt", "3.txt", "3.txt", "4.txt"))
	require.NoError(t, err)
	// 3 -> 4 is on the row; 2 -> 3 moved its bytes and nothing else did.
	require.NoError(t, f.drv.Move(ctx, "3.txt", "4.txt"))
	f.manager(f.store).SyncRenameRows(ctx, f.st.ID, "3.txt", "4.txt")
	require.NoError(t, f.drv.Move(ctx, "2.txt", "3.txt"))
	_, err = sqlDB.ExecContext(ctx, `UPDATE pending_ops SET status='running', started_at=CURRENT_TIMESTAMP, done=1 WHERE id=?`, op.ID)
	require.NoError(t, err)
	require.NoError(t, f.svc.Migrate(ctx))

	done := f.finish(t, op.ID)
	require.Equal(t, ops.StatusOK, done.Status, done.Error)
	assert.Equal(t, 3, done.Done)
	for to, body := range map[string]string{"2.txt": "1", "3.txt": "2", "4.txt": "3"} {
		assert.Equal(t, body, readAll(t, f, to))
		assert.NotNil(t, f.nodeAt(t, to), "no row at %s", to)
	}
	assert.Nil(t, f.nodeAt(t, "1.txt"))
}

// Stopped between two steps: the step that had not begun does not take a name
// somebody else's file was given meanwhile.
func TestRenameBatch_ARestartDoesNotReplaceAFile(t *testing.T) {
	ctx := context.Background()
	f, sqlDB := newLaneFixture(t, func(d *local.Driver) storage.Driver { return d })
	f.seedFile(t, "a.txt", "a")
	op, err := f.svc.SubmitRenameBatch(ctx, f.st.ID, pairsOf("a.txt", "new.txt"))
	require.NoError(t, err)
	f.seedFile(t, "new.txt", "somebody else's")
	_, err = sqlDB.ExecContext(ctx, `UPDATE pending_ops SET status='running', started_at=CURRENT_TIMESTAMP WHERE id=?`, op.ID)
	require.NoError(t, err)
	require.NoError(t, f.svc.Migrate(ctx))

	done := f.finish(t, op.ID)
	assert.Equal(t, ops.StatusFailed, done.Status)
	assert.Equal(t, "somebody else's", readAll(t, f, "new.txt"))
	assert.Equal(t, "a", readAll(t, f, "a.txt"))
}

// Claimed and not begun when the server stops: it waits as it did before, and
// can be cancelled.
func TestRenameBatch_AStopBeforeTheFirstStepPutsTheJobBack(t *testing.T) {
	ctx := context.Background()
	f, _ := newLaneFixture(t, func(d *local.Driver) storage.Driver { return d })
	f.seedFile(t, "a.txt", "a")
	op, err := f.svc.SubmitRenameBatch(ctx, f.st.ID, pairsOf("a.txt", "b.txt"))
	require.NoError(t, err)
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	claimed := make(chan struct{})
	restore := ops.SetClaimHook(func(int64) { cancel(); close(claimed) })
	go f.svc.Run(run)
	<-claimed
	f.svc.Stop()
	restore()
	mid, err := f.svc.Get(ctx, op.ID)
	require.NoError(t, err)
	assert.Equal(t, ops.StatusPending, mid.Status, "nothing of it had begun")
	assert.Nil(t, mid.StartedAt)

	assert.Equal(t, ops.StatusOK, f.finish(t, op.ID).Status)
	assert.Equal(t, "a", readAll(t, f, "b.txt"))
}

// How it ended is written until it lands, as every job's end is.
func TestRenameBatch_AnEndThatFailsToBeWrittenIsWrittenLater(t *testing.T) {
	ctx := context.Background()
	f, sqlDB := newLaneFixture(t, func(d *local.Driver) storage.Driver { return d })
	f.seedFile(t, "a.txt", "a")
	op, err := f.svc.SubmitRenameBatch(ctx, f.st.ID, pairsOf("a.txt", "b.txt"))
	require.NoError(t, err)
	answer := refuse(t, sqlDB, ops.StatusOK)
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	go f.svc.Run(run)
	defer f.svc.Stop()
	require.Eventually(t, func() bool { return storage.Exists(ctx, f.drv, "b.txt") }, opsWait, 5*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, ops.StatusRunning, rawStatus(t, sqlDB, op.ID))
	var owner string
	require.NoError(t, sqlDB.QueryRowContext(ctx, `SELECT owner FROM pending_ops WHERE id=?`, op.ID).Scan(&owner))
	assert.NotEmpty(t, owner, "its end is owed: nobody takes the job up to run it again")
	answer()
	end := statusWithin(t, f.svc, op.ID, 20*time.Second)
	assert.Equal(t, ops.StatusOK, end.Status)
	assert.Equal(t, 1, end.Done)
}

func TestSubmitRenameBatch_RefusesWhatItCannotRun(t *testing.T) {
	f := newOpsFixture(t)
	ctx := context.Background()
	for name, pairs := range map[string][]ops.RenamePair{
		"nothing":               nil,
		"no change":             pairsOf("a", "a"),
		"another folder":        pairsOf("a", "b/a"),
		"one name twice":        pairsOf("a", "c", "b", "c"),
		"one item twice":        pairsOf("a", "c", "a", "d"),
		"filex's own name":      pairsOf("a", ".filex-trash"),
		"an encryption":         pairsOf("a.txt", "a.txt.fxe"),
		"an encrypted folder's": pairsOf("a.json", ".filex-e2e.json"),
	} {
		_, err := f.svc.SubmitRenameBatch(ctx, f.st.ID, pairs)
		assert.Error(t, err, name)
	}
	many := make([]ops.RenamePair, 0, ops.MaxRenameBatch)
	long := strings.Repeat("ö", 100)
	for i := range ops.MaxRenameBatch {
		many = append(many, ops.RenamePair{From: fmt.Sprintf("%s%d", long, i), To: fmt.Sprintf("%s-%d", long, i)})
	}
	_, err := f.svc.SubmitRenameBatch(ctx, f.st.ID, many)
	assert.ErrorIs(t, err, ops.ErrRenameBatchTooLarge, "a row MySQL's TEXT cannot hold")
	_, err = f.svc.Submit(ctx, ops.OpRenameBatch, f.st.ID, []string{"a"}, "b")
	assert.Error(t, err, "the general door queued a batch nobody judged")
	list, err := f.svc.List(ctx, "")
	require.NoError(t, err)
	assert.Empty(t, list)
}

// halfMover copies what `when` names and then fails to delete the old one.
type halfMover struct {
	*local.Driver
	when func(src string) bool
}

func (d halfMover) Move(ctx context.Context, src, dst string) error {
	if !d.when(src) {
		return d.Driver.Move(ctx, src, dst)
	}
	if err := d.Driver.Copy(ctx, src, dst); err != nil {
		return err
	}
	return errors.New("the old object could not be deleted")
}

// caseBlind is a disk that does not tell case apart, and will not move.
type caseBlind struct{ *local.Driver }

func (d caseBlind) Stat(ctx context.Context, p string) (storage.Object, error) {
	return d.Driver.Stat(ctx, strings.ToLower(p))
}

func (d caseBlind) Move(context.Context, string, string) error {
	return errors.New("the disk would not let go of it")
}

// deafMover moves what `when` names and loses the answer.
type deafMover struct {
	*local.Driver
	when func(src string) bool
}

func (d deafMover) Move(ctx context.Context, src, dst string) error {
	if err := d.Driver.Move(ctx, src, dst); err != nil || !d.when(src) {
		return err
	}
	return errors.New("timed out")
}

// stuckMover is halfMover that will not move one path at all.
type stuckMover struct {
	halfMover
	path string
}

func (d stuckMover) Move(ctx context.Context, src, dst string) error {
	if src == d.path {
		return errors.New("the disk would not let go of it")
	}
	return d.halfMover.Move(ctx, src, dst)
}

// stuckDeaf is deafMover that will not move one path at all.
type stuckDeaf struct {
	deafMover
	path string
}

func (d stuckDeaf) Move(ctx context.Context, src, dst string) error {
	if src == d.path {
		return errors.New("the disk would not let go of it")
	}
	return d.deafMover.Move(ctx, src, dst)
}

// stuck is a disk that will not move one path.
type stuck struct {
	*local.Driver
	path string
	// after, when set, is told of every move that went through.
	after func(src, dst string)
}

func (d stuck) Move(ctx context.Context, src, dst string) error {
	if src == d.path {
		return errors.New("the disk would not let go of it")
	}
	err := d.Driver.Move(ctx, src, dst)
	if err == nil && d.after != nil {
		d.after(src, dst)
	}
	return err
}

// A bulk rename whose server died goes on in one that lives, without a start,
// at the step the row says.
func TestLease_ADeadServersBulkRenameGoesOn(t *testing.T) {
	ctx := context.Background()
	f, sqlDB := newLaneFixture(t, func(d *local.Driver) storage.Driver { return d })
	run, cancel := context.WithCancel(ctx)
	t.Cleanup(func() { cancel(); f.svc.Stop() })
	go f.svc.Run(run)
	f.seedFile(t, "a.txt", "a")
	op, err := f.svc.SubmitRenameBatch(ctx, f.st.ID, pairsOf("a.txt", "b.txt"))
	require.NoError(t, err)
	require.Equal(t, ops.StatusOK, statusWithin(t, f.svc, op.ID, opswait.Budget).Status)
	// The same row, as a server that died before its only step left it.
	require.NoError(t, f.drv.Move(ctx, "b.txt", "a.txt"))
	f.manager(f.store).SyncRenameRows(ctx, f.st.ID, "b.txt", "a.txt")
	_, err = sqlDB.ExecContext(ctx, `UPDATE pending_ops SET done=0, finished_at=NULL WHERE id=?`, op.ID)
	require.NoError(t, err)
	require.NoError(t, f.svc.Held(ctx, op.ID, "dead.1", -time.Minute, 1, 0))

	done := statusWithin(t, f.svc, op.ID, opswait.Budget)
	require.Equal(t, ops.StatusOK, done.Status, done.Error)
	assert.Equal(t, 1, done.Done)
	assert.Equal(t, "a", readAll(t, f, "b.txt"))
	assert.Zero(t, rowLease(t, f.svc, op.ID).Crashes, "a step done is further than the run before")
}
