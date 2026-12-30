package protocolsync

// What a save by replacement (replacesave.go, GitHub #197) is, and what it is
// not. The positive shapes are measured where each surface sends them (the
// WebDAV, SFTP and explorer API tests named office_replace*); these drive the
// shared steps directly, to pin every guard that keeps two unrelated changes
// from being joined into one save.

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/nameturn"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

var (
	alice = &model.User{ID: 41, Email: "alice@example.com"}
	bob   = &model.User{ID: 42, Email: "bob@example.com"}
)

type replaceRig struct {
	s      *Syncer
	stores map[string]*model.Storage
	drv    map[int64]*local.Driver
	root   map[int64]string
	clock  time.Time
}

// newReplaceRig is a catalogue with two local storages, versions kept on
// overwrite (as api.BuildRouter wires them) and a clock the test moves.
func newReplaceRig(t *testing.T) *replaceRig {
	t.Helper()
	installEmitter(t)
	forgetReplaceSteps()
	_, store := dbtest.NewTestDB(t)
	r := &replaceRig{stores: map[string]*model.Storage{}, drv: map[int64]*local.Driver{}, root: map[int64]string{},
		clock: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)}
	for _, name := range []string{"depo", "arsiv"} {
		dir := t.TempDir()
		cfg, _ := json.Marshal(map[string]any{"path": dir})
		st, err := store.CreateStorage(context.Background(), &model.Storage{
			Name: name, Driver: "local", MountPath: "/" + name, ConfigJSON: cfg, Enabled: true,
		})
		require.NoError(t, err)
		d := &local.Driver{}
		require.NoError(t, d.Init(context.Background(), map[string]any{"path": dir}))
		r.stores[name], r.drv[st.ID], r.root[st.ID] = st, d, dir
	}
	resolver := func(id int64) (storage.Driver, error) { return r.drv[id], nil }
	r.s = New(store, nil, nil, "test").WithResolver(resolver)
	vs := versioning.New(store, resolver)
	writehook.ConfigureOverwriteGuard(vs.GuardOverwrite)
	writehook.ConfigureKeepAsVersion(vs.KeepAsVersion)
	prevNow := replaceNow
	replaceNow = func() time.Time { return r.clock }
	t.Cleanup(func() {
		writehook.ConfigureOverwriteGuard(nil)
		writehook.ConfigureKeepAsVersion(nil)
		replaceNow = prevNow
		forgetReplaceSteps()
	})
	return r
}

func as(u *model.User) context.Context { return auth.WithUser(context.Background(), u) }

func (r *replaceRig) st(name string) *model.Storage { return r.stores[name] }

