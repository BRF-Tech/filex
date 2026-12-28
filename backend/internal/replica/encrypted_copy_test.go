package replica

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/e2edecrypt/enccopy"
)

// The replica of an encrypted folder opens, both what the first copy brings
// and what is written while the link is on (#641).
func TestEncryptedFolderOnTheReplicaOpens(t *testing.T) {
	ctx := context.Background()
	store := openStore(t)
	l := newLinked(t, store)
	enccopy.Seed(t, filepath.Join(l.primaryDir, "Kasa"))
	q := newMemQueue()
	link := l.wrapper(t)
	svc := New(store, staticWrappers{l.st.ID: link}, q, nil)
	_, err := svc.StartInitialCopy(ctx, l.st.ID, l.target.ID, false)
	require.NoError(t, err)
	drain(t, svc, q)
	enccopy.Opens(t, filepath.Join(l.targetDir, "Kasa"))

	later := filepath.Join(t.TempDir(), "Later")
	enccopy.Seed(t, later)
	require.NoError(t, filepath.WalkDir(later, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(later, p)
		return link.Driver.Write(ctx, "Later/"+filepath.ToSlash(rel), bytes.NewReader(b), int64(len(b)))
	}))
	link.Driver.Stop()
	enccopy.Opens(t, filepath.Join(l.targetDir, "Later"))
}
