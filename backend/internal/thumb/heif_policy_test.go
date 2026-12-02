package thumb_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/enginebin"
	"github.com/brf-tech/filex/backend/internal/testutil/fakemagick"
	"github.com/brf-tech/filex/backend/internal/thumb"
)

// Task #387. Up to 0.62 a file the pipeline routed as a HEIF (by its name,
// when the content sniff could not name it) was handed to ImageMagick as it
// was, under the file's own extension, with the server's whole environment
// and no policy. ImageMagick picks SVG and PostScript by the content: a
// .heic that held an SVG was drawn through rsvg-convert (which reads images
// under the temporary folder), one that held PostScript through
// Ghostscript. Now the content must be a HEIF or AVIF, the copy is named by
// the routed type, and ImageMagick runs under filex's policy.

// mp4Head is an ISO file of another brand: a QuickTime/MP4 movie, not a
// picture.
var mp4Head = append([]byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 2, 0, 'i', 's', 'o', 'm', 'm', 'p', '4', '1'}, make([]byte, 64)...)

func TestHEIF_ContentThatIsNotAHEIFNeverReachesImageMagick(t *testing.T) {
	bin := fakemagick.Decoding(t)
	useMagick(t, bin)
	ctx := context.Background()
	store, pipe, st, root := localPipeline(t, thumb.Capabilities{Image: true, SVG: true, HEIF: true})
	require.True(t, enginebin.HEIC().Decodes, "the stand-in decodes the sample")
	probed := fakemagick.Runs(t, bin)

	for _, c := range []struct {
		name string
		body []byte
	}{
		{"IMG_0001.heic", []byte(`<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="8" height="8"><image xlink:href="/tmp/x.png" width="8" height="8"/></svg>`)},
		{"IMG_0002.HEIC", []byte("%!PS\nnewpath 0 0 moveto 10 10 lineto stroke showpage\n")},
		{"kapak.avif", []byte("push graphic-context\nviewbox 0 0 8 8\npop graphic-context\n")},
		{"foto.heif", []byte(`<?xml version="1.0"?><image><read filename="x.png"/></image>`)},
		{"IMG_0003.heic", []byte("just a line of text\n")},
		{"IMG_0004.heic", mp4Head},
	} {
		n := writeFileAs(t, store, st, root, c.name, sniffed(c.name, c.body), c.body)
		_ = pipe.GenerateThumb(ctx, n)
		row, err := store.GetThumbnail(ctx, n.ID)
		require.NoError(t, err, c.name)
		assert.Equal(t, "failed", row.State, c.name)
		assert.Contains(t, row.Error, "not a HEIF or AVIF picture", c.name)
		_, statErr := os.Stat(pipe.CachePath(n.ID))
		assert.True(t, os.IsNotExist(statErr), "%s: a picture was cached", c.name)
	}
	assert.Equal(t, probed, fakemagick.Runs(t, bin), "ImageMagick was started for content that is not a HEIF")
}

// The copy is named by the type the file was routed by, never by its own
// name (a catalogue type recorded from elsewhere can say image/heic for a
// file called evil.mvg), and ImageMagick runs with filex's policy and
// nothing of the server's environment.
func TestHEIF_ImageMagickGetsAHEIFNameThePolicyAndNoServerEnvironment(t *testing.T) {
	t.Setenv("FILEX_T387_CANARY", "server-only")
	bin := fakemagick.Custom(t, `env > "$d/env.txt"
pwd -P > "$d/cwd.txt"
cp "$MAGICK_CONFIGURE_PATH/policy.xml" "$d/policy-seen.xml" 2>/dev/null
cat "$d/picture.png"`)
	useMagick(t, bin)
	ctx := context.Background()
	store, pipe, st, root := localPipeline(t, thumb.Capabilities{Image: true, SVG: true, HEIF: true})

	n := writeFileAs(t, store, st, root, "evil.mvg", "image/heic", heicHead)
	require.NoError(t, pipe.GenerateThumb(ctx, n))
	row, err := store.GetThumbnail(ctx, n.ID)
	require.NoError(t, err)
	require.Equal(t, "ready", row.State, row.Error)

	args := fakemagick.Args(t, bin)
	require.NotEmpty(t, args)
	// By its bare name in the run's folder, ImageMagick's working directory
	// (second review: the policy's path rule allows a bare name everywhere).
	assert.Equal(t, "input.heic[0]", args[0], "ImageMagick was handed %q, not the .heic copy by its name", args[0])

	d := filepath.Dir(bin)
	env, err := os.ReadFile(filepath.Join(d, "env.txt"))
	require.NoError(t, err)
	assert.NotContains(t, string(env), "FILEX_T387_CANARY", "the server's environment reached ImageMagick")
	assert.Contains(t, string(env), "MAGICK_CONFIGURE_PATH=", "ImageMagick ran without filex's policy")
	seen, err := os.ReadFile(filepath.Join(d, "policy-seen.xml"))
	require.NoError(t, err, "no policy.xml in MAGICK_CONFIGURE_PATH")
	cwd, err := os.ReadFile(filepath.Join(d, "cwd.txt"))
	require.NoError(t, err)
	runDir := strings.TrimSpace(string(cwd))
	assert.True(t, bytes.Equal(seen, enginebin.MagickPolicy(runDir)), "the policy ImageMagick found is not magick_policy.xml for the folder it ran in")
	assert.Contains(t, string(env), "MAGICK_TEMPORARY_PATH="+filepath.Join(runDir, ".magick", "tmp")+"\n", "ImageMagick's temporary folder is not in its run folder")
}

