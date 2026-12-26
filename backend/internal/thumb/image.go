package thumb

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	_ "image/gif" // register GIF decoder
	_ "image/png" // register PNG decoder
	"io"

	// Register additional image formats used by the SFC's example
	// fixtures + real-world S3 storage. Without these the pipeline
	// flags rows as state="failed" and the GridView falls back to
	// the file-type emoji forever.
	_ "golang.org/x/image/bmp"  // bmp
	_ "golang.org/x/image/tiff" // tiff (scan.tiff fixture)
	_ "golang.org/x/image/webp" // webp (photo.webp fixture)

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
)

const (
	thumbMaxWidth  = 320
	thumbMaxHeight = 320
	thumbQuality   = 80

	// imageReadMax is how much of a picture's file is read.
	imageReadMax = 50 << 20
	// imageMemoryMax is what a picture may take once decoded (fitsMemory): a
	// decoder allocates for every pixel the header claims before it learns
	// whether they are there. Not refitMaxPixels: that one is for page renders,
	// and phones take pictures of 200 megapixels (16384×12288), which are drawn.
	// This is a square of 16384 pixels at 4 bytes each.
	imageMemoryMax = 1 << 30
)

// generateImage creates a thumbnail JPEG using the standard library.
//
// It does NOT pull in disintegration/imaging (saves ~1MB of binary) — for
// sub-square downsampling we use a simple nearest-neighbour-ish step that's
// fine for 320px previews. Use libvips for production-quality scaling.
func (p *Pipeline) generateImage(ctx context.Context, node *model.Node, drv storage.Driver) error {
	buf, err := p.readImage(ctx, drv, node)
	if err != nil {
		return err
	}
	src, _, err := image.Decode(bytes.NewReader(buf))
	if err != nil {
		return fmt.Errorf("thumb: decode: %w", err)
	}
	return p.writeJPEG(node.ID, scaleDown(src, thumbMaxWidth, thumbMaxHeight), thumbQuality)
}

// readImage is node's file for image.Decode, closed again when it returns
// (readSource says why). What cannot be drawn is given up on its header, before
// the rest is read.
func (p *Pipeline) readImage(ctx context.Context, drv storage.Driver, node *model.Node) ([]byte, error) {
	rc, err := p.openSource(ctx, drv, node)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	in := io.LimitReader(rc, imageReadMax)
	var buf bytes.Buffer
	cfg, format, err := image.DecodeConfig(io.TeeReader(in, &buf))
	if err != nil {
		return nil, fmt.Errorf("thumb: decode: %w", err)
	}
	if !fitsMemory(cfg) {
		return nil, fmt.Errorf("thumb: a picture of %dx%d is too large to draw", cfg.Width, cfg.Height)
	}
	// ⚠ A GIF is drawn from its first frame, and a phone's motion photo is a
	// JPEG with its video behind it: neither needs the end of the file. The
	// others do.
	if node.Size > imageReadMax && format != "gif" && format != "jpeg" {
		return nil, fmt.Errorf("thumb: a %s file over %d MB is not drawn", format, imageReadMax>>20)
	}
	if _, err := buf.ReadFrom(in); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// fitsMemory reports whether a picture takes at most imageMemoryMax decoded.
func fitsMemory(cfg image.Config) bool {
	perPixel := int64(4)
	switch cfg.ColorModel.(type) {
	case color.Palette:
		perPixel = 1
	default:
		switch cfg.ColorModel {
		case color.GrayModel:
			perPixel = 1
		case color.Gray16Model:
			perPixel = 2
		case color.RGBA64Model, color.NRGBA64Model:
			perPixel = 8
		}
	}
	// Divided, not multiplied: a header can claim more than an int64 holds.
	return int64(cfg.Width)*int64(cfg.Height) <= imageMemoryMax/perPixel
}

// scaleDown is a stdlib-only nearest-neighbour resize keeping aspect ratio.
// For higher fidelity, swap in golang.org/x/image/draw with BiLinear.
func scaleDown(src image.Image, maxW, maxH int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= maxW && h <= maxH {
		return src
	}
	ratio := float64(w) / float64(h)
	tw, th := maxW, maxH
	if ratio > float64(maxW)/float64(maxH) {
		th = int(float64(maxW) / ratio)
	} else {
		tw = int(float64(maxH) * ratio)
	}
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	for y := 0; y < th; y++ {
		sy := y * h / th
		for x := 0; x < tw; x++ {
			sx := x * w / tw
			dst.Set(x, y, src.At(b.Min.X+sx, b.Min.Y+sy))
		}
	}
	return dst
}
