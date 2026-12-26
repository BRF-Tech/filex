package sync_test

// An entry the storage holds under another letter case than its row has is the
// row's entry, not a new one beside a deleted one (respell.go).

import (
	"context"
	"path"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// heldAs is what a driver answers for asked when the storage holds it as as.
func heldAs(asked, as string) error {
	return storage.NotThere(storage.AsHeld(context.Background(), asked,
		func(_ context.Context, dir, name string) (string, error) {
			n := len(strings.Split(strings.Trim(path.Join(dir, name), "/"), "/"))
			return strings.Split(as, "/")[n-1], nil
		}))
}

func fileObj(p string) storage.Object {
	return storage.Object{Path: p, Name: path.Base(p), Kind: storage.KindFile, Size: 1}
}

func dirObj(p string) storage.Object {
	return storage.Object{Path: p, Name: path.Base(p), Kind: storage.KindDirectory}
}

func versionOf(t *testing.T, store db.Store, n *model.Node) {
	t.Helper()
	_, err := store.CreateNodeVersion(context.Background(), &model.NodeVersion{NodeID: n.ID, VersionN: 1, StorageKey: ".versions/x/1", Size: 1})
	require.NoError(t, err)
}

func versions(t *testing.T, store db.Store, id int64) int {
	t.Helper()
	v, err := store.ListNodeVersions(context.Background(), id)
	require.NoError(t, err)
	return len(v)
}

func TestScan_AFileInAnotherLetterCaseKeepsItsRow(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	d := &scriptDriver{
		list: map[string][]storage.Object{"": {fileObj("may.txt")}},
		statErr: map[string]error{
			"May.txt":  heldAs("May.txt", "may.txt"),
			"June.txt": storage.ErrNotFound,
		},
	}
	st := scriptStorage(t, store, d)
	may := seedRowUnder(t, store, st, "/May.txt", model.NodeTypeFile, nil)
	june := seedRowUnder(t, store, st, "/June.txt", model.NodeTypeFile, nil)
	versionOf(t, store, may)

	waitPastSecondBoundary()
	_, run := runSync(t, store, st)
	require.Equal(t, "ok", run.Status, run.Error)

	now := mustNode(t, store, st.ID, "/may.txt")
	assert.Equal(t, may.ID, now.ID, "the row moved to the name the storage holds")
	assert.Equal(t, "may.txt", now.Name)
	assert.Equal(t, 1, versions(t, store, may.ID))
	assert.Nil(t, liveNode(t, store, st.ID, "/May.txt"))
	assert.True(t, gone(t, store, june.ID), "a file that is gone still goes")
}

func TestScan_AFolderInAnotherLetterCaseKeepsWhatIsInIt(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	d := &scriptDriver{
		list: map[string][]storage.Object{
			"":           {dirObj("reports")},
			"reports":    {dirObj("reports/Q1")},
			"reports/Q1": {fileObj("reports/Q1/May.txt")},
		},
		statErr: map[string]error{
			"Reports":            heldAs("Reports", "reports"),
			"Reports/Q1":         heldAs("Reports/Q1", "reports/Q1"),
			"Reports/Q1/May.txt": heldAs("Reports/Q1/May.txt", "reports/Q1/May.txt"),
		},
	}
	st := scriptStorage(t, store, d)
	top := seedRowUnder(t, store, st, "/Reports", model.NodeTypeDirectory, nil)
	q1 := seedRowUnder(t, store, st, "/Reports/Q1", model.NodeTypeDirectory, &top.ID)
	may := seedRowUnder(t, store, st, "/Reports/Q1/May.txt", model.NodeTypeFile, &q1.ID)
	versionOf(t, store, may)

	waitPastSecondBoundary()
	_, run := runSync(t, store, st)
	require.Equal(t, "ok", run.Status, run.Error)

	assert.Equal(t, top.ID, mustNode(t, store, st.ID, "/reports").ID)
	assert.Equal(t, q1.ID, mustNode(t, store, st.ID, "/reports/Q1").ID)
	assert.Equal(t, may.ID, mustNode(t, store, st.ID, "/reports/Q1/May.txt").ID)
	assert.Equal(t, 1, versions(t, store, may.ID))
}

// Where the new name has a row already nothing is moved over it, and what is
// below the old one stays as well: a row dropped takes its history with it.
func TestScan_ARowThatCannotBeMovedIsKept(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	d := &scriptDriver{
		list: map[string][]storage.Object{
			"":        {dirObj("reports"), fileObj("a.txt")},
			"reports": {fileObj("reports/May.txt")},
		},
		statErr: map[string]error{
			"Reports":         heldAs("Reports", "reports"),
			"Reports/May.txt": heldAs("Reports/May.txt", "reports/May.txt"),
			"A~1.TXT":         heldAs("A~1.TXT", storage.UnknownName()), // not told under which
		},
	}
	st := scriptStorage(t, store, d)
	old := seedRowUnder(t, store, st, "/Reports", model.NodeTypeDirectory, nil)
	may := seedRowUnder(t, store, st, "/Reports/May.txt", model.NodeTypeFile, &old.ID)
	other := seedRowUnder(t, store, st, "/reports", model.NodeTypeDirectory, nil)
	short := seedRowUnder(t, store, st, "/A~1.TXT", model.NodeTypeFile, nil)
	versionOf(t, store, may)

	waitPastSecondBoundary()
	_, run := runSync(t, store, st)
	require.Equal(t, "ok", run.Status, run.Error)

	assert.Equal(t, old.ID, mustNode(t, store, st.ID, "/Reports").ID)
	assert.Equal(t, may.ID, mustNode(t, store, st.ID, "/Reports/May.txt").ID)
	assert.Equal(t, other.ID, mustNode(t, store, st.ID, "/reports").ID)
	assert.Equal(t, short.ID, mustNode(t, store, st.ID, "/A~1.TXT").ID)
	assert.False(t, mustNode(t, store, st.ID, "/A~1.TXT").Unavailable, "the storage has answered: the item is there")
	assert.Equal(t, 1, versions(t, store, may.ID))
	assert.Zero(t, run.Deleted)
}

// Two files whose names differ in case are two on a storage that tells them
// apart: one that is gone is not the other renamed.
func TestScan_TheOtherLetterCaseIsAnotherFile(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	d := &scriptDriver{
		list:    map[string][]storage.Object{"": {fileObj("may.txt")}},
		statErr: map[string]error{"May.txt": storage.ErrNotFound},
	}
	st := scriptStorage(t, store, d)
	may := seedRowUnder(t, store, st, "/May.txt", model.NodeTypeFile, nil)

	waitPastSecondBoundary()
	_, run := runSync(t, store, st)
	require.Equal(t, "ok", run.Status, run.Error)
	assert.True(t, gone(t, store, may.ID))
	assert.NotNil(t, liveNode(t, store, st.ID, "/may.txt"))
}

// A name the storage refuses to look for says nothing about what is there.
func TestScan_ARefusedNameIsNotADeletion(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	d := &scriptDriver{
		list: map[string][]storage.Object{"": {fileObj("a.txt")}},
		statErr: map[string]error{
			"Acme Ltd.":            storage.WindowsName("Acme Ltd."),
			"Acme Ltd./May.txt":    storage.WindowsName("Acme Ltd./May.txt"),
			"Acme Ltd./Q1":         storage.WindowsName("Acme Ltd./Q1"),
			"Acme Ltd./Q1/Apr.txt": storage.WindowsName("Acme Ltd./Q1/Apr.txt"),
			"10:30.txt":            storage.WindowsName("10:30.txt"),
			`b\c.txt`:              storage.OnePath(`b\c.txt`),
			"gone.txt":             storage.ErrNotFound,
		},
	}
	st := scriptStorage(t, store, d)
	top := seedRowUnder(t, store, st, "/Acme Ltd.", model.NodeTypeDirectory, nil)
	may := seedRowUnder(t, store, st, "/Acme Ltd./May.txt", model.NodeTypeFile, &top.ID)
	q1 := seedRowUnder(t, store, st, "/Acme Ltd./Q1", model.NodeTypeDirectory, &top.ID)
	apr := seedRowUnder(t, store, st, "/Acme Ltd./Q1/Apr.txt", model.NodeTypeFile, &q1.ID)
	colon := seedRowUnder(t, store, st, "/10:30.txt", model.NodeTypeFile, nil)
	back := seedRowUnder(t, store, st, `/b\c.txt`, model.NodeTypeFile, nil)
	left := seedRowUnder(t, store, st, "/gone.txt", model.NodeTypeFile, nil)
	versionOf(t, store, may)
	versionOf(t, store, colon)

	waitPastSecondBoundary()
	_, run := runSync(t, store, st)
	require.Equal(t, "ok", run.Status, run.Error)

	for _, n := range []*model.Node{top, may, q1, apr, colon, back} {
		assert.False(t, gone(t, store, n.ID), n.Path)
	}
	assert.Equal(t, 1, versions(t, store, may.ID))
	assert.Equal(t, 1, versions(t, store, colon.ID))
	assert.True(t, gone(t, store, left.ID), "a file that is gone still goes")
}

// A Windows disk made the folder without the dot at its end: the row goes to
// the name that opens, with what is in it.
func TestScan_AFolderADiskMadeWithoutItsDotCanBeOpened(t *testing.T) {
	for what, refusal := range map[string]error{
		"refused":           storage.WindowsName("Acme Ltd."),
		"another, not told": storage.ErrHeldOtherwise,
	} {
		_, store := dbtest.NewTestDB(t)
		d := &scriptDriver{
			list: map[string][]storage.Object{
				"":         {dirObj("Acme Ltd"), fileObj("note")},
				"Acme Ltd": {fileObj("Acme Ltd/May.txt")},
			},
			statErr: map[string]error{"Acme Ltd.": refusal, "Acme Ltd./May.txt": refusal, "note. .": refusal},
		}
		st := scriptStorage(t, store, d)
		top := seedRowUnder(t, store, st, "/Acme Ltd.", model.NodeTypeDirectory, nil)
		may := seedRowUnder(t, store, st, "/Acme Ltd./May.txt", model.NodeTypeFile, &top.ID)
		note := seedRowUnder(t, store, st, "/note. .", model.NodeTypeFile, nil)
		versionOf(t, store, may)

		waitPastSecondBoundary()
		_, run := runSync(t, store, st)
		require.Equal(t, "ok", run.Status, run.Error)

		assert.Equal(t, top.ID, mustNode(t, store, st.ID, "/Acme Ltd").ID, what)
		assert.Equal(t, may.ID, mustNode(t, store, st.ID, "/Acme Ltd/May.txt").ID, what)
		assert.Equal(t, note.ID, mustNode(t, store, st.ID, "/note").ID, what)
		assert.Equal(t, 1, versions(t, store, may.ID), what)
	}
}

// On a disk that keeps the dot the two names are two folders.
func TestScan_TheNameWithoutItsDotIsAnotherFolder(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	d := &scriptDriver{
		list:    map[string][]storage.Object{"": {dirObj("Acme Ltd")}},
		statErr: map[string]error{"Acme Ltd.": storage.ErrNotFound},
	}
	st := scriptStorage(t, store, d)
	top := seedRowUnder(t, store, st, "/Acme Ltd.", model.NodeTypeDirectory, nil)

	waitPastSecondBoundary()
	_, run := runSync(t, store, st)
	require.Equal(t, "ok", run.Status, run.Error)
	assert.True(t, gone(t, store, top.ID))
	assert.NotNil(t, liveNode(t, store, st.ID, "/Acme Ltd"))
}
