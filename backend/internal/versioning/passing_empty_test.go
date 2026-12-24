package versioning_test

// The empty state in the middle of a save (passing_empty.go, GitHub #201):
// when it is left out of the history, and every case in which it is not.

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// writeFixture is one file and the writes of it, each the way a write door
// does one: the guard, the bytes, the row, the write hook.
type writeFixture struct {
	store db.Store
	svc   *versioning.Service
	st    int64
	root  string
	node  *model.Node
	now   time.Time
}

func newWriteFixture(t *testing.T) *writeFixture {
	t.Helper()
	store, svc, st, root := newGuardFixture(t)
	f := &writeFixture{store: store, svc: svc, st: st, root: root, now: time.Now()}
	f.node = seedLiveFile(t, store, st, root, "a.txt", "before")
	t.Cleanup(versioning.SetEmptyClock(func() time.Time { return f.now }))
	return f
}

func (f *writeFixture) live() string { return filepath.Join(f.root, "a.txt") }

func (f *writeFixture) write(t *testing.T, ctx context.Context, body string) {
	t.Helper()
	require.NoError(t, f.svc.GuardOverwrite(ctx, f.st, "a.txt"))
	require.NoError(t, os.WriteFile(f.live(), []byte(body), 0o644))
	require.NoError(t, f.store.UpdateNodeMeta(ctx, f.node.ID, int64(len(body)), "text/plain", "", time.Now()))
	n, err := f.store.GetNode(ctx, f.node.ID)
	require.NoError(t, err)
	writehook.EmitWritten(ctx, f.st, n, writehook.OriginDAV, writehook.Replaced)
}

// bodies is what the versions hold, oldest first.
func (f *writeFixture) bodies(t *testing.T) []string {
	t.Helper()
	vs, err := f.svc.List(context.Background(), f.node.ID)
	require.NoError(t, err)
	out := []string{}
	for i := len(vs) - 1; i >= 0; i-- {
		b, err := os.ReadFile(filepath.Join(f.root, filepath.FromSlash(vs[i].StorageKey)))
		require.NoError(t, err)
		out = append(out, string(b))
	}
	return out
}

func writer(user int64, src activity.Source) context.Context {
	return activity.WithSource(auth.WithUser(context.Background(), &model.User{ID: user}), src)
}

var overDAV = activity.Source{Protocol: activity.ProtocolWebDAV, IP: "192.0.2.1"}

func TestPassingEmpty_IsNoVersion(t *testing.T) {
	f := newWriteFixture(t)
	alice := writer(1, overDAV)
	f.write(t, alice, "")
	f.now = f.now.Add(140 * time.Millisecond)
	f.write(t, alice, "after")
	assert.Equal(t, []string{"before"}, f.bodies(t))
	assert.Zero(t, versioning.EmptyNotes(), "a file with content is still noted as empty")
}

// A file somebody empties and leaves empty is a state it had.
func TestPassingEmpty_AFileLeftEmptyIsKept(t *testing.T) {
	f := newWriteFixture(t)
	alice := writer(1, overDAV)
	f.write(t, alice, "")
	f.now = f.now.Add(versioning.EmptyPassing)
	f.write(t, alice, "after")
	assert.Equal(t, []string{"before", ""}, f.bodies(t))
}

// Writing it empty again does not start the time anew: what counts is how
// long the file has been empty.
func TestPassingEmpty_RepeatedEmptyWritesDoNotStretchIt(t *testing.T) {
	f := newWriteFixture(t)
	alice := writer(1, overDAV)
	step := versioning.EmptyPassing * 6 / 10
	f.write(t, alice, "")
	f.now = f.now.Add(step)
	f.write(t, alice, "")
	f.now = f.now.Add(step)
	f.write(t, alice, "after")
	assert.Equal(t, []string{"before", ""}, f.bodies(t))
}

// A clock that went back answers nothing, and the version is taken.
func TestPassingEmpty_AClockThatWentBackKeepsIt(t *testing.T) {
	f := newWriteFixture(t)
	alice := writer(1, overDAV)
	f.write(t, alice, "")
	f.now = f.now.Add(-time.Hour)
	f.write(t, alice, "after")
	assert.Equal(t, []string{"before", ""}, f.bodies(t))
}

// The storage's dates are not asked: a remote disk's clock may be years off
// in either direction.
func TestPassingEmpty_TheStoragesClockIsNotAsked(t *testing.T) {
	for _, year := range []int{1999, 2099} {
		f := newWriteFixture(t)
		alice := writer(1, overDAV)
		f.write(t, alice, "")
		at := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
		require.NoError(t, os.Chtimes(f.live(), at, at))
		f.now = f.now.Add(time.Second)
		f.write(t, alice, "after")
		assert.Equal(t, []string{"before"}, f.bodies(t), "storage clock in %d", year)

		f.write(t, alice, "")
		require.NoError(t, os.Chtimes(f.live(), at, at))
		f.now = f.now.Add(time.Minute)
		f.write(t, alice, "later")
		assert.Equal(t, []string{"before", "after", ""}, f.bodies(t), "storage clock in %d", year)
	}
}