func (r *replaceRig) put(t *testing.T, ctx context.Context, st *model.Storage, rel, body string) *model.Node {
	t.Helper()
	// What every write surface asks before it replaces a file's bytes.
	require.NoError(t, writehook.BeforeOverwrite(ctx, st.ID, rel))
	p := filepath.Join(r.root[st.ID], filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
	require.True(t, r.s.Write(ctx, st, rel, int64(len(body)), "text/plain"))
	return r.node(t, st, rel)
}

func (r *replaceRig) mv(t *testing.T, ctx context.Context, st *model.Storage, src, dst string) {
	t.Helper()
	drv := r.drv[st.ID]
	require.NoError(t, r.s.Relocate(ctx, st, src, dst, func(ctx context.Context) error {
		return drv.Move(ctx, src, dst)
	}))
}

func (r *replaceRig) del(t *testing.T, ctx context.Context, st *model.Storage, rel string) {
	t.Helper()
	out, err := r.s.Discard(ctx, st, r.drv[st.ID], rel)
	require.NoError(t, err)
	require.True(t, out.Trashed)
}

func (r *replaceRig) node(t *testing.T, st *model.Storage, rel string) *model.Node {
	t.Helper()
	n, _ := r.s.Store.GetNodeByPath(context.Background(), st.ID, hashOf(st.ID, NormalizePath(rel)))
	return n
}

func (r *replaceRig) versions(t *testing.T, st *model.Storage, id int64) []string {
	t.Helper()
	vs, err := r.s.Store.ListNodeVersions(context.Background(), id)
	require.NoError(t, err)
	var out []string
	for _, v := range vs {
		rc, err := r.drv[st.ID].Read(context.Background(), v.StorageKey)
		require.NoError(t, err)
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		out = append(out, string(b))
	}
	return out
}

func (r *replaceRig) trashed(t *testing.T, st *model.Storage) int {
	t.Helper()
	_, total, err := r.s.Store.ListTrashed(context.Background(), &st.ID, 50, 0)
	require.NoError(t, err)
	return total
}

func (r *replaceRig) tick(d time.Duration) { r.clock = r.clock.Add(d) }

// The shape Office sends, one second a step, joined.
func TestReplaceSaveJoinsOfficeSteps(t *testing.T) {
	r := newReplaceRig(t)
	st, ctx := r.st("depo"), as(alice)
	doc := r.put(t, ctx, st, "rapor.xlsx", "birinci")
	r.tick(time.Second)
	r.put(t, ctx, st, "FB12D600", "ikinci")
	r.tick(time.Second)
	r.mv(t, ctx, st, "rapor.xlsx", "70A59A43.tmp")
	r.tick(time.Second)
	r.mv(t, ctx, st, "FB12D600", "rapor.xlsx")
	r.tick(time.Second)
	r.del(t, ctx, st, "70A59A43.tmp")

	now := r.node(t, st, "rapor.xlsx")
	require.NotNil(t, now)
	assert.Equal(t, doc.ID, now.ID)
	assert.Equal(t, int64(len("ikinci")), now.Size)
	assert.Equal(t, []string{"birinci"}, r.versions(t, st, doc.ID))
	assert.Equal(t, 0, r.trashed(t, st))
	assert.Nil(t, r.node(t, st, "FB12D600"))
}

// Bob's file on the name alice's document left is bob's file: alice's
// document goes to the trash, bob's keeps its own row.
func TestReplaceSaveNotFromTwoPeople(t *testing.T) {
	r := newReplaceRig(t)
	st := r.st("depo")
	doc := r.put(t, as(alice), st, "rapor.xlsx", "birinci")
	theirs := r.put(t, as(bob), st, "FB12D600", "bob")
	r.mv(t, as(alice), st, "rapor.xlsx", "70A59A43.tmp")
	r.mv(t, as(bob), st, "FB12D600", "rapor.xlsx")
	r.del(t, as(alice), st, "70A59A43.tmp")

	now := r.node(t, st, "rapor.xlsx")
	require.NotNil(t, now)
	assert.Equal(t, theirs.ID, now.ID)
	assert.Empty(t, r.versions(t, st, doc.ID))
	assert.Equal(t, 1, r.trashed(t, st))
}

// Bob renames the document away while alice's save is just ending: its row goes
// with it, and the name is free. It used to come back to a name with no file
// behind it, which nobody could take until a scan.
func TestReplaceSaveWhileSomebodyRenamesTheDocument(t *testing.T) {
	r := newReplaceRig(t)
	st := r.st("depo")
	doc := r.put(t, as(alice), st, "rapor.xlsx", "birinci")
	carol, err := r.s.Store.CreateUser(context.Background(), "carol@example.com", "", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	_, err = r.s.Store.CreateFileGrant(context.Background(), &model.FileGrant{
		StorageID: st.ID, PathPrefix: "rapor.xlsx", UserID: carol.ID, Level: "viewer",
	})
	require.NoError(t, err)
	r.put(t, as(alice), st, "FB12D600", "ikinci")
	r.mv(t, as(alice), st, "rapor.xlsx", "70A59A43.tmp")
	r.mv(t, as(alice), st, "FB12D600", "rapor.xlsx")

	keep := versioning.New(r.s.Store, r.s.Resolver).KeepAsVersion
	moved := make(chan error, 1)
	writehook.ConfigureKeepAsVersion(func(ctx context.Context, storageID int64, n *model.Node, key string) error {
		go func() {
			moved <- r.s.Relocate(as(bob), st, "rapor.xlsx", "bob.tmp", func(ctx context.Context) error {
				return r.drv[st.ID].Move(ctx, "rapor.xlsx", "bob.tmp")
			})
		}()
		time.Sleep(300 * time.Millisecond)
		return keep(ctx, storageID, n, key)
	})
	r.del(t, as(alice), st, "70A59A43.tmp")
	require.NoError(t, <-moved)

	assert.Nil(t, r.node(t, st, "rapor.xlsx"))
	now := r.node(t, st, "bob.tmp")
	require.NotNil(t, now)
	assert.Equal(t, doc.ID, now.ID)
	grants, err := r.s.Store.ListFileGrantsByStorage(context.Background(), st.ID)
	require.NoError(t, err)
	require.Len(t, grants, 1)
	assert.Equal(t, "bob.tmp", grants[0].PathPrefix)
}

// Steps further apart than the window are separate changes.
func TestReplaceSaveNotOutsideTheWindow(t *testing.T) {
	r := newReplaceRig(t)
	st, ctx := r.st("depo"), as(alice)
	doc := r.put(t, ctx, st, "rapor.xlsx", "birinci")
	r.put(t, ctx, st, "FB12D600", "ikinci")
	r.mv(t, ctx, st, "rapor.xlsx", "70A59A43.tmp")
	r.mv(t, ctx, st, "FB12D600", "rapor.xlsx")
	r.tick(ReplaceWindow + time.Second)
	r.del(t, ctx, st, "70A59A43.tmp")

	now := r.node(t, st, "rapor.xlsx")
	require.NotNil(t, now)
	assert.NotEqual(t, doc.ID, now.ID)
	assert.Empty(t, r.versions(t, st, doc.ID))
	assert.Equal(t, 1, r.trashed(t, st))
}

// An existing file moved onto the name is a move, not a new copy: the
// document it replaced goes to the trash.
func TestReplaceSaveNotForAnExistingFile(t *testing.T) {
	r := newReplaceRig(t)
	st, ctx := r.st("depo"), as(alice)
	doc := r.put(t, ctx, st, "rapor.xlsx", "birinci")
	older := r.put(t, ctx, st, "eski.xlsx", "eski")
	r.tick(ReplaceWindow + time.Second)
	r.mv(t, ctx, st, "rapor.xlsx", "70A59A43.tmp")
	r.mv(t, ctx, st, "eski.xlsx", "rapor.xlsx")
	r.del(t, ctx, st, "70A59A43.tmp")

	now := r.node(t, st, "rapor.xlsx")
	require.NotNil(t, now)
	assert.Equal(t, older.ID, now.ID)
	assert.Empty(t, r.versions(t, st, doc.ID))
	assert.Equal(t, 1, r.trashed(t, st))
}

// Two real files swapping names with three renames: nothing goes to the
// trash, nothing is joined, both keep their rows.
func TestReplaceSaveNotForASwap(t *testing.T) {
	r := newReplaceRig(t)
	st, ctx := r.st("depo"), as(alice)
	a := r.put(t, ctx, st, "a.txt", "A")
	b := r.put(t, ctx, st, "b.txt", "B")
	r.mv(t, ctx, st, "a.txt", "swap.tmp")
	r.mv(t, ctx, st, "b.txt", "a.txt")
	r.mv(t, ctx, st, "swap.tmp", "b.txt")

	assert.Equal(t, b.ID, r.node(t, st, "a.txt").ID)
	assert.Equal(t, a.ID, r.node(t, st, "b.txt").ID)
	assert.Empty(t, r.versions(t, st, a.ID))
	assert.Empty(t, r.versions(t, st, b.ID))
	assert.Equal(t, 0, r.trashed(t, st))
}

// A document the person deleted, and a new file they then made under its
// name, are two files: deleting is not the first step of a save.
func TestReplaceSaveNotForADeleteThenANewFile(t *testing.T) {
	r := newReplaceRig(t)
	st, ctx := r.st("depo"), as(alice)
	doc := r.put(t, ctx, st, "rapor.xlsx", "birinci")
	r.del(t, ctx, st, "rapor.xlsx")
	fresh := r.put(t, ctx, st, "rapor.xlsx", "yepyeni")

	assert.NotEqual(t, doc.ID, fresh.ID)
	assert.Empty(t, r.versions(t, st, doc.ID))
	assert.Equal(t, 1, r.trashed(t, st))
}

// Folders are never a document's previous content.
func TestReplaceSaveNotForFolders(t *testing.T) {
	r := newReplaceRig(t)
	st, ctx := r.st("depo"), as(alice)
	r.put(t, ctx, st, "Proje/plan.txt", "plan")
	dir := r.node(t, st, "Proje")
	require.NotNil(t, dir)
	r.put(t, ctx, st, "Yeni/plan.txt", "yeni plan")
	r.mv(t, ctx, st, "Proje", "Proje.tmp")
	r.mv(t, ctx, st, "Yeni", "Proje")
	r.del(t, ctx, st, "Proje.tmp")

	now := r.node(t, st, "Proje")
	require.NotNil(t, now)
	assert.NotEqual(t, dir.ID, now.ID)
	gone, err := r.s.Store.GetNode(ctx, dir.ID)
	require.NoError(t, err)
	assert.NotNil(t, gone.DeletedAt, "the folder renamed away and deleted is in the trash")
}

// The steps of one storage say nothing about another's.
func TestReplaceSaveNotAcrossStorages(t *testing.T) {
	r := newReplaceRig(t)
	depo, arsiv, ctx := r.st("depo"), r.st("arsiv"), as(alice)
	doc := r.put(t, ctx, depo, "rapor.xlsx", "birinci")
	r.mv(t, ctx, depo, "rapor.xlsx", "70A59A43.tmp")
	r.del(t, ctx, depo, "70A59A43.tmp")
	other := r.put(t, ctx, arsiv, "rapor.xlsx", "başka depo")

	assert.NotEqual(t, doc.ID, other.ID)
	assert.Empty(t, r.versions(t, depo, doc.ID))
	assert.Equal(t, 1, r.trashed(t, depo))
}

// Without versions on overwrite the save is recorded the way it always was:
// there is nowhere to keep the previous content but the trash.
func TestReplaceSaveNeedsVersions(t *testing.T) {
	r := newReplaceRig(t)
	writehook.ConfigureKeepAsVersion(nil)
	st, ctx := r.st("depo"), as(alice)
	doc := r.put(t, ctx, st, "rapor.xlsx", "birinci")
	r.put(t, ctx, st, "FB12D600", "ikinci")
	r.mv(t, ctx, st, "rapor.xlsx", "70A59A43.tmp")
	r.mv(t, ctx, st, "FB12D600", "rapor.xlsx")
	r.del(t, ctx, st, "70A59A43.tmp")

	assert.NotEqual(t, doc.ID, r.node(t, st, "rapor.xlsx").ID)
	assert.Equal(t, 1, r.trashed(t, st))
}

// rclone's file cache: the document moved away and deleted, the new copy
// written to its name afterwards.
func TestReplaceSaveJoinsAWriteAfterTheDelete(t *testing.T) {
	r := newReplaceRig(t)
	st, ctx := r.st("depo"), as(alice)
	doc := r.put(t, ctx, st, "sunum.pptx", "eski")
	r.mv(t, ctx, st, "sunum.pptx", "C769690C.tmp")
	r.del(t, ctx, st, "C769690C.tmp")
	r.tick(6 * time.Second)
	now := r.put(t, ctx, st, "sunum.pptx", "yeni")

	assert.Equal(t, doc.ID, now.ID)
	assert.Equal(t, []string{"eski"}, r.versions(t, st, doc.ID))
	assert.Equal(t, 0, r.trashed(t, st))
}

// A rename of a new copy over the document (SFTP, FTP, NFS): the snapshot is
// taken before the bytes are replaced, the document keeps its row.
func TestReplaceSaveRenameOverTheDocument(t *testing.T) {
	r := newReplaceRig(t)
	st, ctx := r.st("depo"), as(alice)
	doc := r.put(t, ctx, st, "notlar.txt", "dün")
	r.put(t, ctx, st, ".notlar.txt.swp", "bugün")
	r.mv(t, ctx, st, ".notlar.txt.swp", "notlar.txt")

	now := r.node(t, st, "notlar.txt")
	require.NotNil(t, now)
	assert.Equal(t, doc.ID, now.ID)
	assert.Equal(t, int64(len("bugün")), now.Size)
	assert.Equal(t, []string{"dün"}, r.versions(t, st, doc.ID))
	assert.Nil(t, r.node(t, st, ".notlar.txt.swp"))
}

// An existing file renamed over another is a move, as before: the moved
// file keeps its row, the one it replaced goes - and so do the bytes of that
// one's versions, which nothing could reach again (issue #104).
func TestRenameOfAnExistingFileOverAnotherIsAMove(t *testing.T) {
	r := newReplaceRig(t)
	dbtest.NoProtection(t, r.s.Store)
	st, ctx := r.st("depo"), as(alice)
	target := r.put(t, ctx, st, "b.txt", "B1")
	r.put(t, ctx, st, "b.txt", "B2")
	require.Len(t, r.versions(t, st, target.ID), 1)
	vs, err := r.s.Store.ListNodeVersions(ctx, target.ID)
	require.NoError(t, err)
	moved := r.put(t, ctx, st, "a.txt", "A")
	r.tick(ReplaceWindow + time.Second)
	r.mv(t, ctx, st, "a.txt", "b.txt")

	now := r.node(t, st, "b.txt")
	require.NotNil(t, now)
	assert.Equal(t, moved.ID, now.ID)
	_, err = r.drv[st.ID].Stat(ctx, vs[0].StorageKey)
	assert.ErrorIs(t, err, storage.ErrNotFound, "the dropped row's version bytes were left behind")
}

// upload is put over a line on which it takes d: the client opens the file now
// and its last byte is there d later (UploadBegan).
func (r *replaceRig) upload(t *testing.T, ctx context.Context, st *model.Storage, rel, body string, d time.Duration) *model.Node {
	t.Helper()
	ctx = UploadBegan(ctx, r.clock)
	r.tick(d)
	return r.put(t, ctx, st, rel, body)
}

// A document that takes longer to upload than a save may take is the same
// document (task #599): before, its history stayed in the trash with the row
// that was deleted, and the new copy began without shares and comments.
func TestReplaceSaveOfASlowUpload(t *testing.T) {
	const slow = 10 // times the window
	for name, save := range map[string]func(*testing.T, *replaceRig, context.Context, *model.Storage){
		"written before the document leaves": func(t *testing.T, r *replaceRig, ctx context.Context, st *model.Storage) {
			r.upload(t, ctx, st, "FB12D600", "ikinci", slow*ReplaceWindow)
			r.mv(t, ctx, st, "rapor.xlsx", "70A59A43.tmp")
			r.mv(t, ctx, st, "FB12D600", "rapor.xlsx")
			r.tick(time.Second)
			r.del(t, ctx, st, "70A59A43.tmp")
		},
		"the document leaves while it is written": func(t *testing.T, r *replaceRig, ctx context.Context, st *model.Storage) {
			began := r.clock
			r.tick(time.Second)
			r.mv(t, ctx, st, "rapor.xlsx", "70A59A43.tmp")
			r.tick(slow * ReplaceWindow)
			r.put(t, UploadBegan(ctx, began), st, "FB12D600", "ikinci")
			r.mv(t, ctx, st, "FB12D600", "rapor.xlsx")
			r.tick(time.Second)
			r.del(t, ctx, st, "70A59A43.tmp")
		},
		"the document is deleted before it is in its place": func(t *testing.T, r *replaceRig, ctx context.Context, st *model.Storage) {
			began := r.clock
			r.mv(t, ctx, st, "rapor.xlsx", "70A59A43.tmp")
			r.del(t, ctx, st, "70A59A43.tmp")
			r.tick(slow * ReplaceWindow)
			r.put(t, UploadBegan(ctx, began), st, "FB12D600", "ikinci")
			r.mv(t, ctx, st, "FB12D600", "rapor.xlsx")
		},
		"written to the document's own name": func(t *testing.T, r *replaceRig, ctx context.Context, st *model.Storage) {
			r.mv(t, ctx, st, "rapor.xlsx", "C769690C.tmp")
			r.del(t, ctx, st, "C769690C.tmp")
			r.tick(5 * time.Second)
			r.upload(t, ctx, st, "rapor.xlsx", "ikinci", slow*ReplaceWindow)
		},
		"written to its own name, deleted after": func(t *testing.T, r *replaceRig, ctx context.Context, st *model.Storage) {
			r.mv(t, ctx, st, "rapor.xlsx", "rapor.bak")
			r.upload(t, ctx, st, "rapor.xlsx", "ikinci", slow*ReplaceWindow)
			r.tick(time.Second)
			r.del(t, ctx, st, "rapor.bak")
		},
		"renamed over the document": func(t *testing.T, r *replaceRig, ctx context.Context, st *model.Storage) {
			r.upload(t, ctx, st, ".rapor.swp", "ikinci", slow*ReplaceWindow)
			r.mv(t, ctx, st, ".rapor.swp", "rapor.xlsx")
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReplaceRig(t)
			st, ctx := r.st("depo"), as(alice)
			doc := r.put(t, ctx, st, "rapor.xlsx", "birinci")
			r.tick(time.Second)
			save(t, r, ctx, st)
			now := r.node(t, st, "rapor.xlsx")
			require.NotNil(t, now)
			assert.Equal(t, doc.ID, now.ID, "the document lost its record")
			assert.Equal(t, int64(len("ikinci")), now.Size)
			assert.Equal(t, []string{"birinci"}, r.versions(t, st, doc.ID))
			assert.Equal(t, 0, r.trashed(t, st))
		})
	}
}

// Only the upload's own time is left out: what a person did long before it, or
// does long after it, is no part of a save.
func TestReplaceSaveOfASlowUploadHasTheSameWindow(t *testing.T) {
	const slow = 3
	for name, steps := range map[string]func(*testing.T, *replaceRig, context.Context, *model.Storage){
		"begun long after the document was deleted": func(t *testing.T, r *replaceRig, ctx context.Context, st *model.Storage) {
			r.mv(t, ctx, st, "rapor.xlsx", "eski.xlsx")
			r.del(t, ctx, st, "eski.xlsx")
			r.tick(ReplaceWindow + time.Second)
			r.upload(t, ctx, st, "rapor.xlsx", "ikinci", slow*ReplaceWindow)
		},
		"in its place long after it had arrived": func(t *testing.T, r *replaceRig, ctx context.Context, st *model.Storage) {
			r.mv(t, ctx, st, "rapor.xlsx", "eski.xlsx")
			r.del(t, ctx, st, "eski.xlsx")
			r.upload(t, ctx, st, "FB12D600", "ikinci", slow*ReplaceWindow)
			r.tick(ReplaceWindow + time.Second)
			r.mv(t, ctx, st, "FB12D600", "rapor.xlsx")
		},
		"the old one deleted long after": func(t *testing.T, r *replaceRig, ctx context.Context, st *model.Storage) {
			r.mv(t, ctx, st, "rapor.xlsx", "eski.xlsx")
			r.upload(t, ctx, st, "rapor.xlsx", "ikinci", slow*ReplaceWindow)
			r.tick(ReplaceWindow + time.Second)
			r.del(t, ctx, st, "eski.xlsx")
		},
		"an upload nobody timed": func(t *testing.T, r *replaceRig, ctx context.Context, st *model.Storage) {
			r.mv(t, ctx, st, "rapor.xlsx", "eski.xlsx")
			r.del(t, ctx, st, "eski.xlsx")
			r.tick(slow * ReplaceWindow)
			r.put(t, ctx, st, "rapor.xlsx", "ikinci")
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReplaceRig(t)
			st, ctx := r.st("depo"), as(alice)
			doc := r.put(t, ctx, st, "rapor.xlsx", "birinci")
			r.tick(time.Second)
			steps(t, r, ctx, st)
			now := r.node(t, st, "rapor.xlsx")
			require.NotNil(t, now)
			assert.NotEqual(t, doc.ID, now.ID, "a new file was taken for the document's next save")
			assert.Equal(t, 1, r.trashed(t, st))
		})
	}
}

