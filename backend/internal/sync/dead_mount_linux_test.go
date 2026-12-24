package sync_test

// The same with a real dead mount at the storage's root: a FUSE file system
// whose program has gone, which is what a crashed rclone or sshfs leaves. It
// needs the right to mount (root, or `unshare -rm`); without it the test is
// skipped.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	_ "github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

func TestSync_ADeadMountAtTheRootOfALocalStorage(t *testing.T) {
	root := t.TempDir()
	dead := filepath.Join(root, "mnt")
	require.NoError(t, os.Mkdir(dead, 0o755))
	writeUnder(t, root, "z.txt", "z")
	f, err := os.OpenFile("/dev/fuse", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no FUSE here: %v", err)
	}
	opts := fmt.Sprintf("fd=%d,rootmode=40000,user_id=%d,group_id=%d", f.Fd(), os.Getuid(), os.Getgid())
	if err := syscall.Mount("dead", dead, "fuse", syscall.MS_NOSUID|syscall.MS_NODEV, opts); err != nil {
		_ = f.Close()
		t.Skipf("no right to mount here: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Unmount(dead, syscall.MNT_DETACH) })
	require.NoError(t, f.Close())
	_, err = os.Lstat(dead)
	require.ErrorIs(t, err, syscall.ENOTCONN, "the mount is not dead")

	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	cfg, err := json.Marshal(map[string]any{"root": root})
	require.NoError(t, err)
	st, err := store.CreateStorage(ctx, &model.Storage{
		Name: "olu", Driver: "local", MountPath: "/olu", ConfigJSON: cfg, SyncMode: model.SyncModeOnDemand, Enabled: true,
	})
	require.NoError(t, err)
	mnt := seedRowUnder(t, store, st, "/mnt", model.NodeTypeDirectory, nil)
	in := seedRowUnder(t, store, st, "/mnt/in.txt", model.NodeTypeFile, &mnt.ID)

	drv, err := storage.Get("local")
	require.NoError(t, err)
	require.NoError(t, drv.Init(ctx, map[string]any{"root": root}))
	objs, err := drv.List(ctx, "")
	require.NoError(t, err, "the storage's root does not open")
	assert.Len(t, objs, 2)
	_, err = drv.Stat(ctx, "mnt")
	require.ErrorIs(t, err, syscall.ENOTCONN, "asked about, the entry must not read as gone or forbidden")

	waitPastSecondBoundary()
	run := runSyncHeard(t, store, st, &heard{})
	assert.Zero(t, run.Deleted)
	assert.NotNil(t, node(t, store, st.ID, "/z.txt"))
	assert.True(t, row(t, store, mnt.ID).Unavailable)
	assert.Nil(t, row(t, store, in.ID).DeletedAt)
}
