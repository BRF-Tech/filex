package thumb_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/thumb"
)

// ⚠ Task #385: a video thumbnail that runs out of time waiting for a free
// ffmpeg slot is not the file's failure. Assess leaves a failed row alone
// until the file changes, so a busy wait recorded as failed would never be
// drawn; it is left pending and drawn again later.
func TestVideoThumb_ABusyWaitIsLeftPending(t *testing.T) {
	ctx := context.Background()
	store, pipe, st, root := localPipeline(t, thumb.Capabilities{Image: true, SVG: true, Video: true, Audio: true})
	body := []byte("a film the slot never let ffmpeg read")
	n := writeFileAs(t, store, st, root, "film.mp4", "video/mp4", body)

	var held []func()
	for range thumb.ThumbVideoSlots {
		release, err := thumb.AcquireVideoSlot(ctx)
		require.NoError(t, err)
		held = append(held, release)
	}
	defer func() {
		for _, r := range held {
			r()
		}
	}()

	wctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, pipe.GenerateThumb(wctx, n), thumb.ErrSkipped)
	row, err := store.GetThumbnail(ctx, n.ID)
	require.NoError(t, err)
	require.Equal(t, "pending", row.State, row.Error)
	require.Equal(t, thumb.Render, pipe.Assess(n, row, time.Now().Add(time.Hour)), "drawn again later")
}
