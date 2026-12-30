package history_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/history"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/recovery"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/versioning"
)

type rig struct {
	raw   db.Store
	store db.Store
	st    *model.Storage
}

// newRig is the store as the server builds it: the quota outside, the journal
// inside it.
func newRig(t *testing.T, wrap func(db.Store) db.Store) *rig {
	t.Helper()
	_, raw := testutil.NewTestDB(t)
	inner := db.Store(raw)
	if wrap != nil {
		inner = wrap(raw)
	}
	r := &rig{raw: raw, store: quotastore.New(history.New(inner))}
	st, err := raw.CreateStorage(context.Background(), &model.Storage{Name: "main", Driver: "local", MountPath: "/m", Enabled: true})
	require.NoError(t, err)
	r.st = st
	return r
}

func (r *rig) make(t *testing.T, ctx context.Context, p string, typ model.NodeType, parent *model.Node) *model.Node {
	t.Helper()
	n := &model.Node{StorageID: r.st.ID, Name: p[lastSlash(p)+1:], Path: p, PathHash: pathkey.Hash(r.st.ID, p), Type: typ, Size: 4, Etag: "e1"}
	if parent != nil {
		n.ParentID = &parent.ID
	}
	got, err := r.store.CreateNode(ctx, n)
	require.NoError(t, err)
	return got
}

func lastSlash(p string) int {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return i
		}
	}
	return -1
}

func (r *rig) lines(t *testing.T) []*model.FileChange {
	t.Helper()
	cs, err := r.raw.ListFileChanges(context.Background(), r.st.ID, 0, 0, 1000)
	require.NoError(t, err)
	return cs
}

func kinds(cs []*model.FileChange) []string {
	out := []string{}
	for _, c := range cs {
		out = append(out, c.Kind)
	}
	return out
}

func TestEveryChangeOfAFileIsWrittenDown(t *testing.T) {
	r := newRig(t, nil)
	u, err := r.raw.CreateUser(context.Background(), "a@example.com", "", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	ctx := quotastore.WithActor(context.Background(), u.ID)

	n := r.make(t, ctx, "/a.txt", model.NodeTypeFile, nil)
	require.NoError(t, r.store.UpdateNodeMeta(ctx, n.ID, 9, "text/plain", "e2", time.Now()))
	require.NoError(t, r.store.MoveNode(ctx, n.ID, nil, "b.txt", "/b.txt", pathkey.Hash(r.st.ID, "/b.txt")))
	tp := ".filex-trash/1-x__b.txt"
	require.NoError(t, r.store.SoftDeleteAndRetag(ctx, n.ID, tp, pathkey.Hash(r.st.ID, tp), "/b.txt"))
	require.NoError(t, r.store.RestoreNodeAt(ctx, n.ID, nil, "/b.txt"))
	require.NoError(t, r.store.HardDeleteNode(ctx, n.ID))

	cs := r.lines(t)
	require.Equal(t, []string{"create", "content", "move", "trash", "untrash", "gone"}, kinds(cs))
	for _, c := range cs {
		assert.Equal(t, n.ID, c.NodeID)
		assert.Equal(t, model.ChangeByFilex, c.Source)
		require.NotNil(t, c.ActorID, c.Kind)
		assert.Equal(t, u.ID, *c.ActorID)
		assert.InDelta(t, time.Now().UnixMilli(), c.AtMs, 60000)
	}
	assert.EqualValues(t, 4, cs[1].Size, "the size BEFORE the change")
	assert.Equal(t, "e1", cs[1].Etag)
	assert.Equal(t, []string{"/a.txt", "/b.txt"}, []string{cs[2].Path, cs[2].DestPath})
	assert.Equal(t, []string{"/b.txt", tp}, []string{cs[3].Path, cs[3].DestPath})
	assert.Equal(t, "/b.txt", cs[4].DestPath)
	assert.EqualValues(t, 9, cs[5].Size)
}

// What changes nothing in a file's content adds no line: a scan touches every
// row, and a million lines a night would say nothing.
func TestATouchIsNotAChange(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	n := r.make(t, ctx, "/a.txt", model.NodeTypeFile, nil)
	require.NoError(t, r.store.UpdateNodeMeta(ctx, n.ID, n.Size, "image/png", n.Etag, time.Now()))
	assert.Equal(t, []string{"create"}, kinds(r.lines(t)))
}

func TestAFolderIsOneLine(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	d := r.make(t, ctx, "/d", model.NodeTypeDirectory, nil)
	f := r.make(t, ctx, "/d/a.txt", model.NodeTypeFile, d)

	require.NoError(t, r.store.MoveNode(ctx, d.ID, nil, "e", "/e", pathkey.Hash(r.st.ID, "/e")))
	require.NoError(t, r.store.MoveNode(ctx, f.ID, &d.ID, "a.txt", "/e/a.txt", pathkey.Hash(r.st.ID, "/e/a.txt")))
	tp := ".filex-trash/1-x__e"
	require.NoError(t, r.store.SoftDeleteAndRetag(ctx, d.ID, tp, pathkey.Hash(r.st.ID, tp), "/e"))
	assert.Equal(t, []string{"create", "create", "move", "trash"}, kinds(r.lines(t)))
}

func TestTheScanSaysItWasTheScan(t *testing.T) {
	r := newRig(t, nil)
	first := history.Scanned(context.Background(), true)
	n := r.make(t, first, "/old.txt", model.NodeTypeFile, nil)
	assert.Empty(t, r.lines(t), "files found by the first scan were there before")

	later := history.Scanned(context.Background(), false)
	r.make(t, later, "/new.txt", model.NodeTypeFile, nil)
	require.NoError(t, r.store.UpdateNodeMeta(later, n.ID, 77, "", "e9", time.Now()))
	require.NoError(t, r.store.HardDeleteNode(later, n.ID))
	cs := r.lines(t)
	require.Equal(t, []string{"create", "content", "gone"}, kinds(cs))
	for _, c := range cs {
		assert.Equal(t, model.ChangeByScan, c.Source)
		assert.Nil(t, c.ActorID)
	}
}

func TestOwnFilesAndAPeriodThatIsOffAddNothing(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, nil)
	r.make(t, ctx, "/.filex-drafts/x.txt", model.NodeTypeFile, nil)
	assert.Empty(t, r.lines(t))

	require.NoError(t, recovery.Set(ctx, r.store, 0))
	n := r.make(t, ctx, "/a.txt", model.NodeTypeFile, nil)
	require.NoError(t, r.store.HardDeleteNode(ctx, n.ID))
	assert.Empty(t, r.lines(t))

	require.NoError(t, recovery.Set(ctx, r.store, 14))
	r.make(t, ctx, "/b.txt", model.NodeTypeFile, nil)
	assert.Equal(t, []string{"create"}, kinds(r.lines(t)), "switched on again, it is not noticed at once")
}

