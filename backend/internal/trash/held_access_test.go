package trash_test

// Issue #383: putting a held folder's rows back changes nobody's access.
//
// Who may do what is decided by PATH, not by the parent chain: a grant is a
// path prefix (file_grants.path_prefix, acl.Set.effective), an app lock is a
// path (app_plugin_locks.rel, acl.Set.Lock), a protocol lock is a path
// (davlock), and a share is a node id whose folder is browsed by path. A
// reattach changes only parent_id - never a path, never an id - so every
// answer below must be the same before and after it. What does change is
// what the parent chain finds: the file manager's listing of the folder, its
// size, the path lookups that walk parent_id. That is the repair.

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
	"github.com/brf-tech/filex/backend/internal/trash"
)

// newRBACRig is newPurgeRig on a storage with per-item access control on,
// where grants decide.
func newRBACRig(t *testing.T) (*purgeRig, *model.Storage) {
	t.Helper()
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	root := t.TempDir()
	st, err := store.CreateStorage(ctx, &model.Storage{
		Name: "s", Driver: "local", MountPath: "s", Enabled: true, ConfigJSON: []byte(`{}`), RBACEnabled: true,
	})
	require.NoError(t, err)
	drv := &local.Driver{}
	require.NoError(t, drv.Init(ctx, map[string]any{"root": root}))
	svc := trash.New(store, func(int64) (storage.Driver, error) { return drv, nil }, nil)
	return &purgeRig{store: store, svc: svc, root: root, sid: st.ID}, st
}

func TestHeld_ReattachLeavesGrantsLocksAndSharesAsTheyWere(t *testing.T) {
	r, st := newRBACRig(t)
	ctx := context.Background()
	_, held, twin, files := r.liveInstallShape(t)

	u, err := r.store.CreateUser(ctx, "uye@example.test", "", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	// An editor grant on the folder, a viewer grant on one file beside it,
	// and nothing at all on the storage's other folders.
	for _, g := range []*model.FileGrant{
		{StorageID: st.ID, PathPrefix: "dtc/playbooks", IsDir: true, UserID: u.ID, Level: "editor"},
		{StorageID: st.ID, PathPrefix: "dtc/readme.txt", IsDir: false, UserID: u.ID, Level: "viewer"},
	} {
		_, err := r.store.CreateFileGrant(ctx, g)
		require.NoError(t, err)
	}
	// An app holds one of the files (a signature being collected).
	until := time.Now().Add(time.Hour)
	require.NoError(t, r.store.PutAppPluginLock(ctx, &model.AppPluginLock{
		StorageID: st.ID, PathHash: pathkey.Hash(st.ID, "/dtc/playbooks/site.yml"), Rel: "dtc/playbooks/site.yml",
		PluginID: 991, PluginName: "sign", Reason: "imzalar toplanıyor", Until: &until,
	}))
	// A link to the folder found again, and one to a file under the held row.
	folderLink, err := r.store.CreateShare(ctx, &model.Share{NodeID: twin.ID, Token: "held-folder-link", Kind: model.ShareKindDownload})
	require.NoError(t, err)
	fileLink, err := r.store.CreateShare(ctx, &model.Share{NodeID: files[1].ID, Token: "held-file-link", Kind: model.ShareKindDownload})
	require.NoError(t, err)

	resolver := acl.New(r.store)
	paths := []string{"dtc", "dtc/playbooks", "dtc/playbooks/site.yml", "dtc/playbooks/hosts.yml", "dtc/readme.txt"}
	access := func() map[string]acl.Level {
		set, err := resolver.LoadSet(ctx, u, st)
		require.NoError(t, err)
		out := map[string]acl.Level{}
		for _, p := range paths {
			out[p] = set.Effective(p)
		}
		return out
	}
	before := access()
	// The fixture means something: the grants and the lock decide.
	require.Equal(t, acl.LevelEditor, before["dtc/playbooks"])
	require.Equal(t, acl.LevelEditor, before["dtc/playbooks/hosts.yml"], "a folder grant reaches the file by path, held row or not")
	require.Equal(t, acl.LevelViewer, before["dtc/playbooks/site.yml"], "the app lock caps it")
	require.Equal(t, acl.LevelNone, before["dtc"])
	require.Equal(t, acl.LevelViewer, before["dtc/readme.txt"])

	res, err := r.svc.Reattach(ctx, held.ID)
	require.NoError(t, err)
	require.Equal(t, 2, res.Moved)

	assert.Equal(t, before, access(), "a reattach changed somebody's access")

	lock, err := r.store.GetAppPluginLock(ctx, st.ID, pathkey.Hash(st.ID, "/dtc/playbooks/site.yml"))
	require.NoError(t, err)
	require.NotNil(t, lock, "the app's lock went")
	assert.Equal(t, "dtc/playbooks/site.yml", lock.Rel)

	for _, link := range []*model.Share{folderLink, fileLink} {
		got, err := r.store.GetShareByToken(ctx, link.Token)
		require.NoError(t, err)
		assert.Equal(t, link.NodeID, got.NodeID, "a link changed its target")
		n, err := r.store.GetNode(ctx, got.NodeID)
		require.NoError(t, err)
		assert.Nil(t, n.DeletedAt)
	}
	// What the repair is for: the folder the link names now holds the files,
	// by parent, as its browsing and the file manager list it.
	assert.ElementsMatch(t, []int64{files[0].ID, files[1].ID}, liveIDs(t, r, &twin.ID))
}
