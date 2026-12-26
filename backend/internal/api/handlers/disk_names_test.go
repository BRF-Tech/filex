package handlers_test

import (
	"context"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/trash"
)

// windowsDisk is a local storage that takes the names a Windows disk takes, on
// any host.
type windowsDisk struct{ *local.Driver }

func (d windowsDisk) Stat(ctx context.Context, p string) (storage.Object, error) {
	if err := storage.WindowsName(p); err != nil {
		return storage.Object{}, err
	}
	return d.Driver.Stat(ctx, p)
}

func (d windowsDisk) List(ctx context.Context, p string) ([]storage.Object, error) {
	if err := storage.WindowsName(p); err != nil {
		return nil, err
	}
	return d.Driver.List(ctx, p)
}

func (d windowsDisk) Move(ctx context.Context, src, dst string) error {
	for _, p := range []string{src, dst} {
		if err := storage.WindowsName(p); err != nil {
			return err
		}
	}
	return d.Driver.Move(ctx, src, dst)
}

// newDiskRig is newQueueRig over a windowsDisk.
func newDiskRig(t *testing.T) *queueRig {
	t.Helper()
	ctx := context.Background()
	sqlDB, store := testutil.NewTestDB(t)
	root := t.TempDir()
	base := &local.Driver{}
	require.NoError(t, base.Init(ctx, map[string]any{"root": root}))
	st, err := store.CreateStorage(ctx, &model.Storage{
		Name: "main", Driver: "local", MountPath: "/data", Enabled: true, RBACEnabled: true,
		ConfigJSON: []byte(`{}`),
	})
	require.NoError(t, err)
	resolve := func(int64) (storage.Driver, error) { return windowsDisk{base}, nil }
	mh := handlers.NewManager(store, resolve)
	th := handlers.NewTrash(trash.New(store, resolve, nil), store)
	svc := ops.New(sqlDB, resolve)
	require.NoError(t, svc.Migrate(ctx))
	svc.SetSync(mh)
	svc.SetRestorer(th)
	mh.AttachOps(svc)
	th.AttachOps(svc)
	return &queueRig{renameRig: &renameRig{mh: mh, store: store, st: st, root: root}, svc: svc, th: th, drv: base}
}

// catalogued makes a row, below parent when there is one.
func (q *queueRig) catalogued(t *testing.T, parent *model.Node, p string, kind model.NodeType) *model.Node {
	t.Helper()
	n := &model.Node{StorageID: q.st.ID, Name: path.Base(p), Path: p, StorageKey: p,
		PathHash: pathkey.Hash(q.st.ID, p), Type: kind}
	if parent != nil {
		n.ParentID = &parent.ID
	}
	n, err := q.store.CreateNode(context.Background(), n)
	require.NoError(t, err)
	return n
}

// twice is a folder with a file in it, catalogued under the name filex gave it
// and under the one the disk did.
func (q *queueRig) twice(t *testing.T) (second, first []*model.Node) {
	t.Helper()
	abs := filepath.Join(q.root, "Acme Ltd")
	require.NoError(t, os.MkdirAll(abs, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(abs, "offer.txt"), []byte("offer"), 0o644))
	for _, name := range []string{"/Acme Ltd.", "/Acme Ltd"} {
		dir := q.catalogued(t, nil, name, model.NodeTypeDirectory)
		file := q.catalogued(t, dir, name+"/offer.txt", model.NodeTypeFile)
		second, first = first, []*model.Node{dir, file}
	}
	return second, first
}

func (q *queueRig) onlyTheSecondWent(t *testing.T, second, first []*model.Node) {
	t.Helper()
	for _, n := range second {
		_, err := q.store.GetNode(context.Background(), n.ID)
		assert.Error(t, err, "%s is still listed", n.Path)
	}
	for _, n := range first {
		got, err := q.store.GetNode(context.Background(), n.ID)
		require.NoError(t, err)
		assert.Nil(t, got.DeletedAt, "%s was deleted", n.Path)
	}
	b, err := os.ReadFile(filepath.Join(q.root, "Acme Ltd", "offer.txt"))
	require.NoError(t, err)
	assert.Equal(t, "offer", string(b))
}