// Somebody else, the same person from somewhere else, and nobody.
func TestPassingEmpty_AnotherWriterKeepsIt(t *testing.T) {
	for name, second := range map[string]context.Context{
		"another person":     writer(2, overDAV),
		"another protocol":   writer(1, activity.Source{Protocol: activity.ProtocolSFTP, IP: "192.0.2.1"}),
		"another address":    writer(1, activity.Source{Protocol: activity.ProtocolWebDAV, IP: "192.0.2.9"}),
		"another credential": writer(1, activity.Source{Protocol: activity.ProtocolWebDAV, IP: "192.0.2.1", Credential: "token:x"}),
		"nobody":             activity.WithSource(context.Background(), overDAV),
	} {
		t.Run(name, func(t *testing.T) {
			f := newWriteFixture(t)
			f.write(t, writer(1, overDAV), "")
			f.write(t, second, "after")
			assert.Equal(t, []string{"before", ""}, f.bodies(t))
		})
	}
	t.Run("nobody twice", func(t *testing.T) {
		f := newWriteFixture(t)
		nobody := activity.WithSource(context.Background(), overDAV)
		f.write(t, nobody, "")
		f.write(t, nobody, "after")
		assert.Equal(t, []string{"before", ""}, f.bodies(t))
	})
}

// Bytes that landed without filex knowing (a program on the server's own
// disk) while the catalogue still says empty: they are kept.
func TestPassingEmpty_BytesThatAreThereAreKept(t *testing.T) {
	f := newWriteFixture(t)
	alice := writer(1, overDAV)
	f.write(t, alice, "")
	require.NoError(t, os.WriteFile(f.live(), []byte("from outside"), 0o644))
	f.write(t, alice, "after")
	assert.Equal(t, []string{"before", "from outside"}, f.bodies(t))
}

// sizelessDriver says 0 for every size, as a backend that does not know one
// may, and cannot copy on its side.
type sizelessDriver struct{ d *local.Driver }

func (s sizelessDriver) Init(ctx context.Context, cfg map[string]any) error {
	return s.d.Init(ctx, cfg)
}
func (s sizelessDriver) Name() string                       { return "sizeless" }
func (s sizelessDriver) Capabilities() storage.Capabilities { return s.d.Capabilities() }
func (s sizelessDriver) List(ctx context.Context, p string) ([]storage.Object, error) {
	return s.d.List(ctx, p)
}
func (s sizelessDriver) Read(ctx context.Context, p string) (io.ReadCloser, error) {
	return s.d.Read(ctx, p)
}
func (s sizelessDriver) Write(ctx context.Context, p string, r io.Reader, _ int64) error {
	return s.d.Write(ctx, p, r, -1)
}
func (s sizelessDriver) Stat(ctx context.Context, p string) (storage.Object, error) {
	o, err := s.d.Stat(ctx, p)
	o.Size, o.Mtime = 0, time.Time{}
	return o, err
}

func TestPassingEmpty_ASizeOfZeroIsReadBeforeItIsBelieved(t *testing.T) {
	f := newWriteFixture(t)
	drv := &local.Driver{}
	require.NoError(t, drv.Init(context.Background(), map[string]any{"root": f.root}))
	f.svc = versioning.New(f.store, func(int64) (storage.Driver, error) { return sizelessDriver{drv}, nil })
	alice := writer(1, overDAV)

	f.write(t, alice, "")
	require.NoError(t, os.WriteFile(f.live(), []byte("content"), 0o644))
	f.write(t, alice, "after")
	assert.Equal(t, []string{"before", "content"}, f.bodies(t))

	f.write(t, alice, "")
	f.write(t, alice, "last")
	assert.Equal(t, []string{"before", "content", "after"}, f.bodies(t))
}

// What a person asks for by hand is taken: "take a version now", and what a
// restore replaces.
func TestPassingEmpty_AskedForByHandItIsTaken(t *testing.T) {
	f := newWriteFixture(t)
	alice := writer(1, overDAV)
	f.write(t, alice, "")
	v, err := f.svc.Snapshot(alice, f.node.ID)
	require.NoError(t, err)
	require.NotNil(t, v)
	require.NoError(t, f.svc.GuardOverwrite(versioning.KeepingEmpty(alice), f.st, "a.txt"))
	assert.Equal(t, []string{"before", "", ""}, f.bodies(t))
}

// The notes are bounded, and one that does not fit costs a version, never the
// other way round.
func TestPassingEmpty_TheNotesAreBounded(t *testing.T) {
	f := newWriteFixture(t)
	alice := writer(1, overDAV)
	for i := int64(1); i <= versioning.EmptyNotesMax+10; i++ {
		writehook.EmitWritten(alice, f.st+1000, &model.Node{ID: i, Type: model.NodeTypeFile}, writehook.OriginDAV, writehook.Created)
	}
	assert.Equal(t, versioning.EmptyNotesMax, versioning.EmptyNotes())
	f.write(t, alice, "")
	f.write(t, alice, "after")
	assert.Equal(t, []string{"before", ""}, f.bodies(t))

	f.now = f.now.Add(versioning.EmptyPassing)
	f.write(t, alice, "")
	assert.Equal(t, 1, versioning.EmptyNotes(), "old notes stayed")
}
