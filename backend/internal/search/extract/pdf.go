package extract

import (
	"bytes"
	"context"
	"io"
	"strings"

	pdflib "github.com/ledongthuc/pdf"
)

func init() { Register(pdfExtractor{}) }

// The text layer is always read first, within the isolated parser.
type pdfExtractor struct{}

func (pdfExtractor) Supports(mime, ext string) bool {
	return ext == "pdf" || mime == "application/pdf" || mime == "application/x-pdf"
}

// Isolated: the reader runs in a process of its own (GitHub #123). Some
// small PDFs send GetPlainText into memory without end, and nothing in this
// function can stop it: the source cap does not bound what the parser builds,
// the text cap applies after it returns, and recover cannot catch the kernel.
func (pdfExtractor) Isolated() bool { return true }

func (pdfExtractor) Extract(_ context.Context, r io.Reader, limit int64) (string, error) {
	return PDFText(r, limit, nil)
}

// PDFText additionally reports pages without a text layer when OCR was requested.
// A bit mask is sent separately from the text so document bytes cannot forge it.
func PDFText(r io.Reader, limit int64, blank *uint32) (text string, err error) {
	if limit <= 0 {
		limit = DefaultLimit
	}
	// The pdf reader needs io.ReaderAt + size, so buffer the source. The
	// caller caps source size (search.content_max_mb); what the parse takes
	// beyond it is bounded by the process this runs in (Isolated).
	data, rerr := io.ReadAll(r)
	if rerr != nil {
		return "", rerr // transport failure — the queue may retry
	}
	// ledongthuc/pdf panics on some malformed inputs; recover to the
	// contract's "empty, no error".
	defer func() {
		if rec := recover(); rec != nil {
			text, err = "", nil
		}
	}()
	rd, perr := pdflib.NewReader(bytes.NewReader(data), int64(len(data)))
	if perr != nil {
		return "", nil
	}
	var out strings.Builder
	var mask uint32
	for i, pages := 1, rd.NumPage(); i <= pages && int64(out.Len()) < limit; i++ {
		page := rd.Page(i)
		if page.V.IsNull() {
			continue
		}
		layer, e := page.GetPlainText(nil)
		if e != nil {
			continue
		}
		layer = strings.TrimSpace(sanitize(layer))
		if layer == "" && i <= PDFOCRPages {
			mask |= 1 << (i - 1)
		}
		if layer != "" {
			if out.Len() != 0 {
				out.WriteByte('\n')
			}
			out.WriteString(layer)
		}
	}
	if blank != nil {
		*blank = mask
	}
	return clamp(out.String(), limit), nil
}
