package versioning_test

// Two versions of one file taken at the same moment. Both got the same number
// and the same key; the database let one of them have the number, and the
// other deleted "its" copy - the winner's content.

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/versioning"
)

// hookedDriver calls after once each copy or move into the history is made.
type hookedDriver struct {
	*local.Driver
	after func(dst string) error
}

func (h *hookedDriver) Copy(ctx context.Context, src, dst string) error {
	if err := h.Driver.Copy(ctx, src, dst); err != nil {
		return err
	}
	return h.after(dst)
}

func (h *hookedDriver) Move(ctx context.Context, src, dst string) error {
	if err := h.Driver.Move(ctx, src, dst); err != nil {
		return err
	}
	return h.after(dst)
}

// hooked is another server on the fixture's database and storage, that calls
// after once a copy is made and its row is not.
func (f *writeFixture) hooked(t *testing.T, store db.Store, after func(dst string) error) *versioning.Service {
	t.Helper()
	drv := &local.Driver{}
	require.NoError(t, drv.Init(context.Background(), map[string]any{"root": f.root}))
	return versioning.New(store, func(int64) (storage.Driver, error) { return &hookedDriver{Driver: drv, after: after}, nil })
}

// stored is how many contents the history's folder holds.
func (f *writeFixture) stored(t *testing.T) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(filepath.Join(f.root, ".versions"), func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return 0
	}
	require.NoError(t, err)
	return n
}

// Two saves at once, in one server: they are made to meet after the copy and
// before the row when nothing keeps them apart.
func TestSnapshot_TwoAtOnce(t *testing.T) {
	f := newWriteFixture(t)
	met := make(chan struct{}, 2)
	both := make(chan struct{})
	svc := f.hooked(t, f.store, func(string) error {
		met <- struct{}{}
		if len(met) == 2 {
			close(both)
		}
		select {
		case <-both:
		case <-time.After(200 * time.Millisecond):
		}
		return nil
	})
	errs := make(chan error, 2)
	for range 2 {
		go func() { _, err := svc.Snapshot(context.Background(), f.node.ID); errs <- err }()
	}
	require.NoError(t, <-errs)
	require.NoError(t, <-errs)
	assert.Equal(t, []string{"before", "before"}, f.bodies(t))
}

// A restore and a save at once.
func TestSnapshot_ARestoreAndASaveAtOnce(t *testing.T) {
	ctx := context.Background()
	f := newWriteFixture(t)
	v, err := f.svc.Snapshot(ctx, f.node.ID)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(f.live(), []byte("newer!"), 0o644))
	met := make(chan struct{}, 8)
	svc := f.hooked(t, f.store, func(dst string) error {
		if dst != "a.txt" {
			met <- struct{}{}
			for end := time.Now().Add(200 * time.Millisecond); len(met) < 2 && time.Now().Before(end); {
				time.Sleep(time.Millisecond)
			}
		}
		return nil
	})
	errs := make(chan error, 2)
	go func() { errs <- svc.Restore(ctx, f.node.ID, v.ID, true) }()
	go func() { _, err := svc.Snapshot(ctx, f.node.ID); errs <- err }()
	require.NoError(t, <-errs)
	require.NoError(t, <-errs)
	assert.Len(t, f.bodies(t), 3)
}

// Two servers on one database: no lock of one keeps the other away, and the
// database lets one of them have the number.
func TestSnapshot_AnotherServerTookTheNumber(t *testing.T) {
	ctx := context.Background()
	f := newWriteFixture(t)
	other := f.svc
	first := true
	svc := f.hooked(t, f.store, func(string) error {
		if !first {
			return nil
		}
		first = false
		_, err := other.Snapshot(ctx, f.node.ID)
		return err
	})
	v, err := svc.Snapshot(ctx, f.node.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, v.VersionN)
	assert.Equal(t, []string{"before", "before"}, f.bodies(t))
	assert.Equal(t, 2, f.stored(t))
}

func TestKeepAsVersion_AnotherServerTookTheNumber(t *testing.T) {
	ctx := context.Background()
	f := newWriteFixture(t)
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "old.txt"), []byte("the old"), 0o644))
	other := f.svc
	first := true
	svc := f.hooked(t, f.store, func(string) error {
		if !first {
			return nil
		}
		first = false
		_, err := other.Snapshot(ctx, f.node.ID)
		return err
	})
	require.NoError(t, svc.KeepAsVersion(ctx, f.st, f.node, "old.txt"))
	assert.Equal(t, []string{"before", "the old"}, f.bodies(t))
	assert.Equal(t, 2, f.stored(t))
}

// answerStore answers CreateNodeVersion itself, after the row is made or
// without making it.
type answerStore struct {
	db.Store
	made bool
}

var errLost = errors.New("the connection was lost")

func (s *answerStore) CreateNodeVersion(ctx context.Context, v *model.NodeVersion) (*model.NodeVersion, error) {
	if s.made {
		if _, err := s.Store.CreateNodeVersion(ctx, v); err != nil {
			return nil, err
		}
	}
	return nil, errLost
}

// The row is there and the answer was lost: its content stays.
func TestSnapshot_ARowWhoseAnswerWasLostKeepsItsContent(t *testing.T) {
	f := newWriteFixture(t)
	svc := f.hooked(t, &answerStore{Store: f.store, made: true}, func(string) error { return nil })
	v, err := svc.Snapshot(context.Background(), f.node.ID)
	require.NoError(t, err)
	assert.NotZero(t, v.ID)
	assert.Equal(t, []string{"before"}, f.bodies(t))
}

