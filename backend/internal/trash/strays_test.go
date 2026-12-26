package trash

// Files in the trash no row stands for (task #586). A delete puts the bytes in
// the trash first and writes the row after; when it cannot finish, the bytes
// stay there with nothing in the catalogue to show for them: no listing, no
// retention, no way back. Task #572 stops most of them from being made; these
// are the ones already there, and the two it cannot stop - the process dying
// in the middle, and a storage that stops answering before it can be asked
// what it moved.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// oldKey is a trash key made age ago.
func oldKey(age time.Duration, name string) string {
	return fmt.Sprintf("%s/%d-0a1b2c__%s", Prefix, time.Now().Add(-age).Unix(), name)
}

// keyStore is an object store: keys, so no links (storage.ObjectByObject).
type keyStore struct{ moverDrv }

func (keyStore) WalkTree(context.Context, string, func(storage.Object) error) error { return nil }

// linkStore is a storage with folders, some of which are links.
type linkStore struct {
	moverDrv
	links map[string]bool
	asked func(p string)
	// unsure: it knows the links it knows, and says of no folder that it is
	// not one (FTP, SMB).
	unsure bool
}

func (l linkStore) IsLink(_ context.Context, p string) (bool, error) {
	if l.asked != nil {
		l.asked(p)
	}
	if l.unsure && !l.links[p] {
		if o, err := l.Stat(context.Background(), p); err != nil || o.Kind == storage.KindDirectory {
			return false, storage.ErrUnsupported
		}
	}
	return l.links[p], nil
}

type strayRig struct {
	core  *memCore
	drv   storage.Driver
	store db.Store
	svc   *Service
	sid   int64
}

func newStrayRig(t *testing.T, keys ...string) *strayRig {
	t.Helper()
	_, store := dbtest.NewTestDB(t)
	st, err := store.CreateStorage(context.Background(), &model.Storage{
		Name: "s", Driver: "local", MountPath: "s", Enabled: true, ConfigJSON: []byte(`{}`),
	})
	require.NoError(t, err)
	r := &strayRig{core: newCore(keys...), store: store, sid: st.ID}
	r.drv = keyStore{moverDrv{r.core}}
	r.svc = New(store, func(int64) (storage.Driver, error) { return r.drv, nil }, nil)
	return r
}

// trashed writes the row a finished delete leaves at key.
func (r *strayRig) trashed(t *testing.T, key string, kind model.NodeType) {
	t.Helper()
	ctx := context.Background()
	n, err := r.store.CreateNode(ctx, &model.Node{
		StorageID: r.sid, Name: "x", Path: "/" + key, StorageKey: "/x", PathHash: pathkey.Hash(r.sid, key), Type: kind,
	})
	require.NoError(t, err)
	require.NoError(t, r.store.SoftDeleteNode(ctx, n.ID))
}

func (r *strayRig) look(t *testing.T, after string) StrayList {
	t.Helper()
	l, err := r.svc.Strays(context.Background(), r.sid, after)
	require.NoError(t, err)
	return l
}

func strayPaths(l StrayList) []string {
	out := []string{}
	for _, e := range l.Entries {
		out = append(out, e.Path)
	}
	return out
}

// dyingMover moves its first `left` objects, then fails everything: a storage
// that stopped answering, or (as far as the trash can tell) a process killed
// between two objects.
type dyingMover struct {
	moverDrv
	left *int
}

var errDead = errors.New("the storage does not answer")

func (d dyingMover) Move(ctx context.Context, src, dst string) error {
	if _, isObject := d.files[src]; !isObject {
		return storage.ErrNotFound
	}
	if *d.left == 0 {
		return errDead
	}
	*d.left--
	return d.moverDrv.Move(ctx, src, dst)
}

// ⚠⚠ #572, both cases left: a folder on an object store is moved one object at
// a time, and the row is written after the last one. Whatever ends it before
// that leaves what was moved without a row.
func TestStrays_WhatADeleteThatCouldNotFinishLeftIsListed(t *testing.T) {
	r := newStrayRig(t, "Acme/a.txt", "Acme/sub/b.txt", "Acme/z.txt")
	left := 2
	key := oldKey(48*time.Hour, "Acme")
	_, err := PutAt(context.Background(), dyingMover{moverDrv{r.core}, &left}, "Acme", key)
	require.ErrorIs(t, err, errDead)

	l := r.look(t, "")
	var want []string
	for _, k := range r.core.keys() {
		if rest, in := strings.CutPrefix(k, key+"/"); in {
			want = append(want, "Acme/"+rest)
		}
	}
	require.Len(t, want, 2)
	assert.ElementsMatch(t, want, strayPaths(l))
	assert.Empty(t, l.Next)
	for _, e := range l.Entries {
		require.NotNil(t, e.DeletedAt)
		assert.WithinDuration(t, time.Now().Add(-48*time.Hour), *e.DeletedAt, time.Minute)
		assert.True(t, strings.HasPrefix(e.Key, key+"/"))
	}
}

