package extract

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Scanned PDFs (task #221). The pages of a PDF that carry no text layer are
// rendered one at a time with Poppler's pdftoppm and read with Tesseract.
//
// ⚠ This package only says WHAT to run. How a tool runs - in a process with
// the extraction memory ceiling, first in line for the kernel's OOM killer -
// is the caller's ToolRunner (contain.Tool): a tool that opens an untrusted
// PDF must never be a plain child of the server.

// PDFOCRPages is how many leading pages are looked at for missing text.
const PDFOCRPages = 30

// PDFOCRMaxBytes is the largest PDF whose pages are recognised. It bounds the
// OCR path only: the text layer of a PDF is read within the ordinary source
// limit (search.content_max_mb), never within this one.
const PDFOCRMaxBytes = 50 << 20

// PDFOCRTimeout bounds the recognition of one document, every page together.
const PDFOCRTimeout = 2 * time.Minute

// pageScale is the longest side, in pixels, a page is rendered at.
const pageScale = "2400"

// PDFOCRAvailable reports whether both tools are installed.
func PDFOCRAvailable() bool {
	_, err := exec.LookPath("pdftoppm")
	return err == nil && TesseractBin() != ""
}

// IsPDF reports whether ex is the PDF extractor.
func IsPDF(ex Extractor) bool { _, ok := ex.(pdfExtractor); return ok }

// ToolRunner runs one external program over a file filex prepared and writes
// what the program prints to stdout. An error means the program did not
// finish well (it failed, it was stopped, ctx ended).
type ToolRunner func(ctx context.Context, stdout io.Writer, bin string, args ...string) error

// OCRPages recognises the pages mask marks (bit i-1 set: page i, among the
// first PDFOCRPages, has no text layer) of the PDF at source, and appends
// their text to text. One page is rendered at a time and removed once read.
//
// The text it was given is never lost: on a failed or stopped tool it returns
// what it has so far together with the error.
func OCRPages(ctx context.Context, run ToolRunner, source string, mask uint32, text string) (string, error) {
	if mask == 0 || int64(len(text)) >= DefaultLimit {
		return text, nil
	}
	tesseract := TesseractBin()
	if tesseract == "" {
		return text, errors.New("extract: tesseract not available")
	}
	ctx, cancel := context.WithTimeout(ctx, PDFOCRTimeout)
	defer cancel()
	dir, err := os.MkdirTemp("", "filex-pages-*")
	if err != nil {
		return text, err
	}
	defer os.RemoveAll(dir)
	prefix := filepath.Join(dir, "page")
	image := prefix + ".pgm"
	for i := 1; i <= PDFOCRPages && int64(len(text)) < DefaultLimit; i++ {
		if mask&(1<<(i-1)) == 0 {
			continue
		}
		page := strconv.Itoa(i)
		// source is filex's own staged copy (an absolute path), so it can
		// never be read as an option.
		if err := run(ctx, io.Discard, "pdftoppm", "-f", page, "-l", page, "-scale-to", pageScale, "-singlefile", "-gray", source, prefix); err != nil {
			return text, fmt.Errorf("pdftoppm page %d: %w", i, err)
		}
		// Tesseract is handed nothing but the grayscale raster pdftoppm wrote:
		// a file it does not take for an image it reads as a list of image
		// paths, and those it would open.
		if !isPGM(image) {
			return text, fmt.Errorf("pdftoppm page %d: no grayscale raster", i)
		}
		layer, err := recognize(ctx, run, tesseract, image)
		_ = os.Remove(image)
		if err != nil {
			return text, fmt.Errorf("tesseract page %d: %w", i, err)
		}
		if layer = strings.TrimSpace(sanitize(layer)); layer == "" {
			continue
		}
		if text != "" {
			text += "\n"
		}
		text = clamp(text+layer, DefaultLimit)
	}
	return text, nil
}

// isPGM reports whether the file at p starts like a binary PGM ("P5").
func isPGM(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 2)
	if _, err := io.ReadFull(f, head); err != nil {
		return false
	}
	return bytes.Equal(head, []byte("P5"))
}
