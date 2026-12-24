package sync_test

// A folder with one entry the storage names and cannot describe: a dead rclone
// or sshfs mount, a file on a failing disk. The others are catalogued, and
// what filex knows of that one, and of everything below it, stays.

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

func broken(name string, kind storage.ObjectKind) storage.Object {
	return storage.Object{Path: name, Name: name, Kind: kind,
		Metadata: map[string]string{storage.MetaUnanswered: "transport endpoint is not connected"}}
}

func TestUnansweredEntry_KeepsWhatIsKnownOfIt(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	good := storage.Object{Path: "z.txt", Name: "z.txt", Kind: storage.KindFile, Size: 5, Mtime: time.Now()}
	d := &scriptDriver{
		list: map[string][]storage.Object{"": {
			broken("mnt", storage.KindDirectory), broken("a.txt", storage.KindFile),
			broken("new", storage.KindDirectory), broken("ln", storage.KindSymlink), good,
		}},
		statErr: map[string]error{"mnt/in.txt": storage.ErrNotFound, "mnt/sub": storage.ErrNotFound},
		listErr: map[string]error{"mnt": errNoAnswer, "new": errNoAnswer},
	}
	st := scriptStorage(t, store, d)
	mnt := seedRowUnder(t, store, st, "/mnt", model.NodeTypeDirectory, nil)
	in := seedRowUnder(t, store, st, "/mnt/in.txt", model.NodeTypeFile, &mnt.ID)
	sub := seedRowUnder(t, store, st, "/mnt/sub", model.NodeTypeDirectory, &mnt.ID)
	a := seedRowUnder(t, store, st, "/a.txt", model.NodeTypeFile, nil)
	was := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	require.NoError(t, store.UpdateNodeMeta(ctx, a.ID, 42, "text/plain", "", was))
	h := &heard{}

	waitPastSecondBoundary()
	run := runSyncHeard(t, store, st, h)
	assert.Zero(t, run.Deleted)
	require.NotNil(t, node(t, store, st.ID, "/z.txt"), "the entry after them was not catalogued")
	for _, id := range []int64{mnt.ID, in.ID, sub.ID, a.ID} {
		assert.Nil(t, row(t, store, id).DeletedAt)
	}
	n := row(t, store, a.ID)
	assert.Equal(t, int64(42), n.Size, "a size nobody gave was written over the file's")
	assert.True(t, n.BackendMtime.Equal(was))
	assert.True(t, n.Unavailable)
	assert.Equal(t, "transport endpoint is not connected", row(t, store, mnt.ID).UnavailableReason)
	made := node(t, store, st.ID, "/new")
	require.NotNil(t, made, "a folder that was never seen well is not listed")
	assert.True(t, made.Unavailable)
	assert.Nil(t, node(t, store, st.ID, "/ln"))
	assert.Len(t, h.take(), 3)

	// The mount is back.
	d.mu.Lock()
	d.list[""] = []storage.Object{
		{Path: "mnt", Name: "mnt", Kind: storage.KindDirectory},
		{Path: "a.txt", Name: "a.txt", Kind: storage.KindFile, Size: 42, Mtime: was}, good,
	}
	d.list["mnt"] = []storage.Object{{Path: "mnt/in.txt", Name: "in.txt", Kind: storage.KindFile, Size: 1}}
	d.listErr = nil
	d.statErr["new"] = storage.ErrNotFound
	d.mu.Unlock()
	waitPastSecondBoundary()
	runSyncHeard(t, store, st, h)
	assert.False(t, row(t, store, a.ID).Unavailable)
	assert.False(t, row(t, store, mnt.ID).Unavailable)
	assert.Nil(t, row(t, store, in.ID).DeletedAt)
	assert.True(t, gone(t, store, sub.ID), "what is really gone goes once the folder can be read")
	assert.True(t, gone(t, store, made.ID))
}