// A row stands for what is at its path and for everything below it: a folder's
// one row for a file nobody catalogued, and a row of its own inside a folder
// that has none.
func TestStrays_ARowAnywhereAboveStandsForAFile(t *testing.T) {
	folder, loose, mixed := oldKey(3*time.Hour, "Folder"), oldKey(4*time.Hour, "loose.txt"), oldKey(5*time.Hour, "Mixed")
	unstamped := Prefix + "/by-hand.txt" // no delete of filex names a key so; only its exact row stands for it
	r := newStrayRig(t, folder+"/deep/er/a.txt", loose, mixed+"/own.txt", mixed+"/sub/b.txt", mixed+"/nobody.txt", unstamped)
	r.trashed(t, folder, model.NodeTypeDirectory)
	r.trashed(t, loose, model.NodeTypeFile)
	r.trashed(t, mixed+"/own.txt", model.NodeTypeFile)
	r.trashed(t, mixed+"/sub", model.NodeTypeDirectory)
	r.trashed(t, unstamped, model.NodeTypeFile)

	assert.Equal(t, []string{"Mixed/nobody.txt"}, strayPaths(r.look(t, "")))
	ctx := context.Background()
	for _, key := range []string{folder + "/deep/er/a.txt", loose, mixed + "/own.txt", mixed + "/sub/b.txt", unstamped} {
		assert.ErrorIs(t, r.svc.PurgeStray(ctx, r.sid, key), ErrNotStray, key)
		assert.ErrorIs(t, r.svc.TakeStray(ctx, r.sid, key, "out.txt"), ErrNotStray, key)
	}
	assert.Len(t, r.core.keys(), 6, "a file with an entry was touched")
}

// What a delete has just put there has no row YET.
func TestStrays_ADeleteAtWorkIsLeftAlone(t *testing.T) {
	fresh, hours := oldKey(5*time.Minute, "fresh.txt"), oldKey(6*time.Hour, "hours.txt")
	// A delete whose client has left goes on for storage.MutationCeiling.
	long := oldKey(storage.MutationCeiling, "long.txt")
	r := newStrayRig(t, fresh, hours, long)
	l := r.look(t, "")
	assert.Equal(t, []string{"hours.txt"}, strayPaths(l))
	assert.Equal(t, 2, l.Recent)
	assert.ErrorIs(t, r.svc.PurgeStray(context.Background(), r.sid, long), ErrNotStray)
	assert.ErrorIs(t, r.svc.PurgeStray(context.Background(), r.sid, fresh), ErrNotStray)

	// A delete asked for ten hours ago is still running, or waits to be
	// carried on: what it moved six hours ago is its own.
	r.svc.DeletesSince = func(_ context.Context, sid int64) (time.Time, bool, error) {
		assert.Equal(t, r.sid, sid)
		return time.Now().Add(-10 * time.Hour), true, nil
	}
	l = r.look(t, "")
	assert.Empty(t, l.Entries)
	assert.Equal(t, 3, l.Recent)
	assert.ErrorIs(t, r.svc.PurgeStray(context.Background(), r.sid, hours), ErrNotStray)
	assert.Len(t, r.core.keys(), 3)
}

// noAnswer is a database that does not answer the one question asked here.
type noAnswer struct{ db.Store }

func (noAnswer) GetNodeByPathIncludingDeleted(context.Context, int64, string) (*model.Node, error) {
	return nil, errors.New("connection reset")
}

// ⚠⚠ "The database did not answer" is not "no row": a trash full of entries
// would be offered for deletion.
func TestStrays_AnUnansweredQuestionIsNotAMissingRow(t *testing.T) {
	key := oldKey(3*time.Hour, "a.txt")
	r := newStrayRig(t, key)
	r.svc.Store = noAnswer{r.store}
	l, err := r.svc.Strays(context.Background(), r.sid, "")
	require.Error(t, err)
	assert.NotErrorIs(t, err, sql.ErrNoRows)
	assert.Empty(t, l.Entries)
	err = r.svc.PurgeStray(context.Background(), r.sid, key)
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrNotStray)
	assert.Equal(t, []string{key}, r.core.keys())
}

// noPaths does not answer which rows a delete left.
type noPaths struct{ db.Store }

func (noPaths) ListPathsFrom(context.Context, int64, string) ([]string, error) {
	return nil, errors.New("connection reset")
}

