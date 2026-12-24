package ops_test

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// noAnswer lists every entry of its storage, and gives no description of the
// one at `at`: what the local driver answers for a dead mount or a disk error
// (storage.MetaUnanswered).
type noAnswer struct {
	storage.Driver
	at   string
	kind storage.ObjectKind
}

func (d noAnswer) List(ctx context.Context, p string) ([]storage.Object, error) {
	objs, err := d.Driver.List(ctx, p)
	for i, o := range objs {
		if path.Join(p, o.Name) == d.at {
			objs[i] = storage.Object{Path: o.Path, Name: o.Name, Kind: d.kind,
				Metadata: map[string]string{storage.MetaUnanswered: "input/output error"}}
		}
	}
	return objs, err
}

// A folder moved or copied to another storage while the disk cannot describe
// something in it. The entry is not carried as an empty file or an empty
// folder, the operation fails with the disk's reason, and the source stays
// whole: a move deletes only what it carried.
func TestCross_AnEntryTheStorageCannotDescribeFailsTheTransfer(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind storage.ObjectKind
	}{
		{"file", storage.KindFile},
		{"folder", storage.KindDirectory},
		{"link", storage.KindSymlink},
	} {
		for _, op := range []string{ops.OpMove, ops.OpCopy} {
			t.Run(op+" "+tc.name, func(t *testing.T) {
				f := newCrossFixtureWrapped(t, func(d storage.Driver) storage.Driver {
					return noAnswer{Driver: d, at: "tree/sub/silent", kind: tc.kind}
				}, nil)
				writeA(t, f, "tree/a.txt", "a")
				kept := "tree/sub/silent"
				if tc.kind == storage.KindDirectory {
					kept = "tree/sub/silent/inside.txt"
				}
				writeA(t, f, kept, "still here")

				got := f.run(t, op, []string{"tree"}, "/")

				assert.Equal(t, ops.StatusFailed, got.Status, got.Error)
				assert.Contains(t, got.Error, "silent")
				assert.Contains(t, got.Error, "input/output error")
				b, err := os.ReadFile(filepath.Join(f.rootA, filepath.FromSlash(kept)))
				require.NoError(t, err, "the source was deleted")
				assert.Equal(t, "still here", string(b))
				_, err = os.Stat(filepath.Join(f.rootA, "tree", "a.txt"))
				assert.NoError(t, err, "the source was deleted")
				_, err = os.Stat(filepath.Join(f.rootB, "tree", "sub", "silent"))
				assert.ErrorIs(t, err, os.ErrNotExist, "the entry was carried")
			})
		}
	}
}
