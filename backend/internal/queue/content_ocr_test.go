package queue_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/queue"
	"github.com/brf-tech/filex/backend/internal/search"
	"github.com/brf-tech/filex/backend/internal/search/extract"
	"github.com/brf-tech/filex/backend/internal/search/extract/extracttest"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// stubOCR stands in for Poppler and Tesseract: pdftoppm writes a one-pixel
// raster (after waiting for gate, when there is one), tesseract reads
// "ORCHARD".
type stubOCR struct {
	entered chan struct{} // told when pdftoppm starts
	gate    chan struct{} // nil: no wait
}

func (s *stubOCR) run(uint64) extract.ToolRunner {
	return func(ctx context.Context, stdout io.Writer, bin string, args ...string) error {
		if bin == "pdftoppm" {
			if s.entered != nil {
				s.entered <- struct{}{}
			}
			if s.gate != nil {
				select {
				case <-s.gate:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return os.WriteFile(args[len(args)-1]+".pgm", []byte("P5\n1 1\n255\n\x00"), 0o600)
		}
		_, err := io.WriteString(stdout, "ORCHARD")
		return err
	}
}

func pdfNode(t *testing.T, id int64, name string, data []byte) *model.Node {
	t.Helper()
	return &model.Node{
		ID: id, StorageID: 1, Name: name, Path: "/" + name, Mime: "application/pdf",
		Type: model.NodeTypeFile, Size: int64(len(data)), Etag: "etag-" + name,
	}
}

func scanBytes(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "search", "testdata", "orchard.pdf"))
	require.NoError(t, err)
	return data
}

func pendingTypes(t *testing.T, q queue.Driver) []string {
	t.Helper()
	ops, _, err := q.List(context.Background(), queue.StatusPending, 50, 0)
	require.NoError(t, err)
	var out []string
	for _, op := range ops {
		out = append(out, op.Type)
	}
	return out
}

// Task #221's criterion: recognition is a job of its own and does not hold up
// ordinary extraction. With a single extraction slot, a text file is indexed
// while a scanned PDF's recognition is still waiting on its tool.
func TestContentOCR_ARecognitionInProgressHoldsUpNoOtherFile(t *testing.T) {
	ctx := context.Background()
	t.Setenv("FILEX_TESSERACT_BIN", os.Args[0])
	idx := newContentTestIndex(t)
	scan := pdfNode(t, 1, "scan.pdf", scanBytes(t))
	notes := textNode(2, "notes.txt", "/notes.txt", 40)
	for _, n := range []*model.Node{scan, notes} {
		require.NoError(t, idx.IndexNode(ctx, n))
	}
	drv := &fakeStorage{files: map[string][]byte{
		"/scan.pdf":  scanBytes(t),
		"/notes.txt": []byte("kapasite planı ve bütçe"),
	}}
	q := setupSQLite(t)
	ci := queue.NewContentIndexer(fakeNodes{1: scan, 2: notes},
		func(int64) (storage.Driver, error) { return drv, nil }, idx, 0)
	ci.LimitExtraction(1)
	ci.AttachOCR(q)
	stub := &stubOCR{entered: make(chan struct{}, 1), gate: make(chan struct{})}
	ci.SetOCRTools(func() bool { return true }, stub.run)

	// The content job reads the (empty) text layer and hands the scan over.
	start := time.Now()
	require.NoError(t, ci.Handle(ctx, queue.Op{Type: queue.TypeContentIndex, Payload: map[string]any{"node_id": scan.ID}}))
	require.Less(t, time.Since(start), 30*time.Second)
	require.Equal(t, []string{queue.TypeContentOCR}, pendingTypes(t, q))
	op, err := q.Dequeue(ctx, []string{queue.TypeContentOCR})
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() { done <- ci.HandleOCR(ctx, op) }()
	select {
	case <-stub.entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the OCR job never reached its tool")
	}

	// Recognition is waiting; the one extraction slot is free.
	jobCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	require.NoError(t, ci.Handle(jobCtx, queue.Op{Type: queue.TypeContentIndex, Payload: map[string]any{"node_id": notes.ID}}))
	require.Len(t, idx.SafeSearchScoped(ctx, "kapasite", 10, search.ScopeContent), 1)
	require.Empty(t, idx.SafeSearchScoped(ctx, "orchard", 10, search.ScopeContent))

	close(stub.gate)
	require.NoError(t, <-done)
	hits := idx.SafeSearchScoped(ctx, "orchard", 10, search.ScopeContent)
	require.Len(t, hits, 1)
	require.Equal(t, scan.ID, hits[0].NodeID)
}

