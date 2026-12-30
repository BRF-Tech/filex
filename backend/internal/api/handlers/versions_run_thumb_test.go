package handlers_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/thumb"
)

type drawnThumbs chan int64

func (d drawnThumbs) GenerateThumb(_ context.Context, n *model.Node) error { d <- n.ID; return nil }

// A restored version is drawn at once. One of a rewind's thousands is not:
// its old picture no longer matches the content, so the listing that shows it
// has it drawn.
func TestVersions_ARunsThumbnailsWaitForTheirListing(t *testing.T) {
	_, store := testutil.NewTestDB(t)
	ctx := context.Background()
	st, err := store.CreateStorage(ctx, &model.Storage{Name: "s", Driver: "local", MountPath: "/s", Enabled: true})
	require.NoError(t, err)
	n, err := store.CreateNode(ctx, &model.Node{StorageID: st.ID, Name: "a.txt", Path: "/a.txt", PathHash: pathkey.Hash(st.ID, "a.txt"), Type: model.NodeTypeFile, Size: 3, Etag: "one"})
	require.NoError(t, err)
	now := time.Now()
	require.NoError(t, store.UpsertThumbnail(ctx, &model.Thumbnail{NodeID: n.ID, State: "ready", SourceSig: thumb.SourceSig(n), AttemptedAt: &now, GeneratedAt: &now}))
	drawn := make(drawnThumbs, 4)
	h := &handlers.Versions{Store: store, Thumbs: drawn}

	require.NoError(t, store.UpdateNodeMeta(ctx, n.ID, 5, "text/plain", "two", now))
	h.RestoredByRun(ctx, n.ID, 3, 1)
	h.Restored(ctx, n.ID, 3, 1)
	select {
	case <-drawn:
	case <-time.After(5 * time.Second):
		t.Fatal("a restore draws nothing")
	}
	select {
	case <-drawn:
		t.Fatal("the run's was drawn too")
	case <-time.After(200 * time.Millisecond):
	}

	fresh, err := store.GetNode(ctx, n.ID)
	require.NoError(t, err)
	row, err := store.GetThumbnail(ctx, n.ID)
	require.NoError(t, err)
	require.NotEqual(t, thumb.SourceSig(fresh), row.SourceSig, "a listing tells that the picture is an old one")
}
