package versioning_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// fullHistory writes the file until its history is at the limit: the oldest
// version holds "before", the live file "text 20".
func fullHistory(t *testing.T) *writeFixture {
	t.Helper()
	f := newWriteFixture(t)
	dbtest.NoProtection(t, f.store)
	for i := 1; i <= versioning.DefaultRetention; i++ {
		f.write(t, writer(1, activity.Source{}), fmt.Sprintf("text %d", i))
	}
	require.Len(t, f.bodies(t), versioning.DefaultRetention)
	require.Equal(t, "before", f.bodies(t)[0])
	return f
}

func (f *writeFixture) liveBody(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(f.live())
	require.NoError(t, err)
	return string(b)
}

// The service used without a guard, taking the version of the current content
// itself. The oldest version was pushed out by it before it was read.
func TestRestore_TheOldestOfAFullHistory(t *testing.T) {
	ctx := context.Background()
	f := fullHistory(t)
	vs, err := f.svc.List(ctx, f.node.ID)
	require.NoError(t, err)
	require.NoError(t, f.svc.Restore(ctx, f.node.ID, vs[len(vs)-1].ID, true))
	assert.Equal(t, "before", f.liveBody(t))
	bodies := f.bodies(t)
	assert.Len(t, bodies, versioning.DefaultRetention)
	assert.Equal(t, "text 20", bodies[len(bodies)-1])
}

// blockingDriver stops at the first Copy onto the live file until let go.
type blockingDriver struct {
	*local.Driver
	at, goOn chan struct{}
	once     sync.Once
}

func (b *blockingDriver) Copy(ctx context.Context, src, dst string) error {
	if dst == "a.txt" {
		b.once.Do(func() {
			close(b.at)
			<-b.goOn
		})
	}
	return b.Driver.Copy(ctx, src, dst)
}

// The two oldest versions restored at once, and a save in the middle of it:
// neither the save's trim nor the other restore's takes a version somebody is
// restoring, and the limit holds when all of them are done.
func TestRestore_TwoAtOnceAndASaveInBetween(t *testing.T) {
	ctx := context.Background()
	f := fullHistory(t)
	drv := &local.Driver{}
	require.NoError(t, drv.Init(ctx, map[string]any{"root": f.root}))
	slow := &blockingDriver{Driver: drv, at: make(chan struct{}), goOn: make(chan struct{})}
	f.svc.Resolver = func(int64) (storage.Driver, error) { return slow, nil }

	vs, err := f.svc.List(ctx, f.node.ID)
	require.NoError(t, err)
	oldest, second := vs[len(vs)-1], vs[len(vs)-2]
	done := make(chan error, 2)
	go func() { done <- f.svc.Restore(ctx, f.node.ID, oldest.ID, true) }()
	<-slow.at
	go func() { done <- f.svc.Restore(ctx, f.node.ID, second.ID, true) }()
	require.Eventually(t, func() bool { return f.svc.Restoring(f.node.ID) == 2 }, 10*time.Second, time.Millisecond)
	for range 3 {
		_, err := f.svc.Snapshot(ctx, f.node.ID)
		require.NoError(t, err)
	}
	close(slow.goOn)
	require.NoError(t, <-done)
	require.NoError(t, <-done)

	assert.Equal(t, "text 1", f.liveBody(t), "the second restore ran last")
	bodies := f.bodies(t)
	assert.Len(t, bodies, versioning.DefaultRetention)
	assert.Equal(t, "before", bodies[len(bodies)-1], "what the first restore brought back is not kept")
	assert.Zero(t, f.svc.Restoring(f.node.ID))
}

