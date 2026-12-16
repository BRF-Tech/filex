package search

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/search/extract"
	"github.com/brf-tech/filex/backend/internal/search/extract/contain"
	"github.com/brf-tech/filex/backend/internal/search/extract/extracttest"
)

// Stand in for Tesseract only on hosts without it: this test binary, started
// as `<image>.pgm stdout`, checks that Poppler wrote a real grayscale raster
// of the embedded scan and answers what the page says. The role travels in
// the arguments because a tool gets a trimmed environment (contain.Tool).
func TestMain(m *testing.M) {
	if len(os.Args) >= 3 && strings.HasSuffix(os.Args[1], ".pgm") && os.Args[2] == "stdout" {
		data, err := os.ReadFile(os.Args[1])
		if err != nil || !bytes.HasPrefix(data, []byte("P5")) || len(data) < 100000 || !bytes.Contains(data, bytes.Repeat([]byte{0}, 8)) {
			os.Exit(1)
		}
		fmt.Print("ORCHARD")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// ocrRun runs the OCR tools the way the content job does: contained, at an
// extraction ceiling.
func ocrRun(ctx context.Context, stdout io.Writer, bin string, args ...string) error {
	return contain.Tool(ctx, 512<<20, stdout, bin, args...)
}

func TestScannedPDFSearch(t *testing.T) {
	ctx := context.Background()
	source := filepath.Join("testdata", "orchard.pdf")
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	var mask uint32
	layer, err := contain.PDF(ctx, bytes.NewReader(data), 256<<20, &mask)
	if err != nil || mask != 1 || layer != "" {
		t.Fatalf("scan layer %q, pages %b: %v", layer, mask, err)
	}
	text, err := contain.PDF(ctx, bytes.NewReader(extracttest.MinimalPDF("Hello")), 256<<20, &mask)
	if err != nil || mask != 0 || text != "Hello" {
		t.Fatalf("normal layer %q, pages %b: %v", text, mask, err)
	}
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		t.Skip("no poppler")
	}
	if extract.TesseractBin() == "" {
		t.Log("using raster-checking stand-in for tesseract")
		bin, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("FILEX_TESSERACT_BIN", bin)
	}
	abs, err := filepath.Abs(source)
	if err != nil {
		t.Fatal(err)
	}
	got, err := extract.OCRPages(ctx, ocrRun, abs, 1|1<<30, layer)
	if err != nil {
		t.Fatal(err)
	}
	idx := newTestIndex(t)
	node := fileNode(20, "scan.pdf", "/scan.pdf", "scan")
	if err := idx.IndexNodeContent(ctx, node, got); err != nil {
		t.Fatal(err)
	}
	hits, err := idx.SearchScoped(ctx, "orchard", 10, ScopeContent)
	if err != nil || len(hits) != 1 {
		t.Fatalf("recognized %q, hits %v: %v", got, hits, err)
	}
}

// A page Poppler cannot render (past the document's end) is an error, and the
// text layer the caller already had is handed back whole.
func TestScannedPDF_AFailedToolKeepsTheTextLayer(t *testing.T) {
	stub := func(context.Context, io.Writer, string, ...string) error { return fmt.Errorf("render failed") }
	t.Setenv("FILEX_TESSERACT_BIN", os.Args[0])
	got, err := extract.OCRPages(context.Background(), stub, "/nonexistent.pdf", 1, "the text layer")
	if err == nil || got != "the text layer" {
		t.Fatalf("(%q, %v), want the text layer back with the error", got, err)
	}
}

// Tesseract is only ever handed the raster pdftoppm wrote: a "page" that is
// not a binary PGM (a list of image paths, say) stops the run.
func TestScannedPDF_TesseractGetsOnlyARaster(t *testing.T) {
	var ran []string
	stub := func(_ context.Context, _ io.Writer, bin string, args ...string) error {
		ran = append(ran, filepath.Base(bin))
		if bin == "pdftoppm" {
			return os.WriteFile(args[len(args)-1]+".pgm", []byte("/etc/passwd\n"), 0o600)
		}
		return nil
	}
	t.Setenv("FILEX_TESSERACT_BIN", os.Args[0])
	_, err := extract.OCRPages(context.Background(), stub, "/scan.pdf", 1, "")
	if err == nil || len(ran) != 1 {
		t.Fatalf("ran %v, err %v: want pdftoppm only, and an error", ran, err)
	}
}
