package thumb

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// readSpy counts the bytes read through it.
type readSpy struct {
	storage.Driver
	n *int
}

func (s readSpy) Read(ctx context.Context, p string) (io.ReadCloser, error) {
	rc, err := s.Driver.Read(ctx, p)
	if err != nil {
		return nil, err
	}
	return struct {
		io.Reader
		io.Closer
	}{io.TeeReader(rc, countWriter{s.n}), rc}, nil
}

type countWriter struct{ n *int }

func (c countWriter) Write(p []byte) (int, error) { *c.n += len(p); return len(p), nil }

func TestPictureIsJudgedByItsHeader(t *testing.T) {
	pic := image.NewPaletted(image.Rect(0, 0, 40, 30), color.Palette{color.Black, color.White})
	var asPNG, asJPEG, asGIF bytes.Buffer
	require.NoError(t, png.Encode(&asPNG, image.NewRGBA(pic.Rect)))
	require.NoError(t, jpeg.Encode(&asJPEG, pic, nil))
	require.NoError(t, gif.Encode(&asGIF, pic, nil))
	const over = imageReadMax + 1

	for name, c := range map[string]struct {
		body []byte
		size int64  // what the catalogue says; 0: the file's own
		says string // "" when it is drawn
	}{
		"an unknown format":    {[]byte("8BPS\x00\x01"), 0, "unknown format"},
		"a giant's header":     {pngClaiming(16385, 16384), 0, "16385x16384"},
		"a PNG over the limit": {asPNG.Bytes(), over, "over 50 MB"},
		"a large motion photo": {asJPEG.Bytes(), over, ""},
		"a large GIF":          {asGIF.Bytes(), over, ""},
		"a PNG":                {asPNG.Bytes(), 0, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var read int
			f := newArchiveFixture(t, func(d storage.Driver) storage.Driver { return readSpy{d, &read} })
			n := f.put("picture", append(bytes.Clone(c.body), make([]byte, 1<<20)...))
			if c.size != 0 {
				n.Size = c.size
			}
			err := f.p.generateImage(context.Background(), n, f.p.storages[f.st.ID])
			if c.says == "" {
				require.NoError(t, err)
				require.FileExists(t, f.p.CachePath(n.ID))
				return
			}
			require.ErrorContains(t, err, c.says)
			require.Less(t, read, 8<<10, "read on after the header")
		})
	}
}

func TestFitsMemory(t *testing.T) {
	for name, c := range map[string]struct {
		cfg   image.Config
		drawn bool
	}{
		"a phone's 200 megapixels": {image.Config{ColorModel: color.YCbCrModel, Width: 16384, Height: 12288}, true},
		"a square of 16384":        {image.Config{ColorModel: color.NRGBAModel, Width: 16384, Height: 16384}, true},
		"one column more":          {image.Config{ColorModel: color.NRGBAModel, Width: 16385, Height: 16384}, false},
		"the same at 16 bits":      {image.Config{ColorModel: color.NRGBA64Model, Width: 16384, Height: 16384}, false},
		"a grey scan":              {image.Config{ColorModel: color.GrayModel, Width: 30000, Height: 30000}, true},
		"a palette":                {image.Config{ColorModel: color.Palette{color.Black}, Width: 30000, Height: 30000}, true},
		"as large as PNG can say":  {image.Config{ColorModel: color.NRGBAModel, Width: 1<<31 - 1, Height: 1<<31 - 1}, false},
	} {
		require.Equal(t, c.drawn, fitsMemory(c.cfg), name)
	}
}
