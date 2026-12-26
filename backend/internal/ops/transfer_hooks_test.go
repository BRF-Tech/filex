package ops_test

import (
	"context"
	"errors"
	"path"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
)

// hookPair is two local storages with a small tree in the first.
func hookPair(t *testing.T) (src, dst storage.Driver) {
	t.Helper()
	src, dst = &local.Driver{}, &local.Driver{}
	require.NoError(t, src.Init(context.Background(), map[string]any{"root": t.TempDir()}))
	require.NoError(t, dst.Init(context.Background(), map[string]any{"root": t.TempDir()}))
	for p, data := range map[string]string{"tree/a.txt": "a", "tree/b.txt": "b", "tree/sub/c.txt": "c", "tree/z.txt": "z", "tree/.versions/v": "v"} {
		if dir := path.Dir(p); dir != "." {
			require.NoError(t, src.(storage.Mkdirer).Mkdir(context.Background(), dir))
		}
		require.NoError(t, src.(storage.Writer).Write(context.Background(), p, strings.NewReader(data), int64(len(data))))
	}
	return src, dst
}

func carried(d storage.Driver, p string) bool {
	_, err := d.Stat(context.Background(), p)
	return err == nil
}

// Place answers where an entry goes - a folder's children follow it - or
// settles it by saying it is not carried.
func TestTransfer_PlaceDecidesWhereAnEntryGoes(t *testing.T) {
	src, dst := hookPair(t)
	hooks := ops.TransferHooks{Place: func(_ context.Context, from, to string, _ storage.Object) (string, bool, error) {
		switch from {
		case "tree/b.txt":
			return "", false, nil
		case "tree/sub":
			return "tree/moved", true, nil
		}
		return to, true, nil
	}}
	_, err := ops.Transfer(context.Background(), src, dst, "tree", "tree", hooks)
	require.NoError(t, err)
	assert.True(t, carried(dst, "tree/a.txt"))
	assert.False(t, carried(dst, "tree/b.txt"))
	assert.True(t, carried(dst, "tree/moved/c.txt"))
	assert.False(t, carried(dst, "tree/sub"))
}

// Failed is told what could not be carried, a folder with one of filex's own
// names among it; nil goes on with the next entry, an error ends the walk and
// is asked once.
func TestTransfer_FailedDecidesWhetherToGoOn(t *testing.T) {
	bad := errors.New("no")
	refuse := func(_ context.Context, from, to string, _ storage.Object) (string, bool, error) {
		if from == "tree/sub/c.txt" {
			return "", false, bad
		}
		return to, true, nil
	}

	src, dst := hookPair(t)
	told := map[string]error{}
	_, err := ops.Transfer(context.Background(), src, dst, "tree", "tree", ops.TransferHooks{Place: refuse,
		Failed: func(_ context.Context, from, _ string, _ storage.Object, err error) error {
			told[from] = err
			return nil
		}})
	require.NoError(t, err)
	assert.True(t, carried(dst, "tree/z.txt"), "the walk went on")
	assert.Len(t, told, 2)
	assert.ErrorIs(t, told["tree/sub/c.txt"], bad)
	assert.ErrorIs(t, told["tree/.versions"], ops.ErrReservedName)

	src, dst = hookPair(t)
	asked, stop := 0, errors.New("stop")
	_, err = ops.Transfer(context.Background(), src, dst, "tree", "tree", ops.TransferHooks{Place: refuse,
		Failed: func(_ context.Context, from, _ string, _ storage.Object, _ error) error {
			if from == "tree/.versions" {
				return nil
			}
			asked++
			return stop
		}})
	assert.ErrorIs(t, err, stop)
	assert.Equal(t, 1, asked, "asked once, not again for every folder above")
	assert.False(t, carried(dst, "tree/z.txt"), "the walk ended")

	// Without the hook the first failure ends it, as a move needs.
	src, dst = hookPair(t)
	_, err = ops.Transfer(context.Background(), src, dst, "tree", "tree", ops.TransferHooks{Place: refuse})
	assert.ErrorIs(t, err, bad)
}
