package handlers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// A listing asks the storage about each folder above it once in a while, not
// every time; what writes asks every time.
func TestListing_AsksAboutTheFoldersAboveOnce(t *testing.T) {
	f := newMovedFixture(t)
	ctx := context.Background()
	drv := &countingDriver{Driver: f.drv}
	h := NewManager(f.store, func(int64) (storage.Driver, error) { return drv, nil })
	now := time.Now()
	h.noKeys.now = func() time.Time { return now }
	list := func(rel string) map[string]any {
		resp := map[string]any{}
		h.annotateE2e(ctx, f.st, rel, nil, nil, resp)
		return resp
	}

	require.Empty(t, list("a/b/c/d/e"))
	assert.Equal(t, 6, drv.asked, "five folders and the top")
	require.Empty(t, list("a/b/c/d/e"))
	require.Empty(t, list("a/b/c/d/e/f"))
	assert.Equal(t, 7, drv.asked, "only the folder not asked about yet")
	require.NoError(t, plaintextWriteErr(ctx, f.store, h.StorageResolver, f.st.ID, "a/b"))
	assert.Equal(t, 10, drv.asked, "a write asks for itself: a/b, a and the top")

	// Encrypted from outside filex: seen when the answer has aged, and by a
	// write at once.
	key := filepath.Join(f.root, "a", ".filex-e2e.json")
	require.NoError(t, os.MkdirAll(filepath.Join(f.root, "a", "b"), 0o755))
	require.NoError(t, os.WriteFile(key, []byte(`{"v":2}`), 0o600))
	assert.Error(t, plaintextWriteErr(ctx, f.store, h.StorageResolver, f.st.ID, "a/b"))
	now = now.Add(noKeyFor)
	assert.Contains(t, list("a/b"), "e2e_root")
	// A "yes" is not kept.
	require.NoError(t, os.Remove(key))
	assert.Empty(t, list("a/b"))
}

func TestKeyMemory_AnErrorIsAskedAgain_AndStoragesAreApart(t *testing.T) {
	var m keyMemory
	asked := 0
	fail := errors.New("away")
	ask := func(string) (bool, error) { asked++; return false, fail }
	_, err := m.remembering(1, ask)("a")
	require.ErrorIs(t, err, fail)
	fail = nil
	for _, id := range []int64{1, 1, 2} {
		there, err := m.remembering(id, ask)("a")
		require.NoError(t, err)
		assert.False(t, there)
	}
	assert.Equal(t, 3, asked, "after the error, and for the other storage")

	for i := range noKeyMost {
		_, _ = m.remembering(int64(i+10), ask)("a")
	}
	assert.LessOrEqual(t, len(m.none), noKeyMost)
}