// A restore the storage fails keeps the version it was asked for.
func TestRestore_AFailedOneKeepsTheVersion(t *testing.T) {
	ctx := context.Background()
	f := fullHistory(t)
	vs, err := f.svc.List(ctx, f.node.ID)
	require.NoError(t, err)
	oldest := vs[len(vs)-1]
	inner := f.svc.Resolver
	f.svc.Resolver = func(id int64) (storage.Driver, error) {
		d, err := inner(id)
		return &failingRestore{Driver: d.(*local.Driver)}, err
	}
	require.ErrorIs(t, f.svc.Restore(ctx, f.node.ID, oldest.ID, true), errDisk)
	f.svc.Resolver = inner
	require.NoError(t, f.svc.Restore(ctx, f.node.ID, oldest.ID, true))
	assert.Equal(t, "before", f.liveBody(t))
	assert.Len(t, f.bodies(t), versioning.DefaultRetention)
}

var errDisk = errors.New("input/output error")

type failingRestore struct{ *local.Driver }

func (d *failingRestore) Copy(ctx context.Context, src, dst string) error {
	if dst == "a.txt" {
		return errDisk
	}
	return d.Driver.Copy(ctx, src, dst)
}

// A file that was moved while its restore waited for it is restored where it
// is now, and nothing appears where it was.
func TestRestore_FollowsAFileThatMovedWhileItWaited(t *testing.T) {
	ctx := context.Background()
	f := newWriteFixture(t)
	f.write(t, writer(1, activity.Source{}), "after")
	vs, err := f.svc.List(ctx, f.node.ID)
	require.NoError(t, err)
	require.Len(t, vs, 1)

	done, err := writehook.Turn(ctx, f.st, "a.txt")
	require.NoError(t, err)
	defer done()
	restored := make(chan error, 1)
	go func() { restored <- f.svc.Restore(ctx, f.node.ID, vs[0].ID, true) }()
	select {
	case err := <-restored:
		t.Fatalf("it did not wait: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	moved := filepath.Join(f.root, "b.txt")
	require.NoError(t, os.Rename(f.live(), moved))
	require.NoError(t, f.store.MoveNode(ctx, f.node.ID, f.node.ParentID, "b.txt", "/b.txt", pathkey.Hash(f.st, "/b.txt")))
	done()
	require.NoError(t, <-restored)
	b, err := os.ReadFile(moved)
	require.NoError(t, err)
	assert.Equal(t, "before", string(b))
	assert.NoFileExists(t, f.live(), "the file is back where it was moved away from")
	assert.Equal(t, []string{"before", "after"}, f.bodies(t))
}

// CopyAsVersion leaves the bytes where they are, and keeps the same content
// once.
func TestCopyAsVersion(t *testing.T) {
	ctx := context.Background()
	f := newWriteFixture(t)
	n, err := f.store.GetNode(ctx, f.node.ID)
	require.NoError(t, err)
	n.Etag = "e1"
	for range 2 {
		require.NoError(t, f.svc.CopyAsVersion(ctx, f.st, n, "a.txt"))
	}
	assert.Equal(t, "before", f.liveBody(t))
	assert.Equal(t, []string{"before"}, f.bodies(t))
}

// A version from before the folder was encrypted is not brought back into it:
// the file and the history stay as they were. An encrypted one is.
func TestRestore_NothingReadableIntoAnEncryptedFolder(t *testing.T) {
	ctx := context.Background()
	f := newWriteFixture(t)
	sealed := sealedtest.File("one", 40)
	f.write(t, writer(1, activity.Source{}), sealed)
	f.write(t, writer(1, activity.Source{}), sealedtest.File("two", 40))
	require.NoError(t, os.WriteFile(filepath.Join(f.root, ".filex-e2e.json"), []byte(`{"v":2}`), 0o644))
	require.Equal(t, []string{"before", sealed}, f.bodies(t))
	vs, err := f.svc.List(ctx, f.node.ID)
	require.NoError(t, err)

	require.True(t, plaindoor.Refused(f.svc.Restore(ctx, f.node.ID, vs[1].ID, true)))
	assert.Equal(t, sealedtest.File("two", 40), f.liveBody(t))
	assert.Equal(t, []string{"before", sealed}, f.bodies(t))

	require.NoError(t, f.svc.Restore(ctx, f.node.ID, vs[0].ID, true))
	assert.Equal(t, sealed, f.liveBody(t))
}