// The ordinary source limit (search.content_max_mb) still bounds text-layer
// extraction with OCR on: a PDF over it is read only if it is a scan, and the
// text layer of one that is not stays out of the index.
func TestContentOCR_OverTheLimitOnlyAScanIsRead(t *testing.T) {
	ctx := context.Background()
	t.Setenv("FILEX_TESSERACT_BIN", os.Args[0])
	idx := newContentTestIndex(t)
	textPDF := extracttest.MinimalPDF("confidential quarterly figures")
	big := pdfNode(t, 1, "report.pdf", textPDF)
	scan := pdfNode(t, 2, "scan.pdf", scanBytes(t))
	for _, n := range []*model.Node{big, scan} {
		require.NoError(t, idx.IndexNode(ctx, n))
	}
	drv := &fakeStorage{files: map[string][]byte{"/report.pdf": textPDF, "/scan.pdf": scanBytes(t)}}
	nodes := fakeNodes{1: big, 2: scan}
	resolve := func(int64) (storage.Driver, error) { return drv, nil }
	limit := func() int64 { return 64 }
	stub := &stubOCR{}

	// Without OCR the limit is the whole rule.
	plain := queue.NewContentIndexer(nodes, resolve, idx, 0)
	plain.AttachSettings(limit, nil)
	require.False(t, plain.Eligible(big))

	q := setupSQLite(t)
	ci := queue.NewContentIndexer(nodes, resolve, idx, 0)
	ci.AttachSettings(limit, nil)
	ci.AttachOCR(q)
	ci.SetOCRTools(func() bool { return true }, stub.run)
	require.True(t, ci.Eligible(big), "a PDF over the limit may be a scan")

	for _, n := range []*model.Node{big, scan} {
		require.NoError(t, ci.Handle(ctx, queue.Op{Type: queue.TypeContentIndex, Payload: map[string]any{"node_id": n.ID}}))
	}
	require.Empty(t, idx.SafeSearchScoped(ctx, "quarterly", 10, search.ScopeContent),
		"the content job read a text layer over the limit")
	require.Equal(t, []string{queue.TypeContentOCR, queue.TypeContentOCR}, pendingTypes(t, q))
	for range 2 {
		op, err := q.Dequeue(ctx, []string{queue.TypeContentOCR})
		require.NoError(t, err)
		require.NoError(t, ci.HandleOCR(ctx, op))
	}
	require.Empty(t, idx.SafeSearchScoped(ctx, "quarterly", 10, search.ScopeContent),
		"the OCR job indexed the text layer of a PDF over the limit")
	hits := idx.SafeSearchScoped(ctx, "orchard", 10, search.ScopeContent)
	require.Len(t, hits, 1)
	require.Equal(t, scan.ID, hits[0].NodeID)
}

// Within the limit a PDF with a text layer on every page is read once, by the
// content job, and nothing is handed to OCR.
func TestContentOCR_ATextPDFIsNotHandedOver(t *testing.T) {
	ctx := context.Background()
	idx := newContentTestIndex(t)
	data := extracttest.MinimalPDF("orchestra rehearsal notes")
	n := pdfNode(t, 3, "notes.pdf", data)
	require.NoError(t, idx.IndexNode(ctx, n))
	drv := &fakeStorage{files: map[string][]byte{"/notes.pdf": data}}
	q := setupSQLite(t)
	ci := queue.NewContentIndexer(fakeNodes{3: n}, func(int64) (storage.Driver, error) { return drv, nil }, idx, 0)
	ci.AttachOCR(q)
	ci.SetOCRTools(func() bool { return true }, (&stubOCR{}).run)

	require.NoError(t, ci.Handle(ctx, queue.Op{Type: queue.TypeContentIndex, Payload: map[string]any{"node_id": n.ID}}))
	require.Len(t, idx.SafeSearchScoped(ctx, "rehearsal", 10, search.ScopeContent), 1)
	require.Empty(t, pendingTypes(t, q))
}