// What could not be kept leaves nothing behind: no row, and no copy nobody
// will ever find.
func TestSnapshot_AFailedOneLeavesNothing(t *testing.T) {
	f := newWriteFixture(t)
	svc := f.hooked(t, &answerStore{Store: f.store}, func(string) error { return nil })
	_, err := svc.Snapshot(context.Background(), f.node.ID)
	require.ErrorIs(t, err, errLost)
	assert.Empty(t, f.bodies(t))
	assert.Zero(t, f.stored(t), "the row was refused")

	svc = f.hooked(t, f.store, func(string) error { return errDisk })
	_, err = svc.Snapshot(context.Background(), f.node.ID)
	require.ErrorIs(t, err, errDisk)
	assert.Zero(t, f.stored(t), "the copy broke off")
}

// The bytes an app or a program put in the trash go back there.
func TestKeepAsVersion_AFailedOneGivesTheBytesBack(t *testing.T) {
	f := newWriteFixture(t)
	old := filepath.Join(f.root, "old.txt")
	require.NoError(t, os.WriteFile(old, []byte("the old"), 0o644))
	svc := f.hooked(t, &answerStore{Store: f.store}, func(string) error { return nil })
	require.ErrorIs(t, svc.KeepAsVersion(context.Background(), f.st, f.node, "old.txt"), errLost)
	b, err := os.ReadFile(old)
	require.NoError(t, err)
	assert.Equal(t, "the old", string(b))
	assert.Zero(t, f.stored(t))
}

// leavingDriver is a storage over the network whose caller leaves as the
// version is copied back: what is asked of it afterwards on the caller's
// context fails.
type leavingDriver struct {
	*local.Driver
	leave context.CancelFunc
}

func (l *leavingDriver) Copy(ctx context.Context, src, dst string) error {
	if dst == "a.txt" {
		l.leave()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return l.Driver.Copy(ctx, src, dst)
}

// A browser closed in the middle of a restore: the file and what filex knows
// of it are both the version's.
func TestRestore_FinishesWhenTheCallerLeaves(t *testing.T) {
	f := newWriteFixture(t)
	v, err := f.svc.Snapshot(context.Background(), f.node.ID)
	require.NoError(t, err)
	f.write(t, context.Background(), "much longer than before")
	drv := &local.Driver{}
	require.NoError(t, drv.Init(context.Background(), map[string]any{"root": f.root}))
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	f.svc.Resolver = func(int64) (storage.Driver, error) { return &leavingDriver{Driver: drv, leave: leave}, nil }
	require.NoError(t, f.svc.Restore(ctx, f.node.ID, v.ID, true))
	assert.Equal(t, "before", f.liveBody(t))
	n, err := f.store.GetNode(context.Background(), f.node.ID)
	require.NoError(t, err)
	assert.EqualValues(t, len("before"), n.Size)
}

// A version that waited for another one is of the file as it is when its turn
// comes, not as it was when it began to wait.
func TestSnapshot_ReadsTheFileWhenItsTurnComes(t *testing.T) {
	ctx := context.Background()
	f := newWriteFixture(t)
	began, cont := make(chan struct{}), make(chan struct{})
	first := true
	svc := f.hooked(t, f.store, func(string) error {
		if first {
			first = false
			close(began)
			<-cont
		}
		return nil
	})
	errs := make(chan error, 2)
	go func() { _, err := svc.Snapshot(ctx, f.node.ID); errs <- err }()
	<-began
	go func() { _, err := svc.Snapshot(ctx, f.node.ID); errs <- err }()
	time.Sleep(200 * time.Millisecond) // the second one is waiting now
	require.NoError(t, os.WriteFile(f.live(), []byte("much longer"), 0o644))
	require.NoError(t, f.store.UpdateNodeMeta(ctx, f.node.ID, 11, "", "the-new-tag", time.Now()))
	close(cont)
	require.NoError(t, <-errs)
	require.NoError(t, <-errs)
	require.Equal(t, []string{"before", "much longer"}, f.bodies(t))
	vs, err := f.svc.List(ctx, f.node.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(11), vs[0].Size)
	assert.Equal(t, "the-new-tag", vs[0].Etag)
}

// The size is the one of the bytes kept: a file replaced outside filex since
// the last scan has another one than its row.
func TestSnapshot_SizeIsOfTheBytesKept(t *testing.T) {
	f := newWriteFixture(t)
	require.NoError(t, os.WriteFile(f.live(), []byte("much longer"), 0o644))
	v, err := f.svc.Snapshot(context.Background(), f.node.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(11), v.Size)
}

// silentStore loses the answer of CreateNodeVersion and does not list the
// versions afterwards either: nobody knows whether the row is there.
type silentStore struct{ answerStore }

func (s *silentStore) ListNodeVersions(context.Context, int64) ([]*model.NodeVersion, error) {
	return nil, errLost
}

// Whether the row was made is not known: the version has its content if it
// was, and the trash entry has it if it was not.
func TestKeepAsVersion_NotSureKeepsTheContentInBothPlaces(t *testing.T) {
	f := newWriteFixture(t)
	old := filepath.Join(f.root, "old.txt")
	require.NoError(t, os.WriteFile(old, []byte("the old"), 0o644))
	svc := f.hooked(t, &silentStore{answerStore{Store: f.store, made: true}}, func(string) error { return nil })
	require.ErrorIs(t, svc.KeepAsVersion(context.Background(), f.st, f.node, "old.txt"), errLost)
	b, err := os.ReadFile(old)
	require.NoError(t, err)
	assert.Equal(t, "the old", string(b))
	assert.Equal(t, []string{"the old"}, f.bodies(t), "the version is listed and has nothing behind it")
}
