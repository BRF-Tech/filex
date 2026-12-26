package thumb

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// closeSpy says when a file read through it is closed.
type closeSpy struct {
	storage.Driver
	closed func()
}

func (c closeSpy) Read(ctx context.Context, p string) (io.ReadCloser, error) {
	rc, err := c.Driver.Read(ctx, p)
	if err != nil {
		return nil, err
	}
	return struct {
		io.Reader
		io.Closer
	}{rc, closerFunc(func() error { c.closed(); return rc.Close() })}, nil
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

// The source is closed before its thumbnail is drawn: while it is open, nobody
// can rename it on Windows.
func TestSourceIsClosedBeforeDrawing(t *testing.T) {
	var pic bytes.Buffer
	require.NoError(t, png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 40, 30))))
	for name, c := range map[string]struct {
		mime string
		body []byte
	}{
		"notes.txt": {"text/plain; charset=utf-8", []byte("first line\n")},
		"plan.md":   {"text/markdown", []byte("# Plan\n")},
		"photo.png": {"image/png", pic.Bytes()},
	} {
		t.Run(name, func(t *testing.T) {
			var thumb string
			closes, drawn := 0, false
			f := newArchiveFixture(t, func(d storage.Driver) storage.Driver {
				return closeSpy{Driver: d, closed: func() {
					closes++
					if _, err := os.Stat(thumb); err == nil {
						drawn = true
					}
				}}
			})
			n := f.put(name, c.body)
			n.Mime = c.mime
			thumb = f.p.CachePath(n.ID)
			require.NoError(t, f.p.GenerateThumb(context.Background(), n))
			require.FileExists(t, thumb)
			require.Positive(t, closes, "the source was not read through the driver")
			require.False(t, drawn, "the thumbnail was there before the source was closed")
		})
	}
}