func TestStrays_UnansweredRowsOfADeleteAreNotMissing(t *testing.T) {
	key := oldKey(3*time.Hour, "a.txt")
	r := newStrayRig(t, key)
	r.svc.Store = noPaths{r.store}
	l, err := r.svc.Strays(context.Background(), r.sid, "")
	require.Error(t, err)
	assert.Empty(t, l.Entries)
	err = r.svc.PurgeStray(context.Background(), r.sid, key)
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrNotStray)
	assert.Equal(t, []string{key}, r.core.keys())
}

func TestStrays_PurgeAndTakeTouchOneFileAndTidyItsFolder(t *testing.T) {
	folder := oldKey(3*time.Hour, "Acme")
	r := newStrayRig(t, folder+"/a.txt", folder+"/sub/b.txt", folder+"/sub/.keepdir")
	ctx := context.Background()
	assert.ElementsMatch(t, []string{"Acme/a.txt", "Acme/sub/b.txt"}, strayPaths(r.look(t, "")), "a keep marker is nobody's file")

	require.NoError(t, r.svc.TakeStray(ctx, r.sid, folder+"/a.txt", "back/a.txt"))
	assert.ElementsMatch(t, []string{"back/a.txt", folder + "/sub/b.txt", folder + "/sub/.keepdir"}, r.core.keys())
	require.NoError(t, r.svc.PurgeStray(ctx, r.sid, folder+"/sub/b.txt"))
	r.svc.TidyStrays(ctx, r.sid, []string{folder + "/a.txt", folder + "/sub/b.txt"})
	assert.Equal(t, []string{"back/a.txt"}, r.core.keys(), "the marker of a folder with nothing left in it stays behind")
	assert.ErrorIs(t, r.svc.PurgeStray(ctx, r.sid, folder+"/sub/b.txt"), ErrNotStray)
}

