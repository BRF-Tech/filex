package local

import (
	"io/fs"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// failingEntry is a name the disk lists and cannot describe.
type failingEntry struct {
	name string
	mode fs.FileMode
	err  error
}

func (f failingEntry) Name() string               { return f.name }
func (f failingEntry) IsDir() bool                { return f.mode.IsDir() }
func (f failingEntry) Type() fs.FileMode          { return f.mode }
func (f failingEntry) Info() (fs.FileInfo, error) { return nil, f.err }

// An entry the disk cannot describe is left out only when it is gone, or not
// this account's to see. A dead network mount or a disk error keeps its name
// in the folder, says so, and does not take the folder's other entries along.
func TestList_AnEntryTheDiskCannotDescribe(t *testing.T) {
	d := &Driver{}
	for err, leftOut := range map[error]bool{
		syscall.ENOENT: true, syscall.EACCES: true,
		syscall.EIO: false, syscall.ESTALE: false, syscall.ENOTCONN: false,
	} {
		for mode, kind := range map[fs.FileMode]storage.ObjectKind{
			0: storage.KindFile, fs.ModeDir: storage.KindDirectory, fs.ModeSymlink: storage.KindSymlink,
		} {
			bad := failingEntry{"m", mode, &fs.PathError{Op: "lstat", Path: "/nowhere/k/m", Err: err}}
			objs, lerr := d.describe("k", "/nowhere/k", []fs.DirEntry{bad})
			require.NoError(t, lerr, "%v", err)
			if leftOut {
				assert.Empty(t, objs, "%v", err)
				continue
			}
			require.Len(t, objs, 1, "%v", err)
			assert.Equal(t, "k/m", objs[0].Path)
			assert.Equal(t, kind, objs[0].Kind)
			assert.Equal(t, err.Error(), objs[0].Unanswered(), "the reason, without the server's own path")
		}
	}
	objs, err := d.describe("k", "/nowhere/k", []fs.DirEntry{failingEntry{"p", fs.ModeNamedPipe, syscall.EIO}})
	require.NoError(t, err)
	assert.Empty(t, objs, "a pipe is never listed")
}
