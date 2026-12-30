package ops_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
)

// looseSource is a storage that says size of every file and then sends sends
// bytes. read counts what was taken from it.
type looseSource struct {
	*local.Driver
	size, sends int64
	read        *atomic.Int64
}

func (d looseSource) says(o storage.Object, err error) (storage.Object, error) {
	if err == nil && o.Kind == storage.KindFile {
		o.Size = d.size
	}
	return o, err
}

func (d looseSource) Stat(ctx context.Context, p string) (storage.Object, error) {
	return d.says(d.Driver.Stat(ctx, p))
}

func (d looseSource) List(ctx context.Context, p string) ([]storage.Object, error) {
	objs, err := d.Driver.List(ctx, p)
	for i := range objs {
		objs[i], _ = d.says(objs[i], nil)
	}
	return objs, err
}

type countedReader struct {
	r    io.Reader
	read *atomic.Int64
}

func (c countedReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read.Add(int64(n))
	return n, err
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func (d looseSource) Read(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(countedReader{io.LimitReader(zeros{}, d.sends), d.read}), nil
}

func looseFixture(t *testing.T, size, sends int64) (*crossFixture, *atomic.Int64) {
	t.Helper()
	var read atomic.Int64
	f := newCrossFixtureWrapped(t, func(d storage.Driver) storage.Driver {
		return looseSource{d.(*local.Driver), size, sends, &read}
	}, nil)
	writeA(t, f, "big.bin", "abc")
	return f, &read
}

// A source that sends more than it declared is stopped there: the declared
// size is what the quota was asked for.
func TestTransferBound_NoMoreThanTheSourceDeclared(t *testing.T) {
	const sends = 64 << 20
	f, read := looseFixture(t, 3, sends)
	go f.svc.Run(context.Background())
	defer f.svc.Stop()
	for _, kind := range []string{ops.OpCopy, ops.OpMove} {
		read.Store(0)
		op, err := f.svc.SubmitTo(context.Background(), kind, f.stA.ID, f.stB.ID, []string{"big.bin"}, "/")
		require.NoError(t, err)
		end := waitForOp(t, f.svc, op.ID)
		assert.Equal(t, ops.StatusFailed, end.Status)
		assert.Contains(t, end.Error, "more than the 3 bytes")
		assert.Less(t, read.Load(), int64(1<<20), "read on after the size it declared")
		assert.NoFileExists(t, filepath.Join(f.rootB, "big.bin"))
		assert.FileExists(t, filepath.Join(f.rootA, "big.bin"))
	}
}

// A source that does not know its sizes is asked about as its bytes come.
func TestTransferBound_AnUnknownSizeIsAskedForAsItComes(t *testing.T) {
	const limit = 20 << 20
	for name, c := range map[string]struct {
		sends int64
		fits  bool
	}{
		"past the quota":         {64 << 20, false},
		"fits":                   {limit - 1, true},
		"smaller than one step":  {5, true},
		"nothing comes at all":   {0, true},
		"one byte past the rest": {limit + 1, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, read := looseFixture(t, 0, c.sends)
			ctx := context.Background()
			u, err := f.store.CreateUser(ctx, "unknown@test.invalid", "x", model.RoleUser, "en", "UTC")
			require.NoError(t, err)
			var most atomic.Int64
			f.svc.SetTransferQuota(func(_ context.Context, _, _, add int64) error {
				if add > limit {
					return errors.New("limit")
				}
				most.Store(max(most.Load(), add))
				return nil
			})
			op, err := f.svc.SubmitTo(auth.WithUser(ctx, u), ops.OpCopy, f.stA.ID, f.stB.ID, []string{"big.bin"}, "/")
			require.NoError(t, err)
			go f.svc.Run(ctx)
			defer f.svc.Stop()
			end := waitForOp(t, f.svc, op.ID)
			if !c.fits {
				assert.Equal(t, ops.StatusFailed, end.Status)
				assert.Contains(t, end.Error, "limit")
				assert.LessOrEqual(t, read.Load(), int64(limit+1<<20))
				assert.NoFileExists(t, filepath.Join(f.rootB, "big.bin"))
				return
			}
			require.Equal(t, ops.StatusOK, end.Status, end.Error)
			assert.Len(t, readB(t, f, "big.bin"), int(c.sends))
			assert.GreaterOrEqual(t, most.Load(), c.sends)
		})
	}
}

// Every byte is asked for once, a rewound body included, and a source that can
// be rewound still can.
func TestTransferBound_ABodyReadAgain(t *testing.T) {
	src := struct {
		io.ReadSeeker
		io.Closer
	}{bytes.NewReader(make([]byte, 100)), io.NopCloser(nil)}
	var asked int64
	// No step fits, so what was asked for is what was read.
	rc := ops.BoundSource(src, 0, func(n int64) error {
		if n > 100 {
			return errors.New("no room")
		}
		asked += n
		return nil
	})
	_, err := io.Copy(io.Discard, rc)
	require.NoError(t, err)
	once := asked
	sk, ok := rc.(io.Seeker)
	require.True(t, ok)
	_, err = sk.Seek(0, io.SeekStart)
	require.NoError(t, err)
	n, err := io.Copy(io.Discard, rc)
	require.NoError(t, err)
	assert.EqualValues(t, 100, n)
	assert.Equal(t, once, asked)

	_, ok = ops.BoundSource(io.NopCloser(strings.NewReader("abc")), 3, nil).(io.Seeker)
	assert.False(t, ok, "one that cannot is not said to")
}