func TestDelete_TheSecondRowOfAnItemIsOnlyARow(t *testing.T) {
	t.Run("at once", func(t *testing.T) {
		q := newDiskRig(t)
		second, first := q.twice(t)
		rec := callMutate(t, q.mh, "delete", map[string]any{
			"path": "main://", "items": []map[string]any{{"path": "main://Acme Ltd."}},
		})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		q.onlyTheSecondWent(t, second, first)
	})
	t.Run("queued", func(t *testing.T) {
		q := newDiskRig(t)
		second, first := q.twice(t)
		op, err := q.svc.Submit(context.Background(), ops.OpDelete, q.st.ID, []string{"Acme Ltd."}, "")
		require.NoError(t, err)
		done := q.drain(t, op.ID)
		require.Equal(t, ops.StatusOK, done.Status, done.Error)
		q.onlyTheSecondWent(t, second, first)
	})
}

// With no other row for what is on the disk, the row is all there is.
func TestDelete_TheOnlyRowOfAnItemStays(t *testing.T) {
	q := newDiskRig(t)
	require.NoError(t, os.MkdirAll(filepath.Join(q.root, "Acme Ltd"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(q.root, "offer.txt"), []byte("offer"), 0o644))
	for name, kind := range map[string]model.NodeType{
		"Acme Ltd.": model.NodeTypeDirectory, "offer.txt.": model.NodeTypeFile,
	} {
		n := q.catalogued(t, nil, "/"+name, kind)
		rec := callMutate(t, q.mh, "delete", map[string]any{
			"path": "main://", "items": []map[string]any{{"path": "main://" + name}},
		})
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		got, err := q.store.GetNode(context.Background(), n.ID)
		require.NoError(t, err, name)
		assert.Nil(t, got.DeletedAt, name)
	}
}

// A row below the folder with no other row is the only record of its file.
func TestDelete_AFolderWithAnItemListedOnceStays(t *testing.T) {
	q := newDiskRig(t)
	second, first := q.twice(t)
	once := q.catalogued(t, second[0], "/Acme Ltd./plan.txt", model.NodeTypeFile)
	plan := filepath.Join(q.root, "Acme Ltd", "plan.txt")
	require.NoError(t, os.WriteFile(plan, []byte("plan"), 0o644))

	rec := callMutate(t, q.mh, "delete", map[string]any{
		"path": "main://", "items": []map[string]any{{"path": "main://Acme Ltd."}},
	})
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	for _, n := range []*model.Node{second[0], second[1], once} {
		got, err := q.store.GetNode(context.Background(), n.ID)
		require.NoError(t, err)
		assert.Nil(t, got.DeletedAt)
	}

	// With its file gone it records nothing, and keeps no folder in the list.
	require.NoError(t, os.Remove(plan))
	rec = callMutate(t, q.mh, "delete", map[string]any{
		"path": "main://", "items": []map[string]any{{"path": "main://Acme Ltd."}},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	q.onlyTheSecondWent(t, append(second, once), first)
}

// A restore is judged on the path it writes to as well as on the one the item
// came from.
func TestRestoreQueued_JudgedOnTheNameTheDiskHolds(t *testing.T) {
	ctx := context.Background()
	q := newDiskRig(t)
	q.th.AttachACL(acl.New(q.store))
	n := q.catalogued(t, nil, "/Acme Ltd./offer.txt", model.NodeTypeFile)
	key := "/.filex-trash/1700000000-abc123__offer.txt"
	require.NoError(t, q.store.SoftDeleteAndRetag(ctx, n.ID, key, pathkey.Hash(q.st.ID, key), n.Path))
	editor := seedSharedUser(t, q.store, "writer@filex.test", "TestUserPass!1")
	grant(t, q.store, q.st, editor, "Acme Ltd.", model.GrantEditor, true)

	rec := q.restoreQueued(t, editor, n.ID)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	grant(t, q.store, q.st, editor, "Acme Ltd", model.GrantEditor, true)
	rec = q.restoreQueued(t, editor, n.ID)
	assert.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
}