// broken cannot write the journal while fail is set.
type broken struct {
	db.Store
	fail bool
}

func (b *broken) AppendFileChange(ctx context.Context, c *model.FileChange) error {
	if b.fail {
		return errors.New("disk full")
	}
	return b.Store.AppendFileChange(ctx, c)
}

func TestAChangeIsNeverLostForItsLine(t *testing.T) {
	ctx := context.Background()
	var b *broken
	r := newRig(t, func(s db.Store) db.Store { b = &broken{Store: s}; return b })
	b.fail = true
	n := r.make(t, ctx, "/a.txt", model.NodeTypeFile, nil)
	require.NoError(t, r.store.UpdateNodeMeta(ctx, n.ID, 8, "", "e2", time.Now()))
	got, err := r.raw.GetNode(ctx, n.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 8, got.Size, "the change went with its line")
	assert.Empty(t, r.lines(t))

	b.fail = false
	r.make(t, ctx, "/b.txt", model.NodeTypeFile, nil)
	r.make(t, ctx, "/c.txt", model.NodeTypeFile, nil)
	assert.Equal(t, []string{"gap", "create", "create"}, kinds(r.lines(t)), "one gap, before the first line that got through")
}

// Issue #666: the drive was not mounted, the scan found everything gone, and
// the drive is back.
func TestAFileThatIsBackHasItsVersions(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, nil)
	n := r.make(t, ctx, "/docs/a.txt", model.NodeTypeFile, nil)
	other := r.make(t, ctx, "/docs/b.txt", model.NodeTypeFile, nil)
	for i := 1; i <= 2; i++ {
		_, err := r.store.CreateNodeVersion(ctx, &model.NodeVersion{NodeID: n.ID, VersionN: i, Size: int64(i), StorageKey: ".versions/1/" + string(rune('0'+i))})
		require.NoError(t, err)
	}
	scan := history.Scanned(ctx, false)
	require.Empty(t, versioning.LetGo(scan, r.store, n))
	require.NoError(t, r.store.HardDeleteNode(scan, n.ID))
	require.NoError(t, r.store.HardDeleteNode(scan, other.ID))

	elsewhere := r.make(t, scan, "/docs/other.txt", model.NodeTypeFile, nil)
	vs, err := r.store.ListNodeVersions(ctx, elsewhere.ID)
	require.NoError(t, err)
	assert.Empty(t, vs)

	back := r.make(t, scan, "/docs/a.txt", model.NodeTypeFile, nil)
	require.NotEqual(t, n.ID, back.ID)
	vs, err = r.store.ListNodeVersions(ctx, back.ID)
	require.NoError(t, err)
	require.Len(t, vs, 2)
	assert.Equal(t, []int{2, 1}, []int{vs[0].VersionN, vs[1].VersionN})
	assert.EqualValues(t, 2, vs[0].Size)
	has, err := r.raw.HasKeptVersions(ctx, r.st.ID)
	require.NoError(t, err)
	assert.False(t, has)
}

func TestPruneTakesWhatIsOlderThanThePeriodAndAWeek(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, nil)
	add := func(age time.Duration, n int) {
		for i := 0; i < n; i++ {
			require.NoError(t, r.raw.AppendFileChange(ctx, &model.FileChange{AtMs: time.Now().Add(-age).UnixMilli(),
				StorageID: r.st.ID, Kind: model.ChangeCreate, NodeType: model.NodeTypeFile, Path: "/x", Source: "filex"}))
		}
	}
	add(38*24*time.Hour, 12000) // more than two chunks
	add(36*24*time.Hour, 3)
	n, err := history.Prune(ctx, r.store)
	require.NoError(t, err)
	assert.EqualValues(t, 12000, n)
	assert.Len(t, r.lines(t), 3)
}
