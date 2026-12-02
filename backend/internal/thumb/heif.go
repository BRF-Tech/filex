package thumb

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/brf-tech/filex/backend/internal/enginebin"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// heifTimeout bounds one ImageMagick run. A 48 MP phone photo decodes in
// well under a second; this is a ceiling for a hostile or damaged file.
const heifTimeout = 60 * time.Second

// generateHEIF draws a HEIC, HEIF or AVIF picture, which Go cannot decode,
// through ImageMagick (libheif underneath: it composes a phone's tiled
// photos and honours their rotation). ImageMagick scales it to the thumbnail
// box and hands back a PNG, and the PNG goes through the same writeJPEG as
// every picture, so an AVIF with transparency gets the same backdrop.
//
// The pipeline only calls it when the install has ImageMagick
// (Capabilities.HEIF); without it the file is skipped as "no_tool:heif". A
// HEIC (HEVC inside) is also skipped, as "no_tool:heic_codec", when that
// ImageMagick cannot decode the HEIC sample enginebin.HEIC draws through the
// very same arguments (libheif without its HEVC decoder plugin).
//
// ⚠⚠ ImageMagick is handed a HEIF and nothing else (task #387). It picks some
// formats by the CONTENT, whatever the name says: up to 0.62 a .heic upload
// that held an SVG was drawn through rsvg-convert (which reads images under
// the temporary folder), one that held PostScript went to Ghostscript. Three
// locks, each enough for what it covers:
//   - the content must open with an ISO "ftyp" box of a HEIF or AVIF brand
//     (isHEIFContainer), or ImageMagick is not started;
//   - the copy is named by the type the pipeline routed the file by
//     (heifInputName), never by the file's own name, so an extension cannot
//     pick a coder;
//   - ImageMagick runs under filex's policy and a minimal environment
//     (enginebin.MagickEnv), the one every ImageMagick run carries.
func (p *Pipeline) generateHEIF(ctx context.Context, node *model.Node, drv storage.Driver, mime string) error {
	bin := enginebin.Probe().Path(enginebin.ImageMagick)
	if bin == "" {
		return errors.New("thumb: heif: ImageMagick is not installed")
	}
	dir, err := os.MkdirTemp("", "filex-heif-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	name := heifInputName(mime)
	src := filepath.Join(dir, name)
	if err := p.copySource(ctx, drv, node, src); err != nil {
		return err
	}
	if err := checkHEIFContainer(src); err != nil {
		return err
	}
	runDir, env, err := enginebin.MagickEnv(dir)
	if err != nil {
		return fmt.Errorf("thumb: heif: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, heifTimeout)
	defer cancel()
	// The primary image, upright, into the thumbnail box: the arguments the
	// HEIC probe runs as well (enginebin.MagickThumbArgs).
	cmd := exec.CommandContext(ctx, bin, enginebin.MagickThumbArgs(name, thumbMaxWidth, thumbMaxHeight)...)
	cmd.Dir = runDir
	cmd.Env = env
	cmd.WaitDelay = time.Second
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("thumb: heif: %w (%s)", err, bytes.TrimSpace(stderr.Bytes()))
	}
	img, _, err := image.Decode(&out)
	if err != nil {
		return fmt.Errorf("thumb: heif: decode ImageMagick's output: %w", err)
	}
	return p.writeJPEG(node.ID, img, thumbQuality)
}

// heifInputName is the name ImageMagick gets the copy under: by the type the
// pipeline routed the file by (isHEIF), not by the file's own name.
func heifInputName(mime string) string {
	switch mime {
	case "image/avif":
		return "input.avif"
	case "image/heif", "image/heif-sequence":
		return "input.heif"
	}
	return "input.heic"
}

// heifHeadBytes is how much of the file isHEIFContainer reads, and the
// largest ftyp box it takes: the ftyp box of a phone photo is 24 to 40 bytes.
const heifHeadBytes = 256

// heifBrands are the ISO base media brands of a HEIF or AVIF picture
// (ISO/IEC 23008-12, MIAF, AV1-AVIF): HEVC stills and sequences, the
// structural mif1/mif2/msf1 and miaf, AVIF still, sequence and intra.
var heifBrands = map[string]bool{
	"heic": true, "heix": true, "heim": true, "heis": true,
	"hevc": true, "hevx": true, "hevm": true, "hevs": true,
	"mif1": true, "mif2": true, "msf1": true, "miaf": true,
	"avif": true, "avis": true, "avio": true,
}

// errNotHEIF: the file the pipeline routed as a HEIF is not one.
var errNotHEIF = errors.New("thumb: heif: the content is not a HEIF or AVIF picture (no ISO ftyp box with a HEIF brand); ImageMagick was not started")

// checkHEIFContainer reads the head of path and refuses a file that is not a
// HEIF or AVIF picture.
func checkHEIFContainer(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	head := make([]byte, heifHeadBytes)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return err
	}
	if !isHEIFContainer(head[:n]) {
		return errNotHEIF
	}
	return nil
}

// isHEIFContainer: b (a file's first bytes) opens with an ISO base media
// "ftyp" box whose major brand, or one of whose compatible brands, is a HEIF
// or AVIF one. An SVG, a PostScript program, an MVG script or text never
// does.
//
// The box is whole within what was read and 16 to heifHeadBytes (256) bytes
// long: a major brand, a version and compatible brands. 0 (a box that runs to
// the end of the file), 1 (a 64-bit size), anything under 16 or over 256, and
// a box longer than the file are no picture's ftyp box (second review of
// #387: only the brands that were really read, in a box of a sane size).
func isHEIFContainer(b []byte) bool {
	if len(b) < 16 || string(b[4:8]) != "ftyp" {
		return false
	}
	size := int(binary.BigEndian.Uint32(b[0:4]))
	if size < 16 || size > heifHeadBytes || size > len(b) {
		return false
	}
	if heifBrands[string(b[8:12])] {
		return true
	}
	for i := 16; i+4 <= size; i += 4 {
		if heifBrands[string(b[i:i+4])] {
			return true
		}
	}
	return false
}

// copySource copies node's bytes to path, through openSource (so an
// end-to-end encrypted file is refused before a tool sees it).
func (p *Pipeline) copySource(ctx context.Context, drv storage.Driver, node *model.Node, path string) error {
	rc, err := p.openSource(ctx, drv, node)
	if err != nil {
		return err
	}
	defer rc.Close()
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, rc); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