// A move that carries on after a restart takes the person's own files off
// again by the size they landed with, also when the source does not know it.
func TestTransferBound_AKeptFileOfUnknownSizeIsCredited(t *testing.T) {
	w := &transferBarrier{entered: make(chan string, 20), release: make(chan struct{}), writes: map[string]int{}, blockAt: 2}
	f := newCrossFixtureWrapped(t,
		func(d storage.Driver) storage.Driver { return &sizeless{d.(*local.Driver)} },
		func(d storage.Driver) storage.Driver { w.Driver = d.(*local.Driver); return w })
	f.svc.SetTransferWorkers(1)
	ctx := context.Background()
	u, err := f.store.CreateUser(ctx, "kept@test.invalid", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	writeA(t, f, "tree/a", strings.Repeat("m", 100))
	writeA(t, f, "tree/b", "abc")
	_, err = f.store.CreateNode(ctx, &model.Node{
		StorageID: f.stA.ID, Name: "a", Path: "tree/a", PathHash: opsPathHash(f.stA.ID, "tree/a"),
		Type: model.NodeTypeFile, Size: 100, OwnerID: &u.ID,
	})
	require.NoError(t, err)
	f.svc.SetTransferQuota(func(_ context.Context, _, _, add int64) error {
		if add > 0 {
			return errors.New("limit")
		}
		return nil
	})
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	op, err := f.svc.SubmitTo(auth.WithUser(ctx, u), ops.OpMove, f.stA.ID, f.stB.ID, []string{"tree"}, "/")
	require.NoError(t, err)
	go f.svc.Run(run)
	require.Equal(t, "tree/b", strings.TrimPrefix(w.wait(t), "/"))
	cancel()
	f.svc.Stop()
	close(w.release)

	require.NoError(t, f.svc.Migrate(ctx))
	go f.svc.Run(ctx)
	defer f.svc.Stop()
	end := waitForOp(t, f.svc, op.ID)
	require.Equal(t, ops.StatusOK, end.Status, end.Error)
	assert.Equal(t, 1, w.writes["tree/a"]+w.writes["/tree/a"], "the file that had landed was written again")
	assert.Equal(t, "abc", readB(t, f, "tree/b"))
}

// A transfer outside the queue is held to the quota its caller names, in the
// quota's own words, and leaves no half file.
func TestTransferBound_ACallersOwnTransferIsHeldToItsQuota(t *testing.T) {
	const limit = 20 << 20
	full := errors.New("limit")
	for name, c := range map[string]struct {
		size, sends int64
		own, fits   bool
	}{
		"known, past the quota":   {limit + 1, limit + 1, false, false},
		"known, fits":             {limit, limit, false, true},
		"known, their own":        {limit + 1, limit + 1, true, true},
		"unknown, past the quota": {0, 2 * limit, false, false},
		"unknown, fits":           {0, limit, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := looseFixture(t, c.size, c.sends)
			q := &ops.TransferQuota{
				Check: func(_ context.Context, add int64) error {
					if add > limit {
						return full
					}
					return nil
				},
				Own: func(context.Context, string) bool { return c.own },
			}
			_, err := ops.Transfer(context.Background(), f.drvA, f.drvB, "big.bin", "big.bin", ops.TransferHooks{Quota: q})
			if !c.fits {
				require.ErrorIs(t, err, full)
				assert.NoFileExists(t, filepath.Join(f.rootB, "big.bin"))
				return
			}
			require.NoError(t, err)
			assert.Len(t, readB(t, f, "big.bin"), int(c.sends))
		})
	}
}

// The person's own file is taken off before the catalogue has it: a file going
// beside it at that moment is not refused for bytes that are about to go.
func TestTransferBound_AnOwnFileIsCreditedBeforeItIsCatalogued(t *testing.T) {
	f := newCrossFixture(t, nil)
	writeA(t, f, "mine", strings.Repeat("m", 100))
	writeA(t, f, "theirs", "abc")
	ctx := context.Background()
	var asked []int64
	q := &ops.TransferQuota{
		Check: func(_ context.Context, add int64) error { asked = append(asked, add); return nil },
		Own:   func(_ context.Context, src string) bool { return src == "mine" },
	}
	_, err := ops.Transfer(ctx, f.drvA, f.drvB, "mine", "mine", ops.TransferHooks{
		Quota: q,
		OnFile: func(_, _ string, _ int64, _ string) {
			_, err := ops.Transfer(ctx, f.drvA, f.drvB, "theirs", "theirs", ops.TransferHooks{Quota: q})
			require.NoError(t, err)
		},
	})
	require.NoError(t, err)
	require.Equal(t, []int64{3 - 100}, asked)
}
