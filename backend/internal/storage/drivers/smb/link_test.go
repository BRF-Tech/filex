package smb

import (
	"io/fs"
	"os"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// ⚠⚠ Samba shows a link inside the share as a plain folder: "it is a folder"
// must never read as "it is not a link".
func TestLinkOf_AFolderIsNoAnswer(t *testing.T) {
	info := func(mode os.FileMode) os.FileInfo {
		in, err := fs.Stat(fstest.MapFS{"x": {Mode: mode}}, "x")
		require.NoError(t, err)
		return in
	}
	link, err := linkOf(info(os.ModeDir))
	assert.ErrorIs(t, err, storage.ErrUnsupported)
	assert.False(t, link)
	link, err = linkOf(info(0))
	require.NoError(t, err)
	assert.False(t, link)
}