// A save that ends in a write gives the document its record back only while the
// name has none: somebody else's rename may be bringing one to it.
func TestReplaceSaveWriteWaitsForTheRowsOfItsName(t *testing.T) {
	r := newReplaceRig(t)
	st, ctx := r.st("depo"), as(alice)
	doc := r.put(t, ctx, st, "sunum.pptx", "eski")
	other := r.put(t, as(bob), st, "bob.pptx", "bob")
	r.mv(t, ctx, st, "sunum.pptx", "C769690C.tmp")
	r.del(t, ctx, st, "C769690C.tmp")

	// Bob's row is on its way to the name, which has none yet.
	letGo := nameturn.Rows.Wait(st.ID, "/sunum.pptx")
	require.NoError(t, os.WriteFile(filepath.Join(r.root[st.ID], "sunum.pptx"), []byte("yeni"), 0o644))
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.s.Write(ctx, st, "sunum.pptx", 4, "text/plain")
	}()
	select {
	case <-done:
		letGo()
		t.Fatal("the write settled the name's row while somebody else had it")
	case <-time.After(200 * time.Millisecond):
	}
	require.NoError(t, r.s.Store.MoveNode(ctx, other.ID, nil, "sunum.pptx", "/sunum.pptx", hashOf(st.ID, "/sunum.pptx")))
	letGo()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the write never finished")
	}
	assert.Equal(t, other.ID, r.node(t, st, "sunum.pptx").ID)
	old, err := r.s.Store.GetNode(ctx, doc.ID)
	require.NoError(t, err)
	assert.NotNil(t, old.DeletedAt, "two records for one name")
}
