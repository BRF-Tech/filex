package s3

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An empty folder is its marker keys, and nothing but those is deleted.
func TestRemoveEmptyDir_TakesTheMarkersOnly(t *testing.T) {
	d, fs := folderStub(t, "full/a.txt", "full/"+emptyMarker, "empty/"+emptyMarker, "empty/", "empty2/b.txt")
	require.Error(t, d.RemoveEmptyDir(context.Background(), "full"))
	require.NoError(t, d.RemoveEmptyDir(context.Background(), "empty"))
	assert.Equal(t, map[string]bool{"full/a.txt": true, "full/" + emptyMarker: true, "empty2/b.txt": true}, fs.keys)
}
