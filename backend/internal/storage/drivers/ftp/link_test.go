package ftp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// ⚠⚠ A server may list a link to a folder as `type=dir`: "it is a folder" must
// never read as "it is not a link" (what is below may be live files).
func TestIsLink_AFolderIsNoAnswer(t *testing.T) {
	ctx := context.Background()
	s := newFakeFTP(t)
	s.mlsd = "type=file;size=3;modify=20260101000000; a.txt\r\n" +
		"type=dir;modify=20260101000000; linked\r\n"
	d := ftpDriver(t, s.addr(), nil)
	objs, err := d.List(ctx, "/")
	require.NoError(t, err)
	require.Len(t, objs, 2, "the stand-in did not answer MLSD")
	link, err := d.IsLink(ctx, "linked")
	assert.ErrorIs(t, err, storage.ErrUnsupported)
	assert.False(t, link)
	link, err = d.IsLink(ctx, "a.txt")
	require.NoError(t, err)
	assert.False(t, link)
	_, err = d.IsLink(ctx, "none")
	assert.ErrorIs(t, err, storage.ErrNotFound)

	// A server that does say so is believed.
	s = newFakeFTP(t)
	s.list = "lrwxrwxrwx 1 u g 7 Jan 01 00:00 linked -> /live\r\n"
	link, err = ftpDriver(t, s.addr(), nil).IsLink(ctx, "linked")
	require.NoError(t, err)
	assert.True(t, link)
}