func TestHEIF_IsHEIFContainer(t *testing.T) {
	// sized is an ftyp box whose size field says size, the major brand
	// first, then a version, the compatible brand last in the box, the
	// rest zero.
	sized := func(size int, major string, compat ...string) []byte {
		b := make([]byte, size+32)
		b[0], b[1], b[2], b[3] = byte(size>>24), byte(size>>16), byte(size>>8), byte(size)
		copy(b[4:], "ftyp")
		copy(b[8:], major)
		if len(compat) > 0 && size >= 20 {
			copy(b[size-4:], compat[0])
		}
		return b
	}
	ftyp := func(major string, compat ...string) []byte {
		b := []byte{0, 0, 0, byte(16 + 4*len(compat)), 'f', 't', 'y', 'p'}
		b = append(b, major...)
		b = append(b, 0, 0, 0, 0)
		for _, c := range compat {
			b = append(b, c...)
		}
		return append(b, make([]byte, 32)...)
	}
	for name, c := range map[string]struct {
		b    []byte
		want bool
	}{
		"apple heic":         {ftyp("heic", "mif1", "heic"), true},
		"mif1 major, heic":   {ftyp("mif1", "heic", "MiHE"), true},
		"avif":               {avifHead, true},
		"avif sequence":      {ftyp("avis", "avif", "msf1"), true},
		"phone heic fixture": {heicHead, true},
		"mp4":                {mp4Head, false},
		"quicktime":          {ftyp("qt  ", "qt  "), false},
		"svg":                {[]byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), false},
		"postscript":         {[]byte("%!PS-Adobe-3.0\n%%EOF\n"), false},
		"mvg":                {[]byte("push graphic-context\nviewbox 0 0 1 1\n"), false},
		"empty":              {nil, false},
		"short":              {[]byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p'}, false},
		"64-bit size":        {append([]byte{0, 0, 0, 1, 'f', 't', 'y', 'p', 'h', 'e', 'i', 'c'}, make([]byte, 32)...), false},
		"brand past the box": {append(ftyp("isom", "mp41")[:20], []byte("heic")...), false},
		// Second review: only a box of 16 to 256 bytes, whole within what
		// was read. 0.62's check read a box "to the end of the file" (size
		// 0) or longer than the head as far as the head went.
		"box to the file's end":        {append([]byte{0, 0, 0, 0, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0, 'h', 'e', 'i', 'c'}, make([]byte, 8)...), false},
		"box longer than 256":          {sized(257, "isom", "heic"), false},
		"box longer than the file":     {sized(64, "isom", "heic")[:40], false},
		"box of 256, brand at its end": {sized(256, "isom", "heic"), true},
		"box of 16, a heic major":      {sized(16, "heic"), true},
		"box of 15":                    {sized(15, "heic"), false},
	} {
		assert.Equal(t, c.want, thumb.IsHEIFContainer(c.b), name)
	}
}

// With the real ImageMagick and rsvg-convert (the full image): an SVG named
// .avif that points at a picture under the temporary folder. 0.62 drew the
// picture into the thumbnail; now ImageMagick is not started.
func TestHEIF_RealImageMagickDoesNotDrawAnSVGNamedAsAPhoto(t *testing.T) {
	if enginebin.Probe().Path(enginebin.ImageMagick) == "" {
		t.Skip("ImageMagick is not installed here")
	}
	if _, err := exec.LookPath("rsvg-convert"); err != nil {
		t.Skip("rsvg-convert is not installed here (0.62 drew such an SVG through it)")
	}
	ctx := context.Background()
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	var pic bytes.Buffer
	require.NoError(t, png.Encode(&pic, img))
	marker := filepath.Join(t.TempDir(), "marker.png")
	require.NoError(t, os.WriteFile(marker, pic.Bytes(), 0o600))

	store, pipe, st, root := localPipeline(t, thumb.Capabilities{Image: true, SVG: true, HEIF: true})
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="64" height="64"><image xlink:href="` +
		filepath.ToSlash(marker) + `" width="64" height="64"/></svg>`)
	n := writeFileAs(t, store, st, root, "kapak.avif", sniffed("kapak.avif", svg), svg)
	_ = pipe.GenerateThumb(ctx, n)
	row, err := store.GetThumbnail(ctx, n.ID)
	require.NoError(t, err)
	require.NotEqual(t, "ready", row.State, "an SVG named .avif was drawn, and it drew a picture from the temporary folder")
}
