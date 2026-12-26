package sftp

import (
	"context"
	"strings"
	"testing"

	"github.com/pkg/sftp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// Stat follows a link on the server, so what deletes by path asks IsLink; and
// RemoveEmptyDir never takes more than an empty folder.
func TestIsLink_AndAnEmptyFolderOnly(t *testing.T) {
	d := sftpDriver(t, newFakeSFTP(t).addr(), nil)
	ctx := context.Background()
	require.NoError(t, d.Write(ctx, "/live/a.txt", strings.NewReader("a"), 1))
	require.NoError(t, d.Mkdir(ctx, "/empty"))
	require.NoError(t, d.run(ctx, changeWork, func(cl *sftp.Client) error { return cl.Symlink(d.join("/live"), d.join("/link")) }))

	for p, want := range map[string]bool{"/link": true, "/live": false, "/live/a.txt": false} {
		got, err := storage.IsLink(ctx, d, p)
		require.NoError(t, err, p)
		assert.Equal(t, want, got, p)
	}
	_, err := storage.IsLink(ctx, d, "/nothing")
	assert.ErrorIs(t, err, storage.ErrNotFound)

	require.Error(t, storage.RemoveEmptyDir(ctx, d, "/live"))
	_, err = d.Stat(ctx, "/live/a.txt")
	require.NoError(t, err, "a folder with a file in it was removed")
	require.NoError(t, storage.RemoveEmptyDir(ctx, d, "/empty"))
	_, err = d.Stat(ctx, "/empty")
	assert.ErrorIs(t, err, storage.ErrNotFound)
}