// The key comes from a request: nothing outside the trash, no folder, no way
// around with dots.
func TestStrays_OnlyAFileUnderTheTrashIsOne(t *testing.T) {
	folder := oldKey(3*time.Hour, "Acme")
	r := newStrayRig(t, folder+"/a.txt", "live.txt")
	for _, key := range []string{"", "live.txt", Prefix, folder, folder + "/", Prefix + "/../live.txt", "/" + folder + "/a.txt", folder + "/none.txt", folder + `\..\..\live.txt`} {
		assert.ErrorIs(t, r.svc.PurgeStray(context.Background(), r.sid, key), ErrNotStray, "%q", key)
	}
	assert.Len(t, r.core.keys(), 2)

	// A disk follows `..`, where a store of keys has no such key.
	disk, root := &local.Driver{}, t.TempDir()
	require.NoError(t, disk.Init(context.Background(), map[string]any{"root": root}))
	live := filepath.Join(root, "live.txt")
	require.NoError(t, os.WriteFile(live, []byte("live"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(root, folder), 0o755))
	r.drv = disk
	for _, key := range []string{Prefix + "/../live.txt", folder + "/../../live.txt"} {
		assert.ErrorIs(t, r.svc.PurgeStray(context.Background(), r.sid, key), ErrNotStray, "%q", key)
		assert.FileExists(t, live, "%q", key)
	}
}

// A look that stops says where to go on, and going on finds the rest once.
func TestStrays_ALongTrashIsLookedAtInParts(t *testing.T) {
	var keys []string
	for i := range 620 {
		keys = append(keys, oldKey(time.Duration(i+3)*time.Hour, fmt.Sprintf("f%03d.txt", i)))
	}
	r := newStrayRig(t, keys...)
	first := r.look(t, "")
	assert.Len(t, first.Entries, 500)
	require.NotEmpty(t, first.Next)
	second := r.look(t, first.Next)
	assert.Len(t, second.Entries, 120)
	assert.Empty(t, second.Next)
	seen := map[string]bool{}
	for _, p := range append(strayPaths(first), strayPaths(second)...) {
		seen[p] = true
	}
	assert.Len(t, seen, 620)
}

// ⚠⚠ A person's deleted link to a folder lies in the trash like a folder: what
// is "under" it is live somewhere else, and has no row at that spelling.
func TestStrays_ALinkIsNeverFollowed(t *testing.T) {
	link, folder, own := oldKey(3*time.Hour, "Link"), oldKey(4*time.Hour, "Acme"), oldKey(5*time.Hour, "own.txt")
	inLink, inSub := link+"/live.txt", folder+"/sub/live.txt"
	r := newStrayRig(t, inLink, inSub, folder+"/a.txt", own)
	r.drv = linkStore{moverDrv: moverDrv{r.core}, links: map[string]bool{link: true, folder + "/sub": true}}
	ctx := context.Background()

	l := r.look(t, "")
	assert.ElementsMatch(t, []string{"Acme/a.txt", "own.txt"}, strayPaths(l))
	assert.Equal(t, 2, l.Links)
	for _, key := range []string{inLink, inSub, link} {
		assert.ErrorIs(t, r.svc.PurgeStray(ctx, r.sid, key), ErrNotStray, key)
		assert.ErrorIs(t, r.svc.TakeStray(ctx, r.sid, key, "out.txt"), ErrNotStray, key)
	}
	r.svc.TidyStrays(ctx, r.sid, []string{inLink, inSub})
	assert.Len(t, r.core.keys(), 4)

	// A storage that cannot tell a link from a folder: only what lies directly
	// in the trash.
	r.drv = moverDrv{r.core}
	l = r.look(t, "")
	assert.Equal(t, []string{"own.txt"}, strayPaths(l))
	assert.Equal(t, 2, l.Links)
	assert.ErrorIs(t, r.svc.PurgeStray(ctx, r.sid, folder+"/a.txt"), ErrNotStray)
	require.NoError(t, r.svc.PurgeStray(ctx, r.sid, own))
	assert.Len(t, r.core.keys(), 3)

	// One that sees some links, and cannot say of a folder that it is none.
	r = newStrayRig(t, folder+"/a.txt", own, link)
	r.drv = linkStore{moverDrv: moverDrv{r.core}, links: map[string]bool{link: true}, unsure: true}
	l = r.look(t, "")
	assert.NotContains(t, strayPaths(l), "Acme/a.txt")
	assert.ErrorIs(t, r.svc.PurgeStray(ctx, r.sid, folder+"/a.txt"), ErrNotStray)
	assert.ErrorIs(t, r.svc.PurgeStray(ctx, r.sid, link), ErrNotStray, "the entry itself was not asked about")
	require.NoError(t, r.svc.PurgeStray(ctx, r.sid, own))
}

// A name with a backslash is a file like any other on Linux, and a way to
// somewhere else on Windows: it is not offered, and not passed over silently.
func TestStrays_ANameWithABackslashIsCounted(t *testing.T) {
	folder := oldKey(3*time.Hour, "Acme")
	r := newStrayRig(t, folder+`/a\b.txt`, folder+"/a.txt", oldKey(4*time.Hour, `c\d.txt`))
	l := r.look(t, "")
	assert.Equal(t, []string{"Acme/a.txt"}, strayPaths(l))
	assert.Equal(t, 2, l.Links)
}

// The link question is asked again right before the change: a folder that
// became a link after the first answer keeps its file.
func TestStrays_ALinkIsAskedAboutRightBeforeTheChange(t *testing.T) {
	folder := oldKey(3*time.Hour, "Acme")
	key := folder + "/a.txt"
	ctx := context.Background()
	for name, do := range map[string]func(*strayRig) error{
		"purge": func(r *strayRig) error { return r.svc.PurgeStray(ctx, r.sid, key) },
		"take":  func(r *strayRig) error { return r.svc.TakeStray(ctx, r.sid, key, "out.txt") },
	} {
		t.Run(name, func(t *testing.T) {
			r := newStrayRig(t, key)
			links := map[string]bool{}
			r.drv = linkStore{moverDrv: moverDrv{r.core}, links: links, asked: func(p string) {
				if p == key {
					links[folder] = true // answered once; from now on a link
				}
			}}
			assert.ErrorIs(t, do(r), ErrNotStray)
			assert.Equal(t, []string{key}, r.core.keys())
		})
	}
}

// ⚠⚠ Two storages at one place have one trash and two sets of rows: each
// one's whole trash has no entry in the other.
func TestStrays_ATrashThatIsNotItsOwnAloneIsRefused(t *testing.T) {
	r := newStrayRig(t, oldKey(3*time.Hour, "a.txt"))
	ctx := context.Background()
	add := func(name, cfg string) *model.Storage {
		st, err := r.store.CreateStorage(ctx, &model.Storage{Name: name, Driver: "s3", MountPath: name, Enabled: true, ConfigJSON: []byte(cfg)})
		require.NoError(t, err)
		return st
	}
	mine := add("mine", `{"bucket":"b","prefix":"files"}`)
	add("beside", `{"bucket":"b","prefix":"files2"}`)
	require.NoError(t, r.svc.StrayPlace(ctx, mine.ID))

	twin := add("twin", `{"bucket":"b","prefix":"/files/","access_key":"other"}`)
	for _, id := range []int64{mine.ID, twin.ID} {
		assert.ErrorIs(t, r.svc.StrayPlace(ctx, id), ErrSharedTrash)
		_, err := r.svc.Strays(ctx, id, "")
		assert.ErrorIs(t, err, ErrSharedTrash)
	}
	require.NoError(t, r.svc.StrayPlace(ctx, r.sid))

	r.drv = linkStore{moverDrv: moverDrv{r.core}, links: map[string]bool{Prefix: true}}
	assert.ErrorIs(t, r.svc.StrayPlace(ctx, r.sid), ErrSharedTrash, "the trash folder is a link")
}
