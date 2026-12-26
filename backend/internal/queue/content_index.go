package queue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/dbsetting"
	"github.com/brf-tech/filex/backend/internal/e2e" /* wiring:e2 */
	"github.com/brf-tech/filex/backend/internal/filebody"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/search"
	"github.com/brf-tech/filex/backend/internal/search/extract"
	"github.com/brf-tech/filex/backend/internal/search/extract/contain"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// TypeContentIndex is the op type for async content extraction ("Bul",
// v0.2): read an eligible file from its storage driver, extract plain text
// (internal/search/extract) and land it in the Bleve `content` field.
const TypeContentIndex = "content_index"

// DefaultContentMaxBytes is the source-size ceiling for extraction when
// FILEX_SEARCH_CONTENT_MAX is unset (5 MiB — frozen v0.2 contract).
const DefaultContentMaxBytes int64 = 5 << 20

// The content_index job has a pool of its own (issue #115).
//
// A job returns only once its text is in the search index, and the index
// writes the texts that are waiting together, as one batch
// (search/content_batch.go). With the shared pool's four workers a batch could
// never hold more than four documents; ContentIndexWorkers jobs can wait for
// the same write. Reading and extracting the files is still limited to the
// shared pool's worker count (LimitExtraction), so the work done at once is
// what it was; only the waiting is wider. An idle pool polls every
// ContentIndexPoll, slower than the shared one, as sixteen workers polling
// every half second would be a steady load on the database for nothing.
const (
	ContentIndexWorkers = 16
	ContentIndexPoll    = 2 * time.Second
)

// TypeContentOCR is the op type that recognises the pages of a PDF that carry
// no text layer (task #221). It is a job of its own, in a pool of its own
// (ContentOCRWorkers), because recognition takes minutes where reading a text
// layer takes milliseconds: run inside content_index it held one of that
// pool's workers for every scanned PDF, and two hundred scans uploaded at once
// stopped the indexing of every other file behind them.
const TypeContentOCR = "content_ocr"

// ContentOCRWorkers is how many PDFs are recognised at once, per process.
const ContentOCRWorkers = 1

// NodeGetter is the slim store contract the content job needs.
type NodeGetter interface {
	GetNode(ctx context.Context, id int64) (*model.Node, error)
}

// ContentIndexer owns the content_index job: Enqueue is wired as the search
// index's content hook (fires on every metadata index whose content
// fingerprint drifted), Handle is registered on the worker pool.
//
// Everything here is best-effort by design — the write path never blocks on
// extraction, and extraction failures are logged + skipped rather than
// failing anything user-visible. Only transport-level failures (storage
// read, index write) return an error so the queue's retry budget applies.
type ContentIndexer struct {
	store    NodeGetter
	resolver func(int64) (storage.Driver, error)
	// body resolves where a node's bytes are: the driver, or filex's staging
	// area while a staged upload is still transferring. Nil-safe.
	body     *filebody.Resolver
	index    *search.Index
	maxBytes int64
	// maxBytesFn and onFn, when set, are asked on every eligibility check
	// instead of the fixed maxBytes and "always on": the Search page's
	// settings (search.content_max_mb, search.content, task #261) apply to
	// the next file without a restart. The antivirus job's AttachMaxBytes is
	// the same shape.
	maxBytesFn func() int64
	onFn       func() bool
	// slots bounds how many jobs read and extract at once (nil: no bound).
	slots chan struct{}
	// extractMemory is the memory ceiling of one extraction process, asked
	// per file (search.Index.ExtractMemory; nil: search.AutoExtractUnknown).
	extractMemory func() uint64
	// ocrQueue takes the content_ocr jobs (AttachOCR; nil: scanned pages are
	// not read). ocrTools and ocrRun are the tools' presence and how they
	// run, swapped by tests.
	ocrQueue Driver
	ocrTools func() bool
	ocrRun   func(ceiling uint64) extract.ToolRunner
	// textHook, when set, is told of every file whose text was written to the
	// index (AttachTextHook).
	textHook func(ctx context.Context, n *model.Node)
}

// NewContentIndexer wires the job. maxBytes <= 0 falls back to
// DefaultContentMaxBytes.
func NewContentIndexer(store NodeGetter, resolver func(int64) (storage.Driver, error), idx *search.Index, maxBytes int64) *ContentIndexer {
	if maxBytes <= 0 {
		maxBytes = DefaultContentMaxBytes
	}
	return &ContentIndexer{store: store, resolver: resolver, index: idx, maxBytes: maxBytes}
}

// AttachBody wires the byte-source resolver so a re-queued extraction of a file
// that is still being transferred reads the staged bytes.
func (c *ContentIndexer) AttachBody(b *filebody.Resolver) { c.body = b }

// AttachSettings makes the size cap and the on/off switch live: maxBytes and
// on are consulted per eligibility check (nil keeps the fixed cap from the
// constructor, and "on"). Off, nothing is enqueued and a job already queued
// does nothing when it comes up; the text already indexed stays.
func (c *ContentIndexer) AttachSettings(maxBytes func() int64, on func() bool) {
	c.maxBytesFn, c.onFn = maxBytes, on
}

// AttachTextHook makes fn hear of every file whose text has just been written
// to the search index - an empty text included, which is what an encrypted or
// unreadable file has. The AI search reads the text from the index then
// (search.Index.StoredContent); nothing is handed over here.
func (c *ContentIndexer) AttachTextHook(fn func(ctx context.Context, n *model.Node)) { c.textHook = fn }

// indexText writes n's text to the index and tells the text hook.
func (c *ContentIndexer) indexText(ctx context.Context, n *model.Node, text string) error {
	if err := c.index.IndexNodeContent(ctx, n, text); err != nil {
		return err
	}
	if c.textHook != nil {
		c.textHook(ctx, n)
	}
	return nil
}

// limit is the size cap in force.
func (c *ContentIndexer) limit() int64 {
	if c.maxBytesFn != nil {
		if v := c.maxBytesFn(); v > 0 {
			return v
		}
	}
	return c.maxBytes
}

// AttachExtractMemory makes the memory ceiling of an extraction process live
// (GitHub #123): fn is asked for every file read in a process of its own.
func (c *ContentIndexer) AttachExtractMemory(fn func() uint64) { c.extractMemory = fn }

// extract reads the text of n through ex: in a process of its own, with a
// memory ceiling and a time limit, when ex walks a document's structure
// (extract.Isolated: PDF, office - GitHub #123), here otherwise.
func (c *ContentIndexer) extract(ctx context.Context, ex extract.Extractor, n *model.Node, r io.Reader) (string, error) {
	if !extract.Isolate(ex) {
		return ex.Extract(ctx, r, extract.DefaultLimit)
	}
	ceiling := uint64(search.AutoExtractUnknown)
	if c.extractMemory != nil {
		ceiling = c.extractMemory()
	}
	return contain.Extract(ctx, n.Mime, nodeExt(n.Name), r, extract.DefaultLimit, ceiling)
}

// on reports whether content extraction is switched on.
func (c *ContentIndexer) on() bool { return c.onFn == nil || c.onFn() }

// LimitExtraction lets at most n jobs read and extract a file at the same
// time. n < 1 removes the limit.
func (c *ContentIndexer) LimitExtraction(n int) {
	if n < 1 {
		c.slots = nil
		return
	}
	c.slots = make(chan struct{}, n)
}

// extractSlot takes one of the extraction slots and returns its release,
// safe to call more than once.
func (c *ContentIndexer) extractSlot(ctx context.Context) (func(), error) {
	if c.slots == nil {
		return func() {}, nil
	}
	select {
	case c.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	var once sync.Once
	return func() { once.Do(func() { <-c.slots }) }, nil
}

// AttachOCR hands the PDFs whose pages carry no text layer to the content_ocr
// job on d (HandleOCR, in a pool of its own). Without it only text layers are
// read.
func (c *ContentIndexer) AttachOCR(d Driver) { c.ocrQueue = d }

// ceiling is the memory ceiling of one extraction process in force.
func (c *ContentIndexer) ceiling() uint64 {
	if c.extractMemory != nil {
		return c.extractMemory()
	}
	return search.AutoExtractUnknown
}

// ocrOn reports whether scanned pages are read: a queue to hand them to,
// search.pdf_ocr switched on, and both tools installed.
func (c *ContentIndexer) ocrOn(ctx context.Context) bool {
	if c.ocrQueue == nil {
		return false
	}
	g, _ := c.store.(dbsetting.Getter)
	if !search.PDFOCRSetting.Resolve(ctx, g) {
		return false
	}
	if c.ocrTools != nil {
		return c.ocrTools()
	}
	return extract.PDFOCRAvailable()
}

// isPDF reports whether n is read by the PDF extractor.
func isPDF(n *model.Node) bool {
	return extract.IsPDF(extract.For(n.Mime, nodeExt(n.Name)))
}

// oversizedScan reports whether n is over the ordinary source limit but may
// still be a scan the OCR job reads: a PDF within extract.PDFOCRMaxBytes, with
// OCR on. Its text layer is not read (the limit stands for it); only a PDF
// with no text layer at all is recognised.
func (c *ContentIndexer) oversizedScan(ctx context.Context, n *model.Node) bool {
	return n.Size > c.limit() && n.Size <= extract.PDFOCRMaxBytes && isPDF(n) && c.ocrOn(ctx)
}

// enqueueOCR hands n to the content_ocr job. One waiting job per file is
// enough: it reads the bytes the file has when it runs.
func (c *ContentIndexer) enqueueOCR(ctx context.Context, n *model.Node) {
	_, err := c.ocrQueue.Enqueue(ctx, Op{
		Type:     TypeContentOCR,
		Payload:  map[string]any{"node_id": n.ID},
		DedupKey: TypeContentOCR + ":" + strconv.FormatInt(n.ID, 10),
	})
	if err != nil && !errors.Is(err, ErrDuplicate) {
		slog.Warn("content-index: OCR enqueue failed",
			slog.Int64("node", n.ID), slog.String("err", err.Error()))
	}
}

// run is how an OCR tool runs: contained, at the extraction ceiling.
func (c *ContentIndexer) run(ceiling uint64) extract.ToolRunner {
	if c.ocrRun != nil {
		return c.ocrRun(ceiling)
	}
	return func(ctx context.Context, stdout io.Writer, bin string, args ...string) error {
		return contain.Tool(ctx, ceiling, stdout, bin, args...)
	}
}

// Eligible reports whether n qualifies for content extraction: a live file
// within the size cap whose mime/extension has a registered extractor.
func (c *ContentIndexer) Eligible(n *model.Node) bool {
	return c.eligible(context.Background(), n)
}

func (c *ContentIndexer) eligible(ctx context.Context, n *model.Node) bool {
	if n == nil || n.Type != model.NodeTypeFile || n.DeletedAt != nil {
		return false
	}
	if n.Size <= 0 || (n.Size > c.limit() && !c.oversizedScan(ctx, n)) {
		return false
	}
	/* wiring:e2 — the encrypted-folder marker is metadata, never content. */
	if n.Name == e2e.MarkerName {
		return false
	}
	/* /wiring:e2 */
	return extract.Supported(n.Mime, nodeExt(n.Name))
}

// Enqueue schedules extraction for n when it is eligible. Best-effort:
// enqueue failures are logged, never surfaced — search freshness must not
// cost a write.
func (c *ContentIndexer) Enqueue(ctx context.Context, drv Driver, n *model.Node) {
	if drv == nil || !c.on() || !c.eligible(ctx, n) {
		return
	}
	if _, err := drv.Enqueue(ctx, Op{
		Type:    TypeContentIndex,
		Payload: map[string]any{"node_id": n.ID},
	}); err != nil {
		slog.Warn("content-index: enqueue failed",
			slog.Int64("node", n.ID), slog.String("err", err.Error()))
	}
}

// Handle processes one content_index op. Ineligible/vanished nodes resolve
// as done (nil); extraction failures are logged and the fingerprint is
// still recorded so the node doesn't re-enqueue forever; storage-read and
// index-write failures return an error to use the queue's retry budget.
func (c *ContentIndexer) Handle(ctx context.Context, op Op) error {
	nodeID := payloadInt64(op.Payload, "node_id")
	if nodeID == 0 {
		return nil
	}
	n, err := c.store.GetNode(ctx, nodeID)
	if err != nil || n == nil {
		// Deleted before the worker got to it — nothing to index.
		return nil
	}
	if !c.on() || !c.eligible(ctx, n) {
		return nil
	}
	ex := extract.For(n.Mime, nodeExt(n.Name))
	if ex == nil {
		return nil
	}
	/* wiring:e2 — E2E-encrypted subtree: never extract/index content. The
	   ciphertext is meaningless (CPU waste) and skipping also closes the
	   leak where a plaintext file written into an encrypted folder via a
	   non-web surface (DAV/CLI/AI) would land readable text in the search
	   index. Index EMPTY content so the fingerprint records and the node
	   stops re-enqueueing (same convention as the extract-failure path). */
	if lk, ok := c.store.(e2e.NodeByPathLookup); ok && e2e.UnderEncrypted(ctx, lk, n.StorageID, n.Path) {
		if c.index == nil {
			return nil
		}
		return c.indexText(ctx, n, "")
	}
	/* /wiring:e2 */
	if n.Size > c.limit() {
		// Eligible over the limit only as a possible scan: the OCR job
		// decides, and the text layer is not read here.
		c.enqueueOCR(ctx, n)
		return nil
	}
	release, err := c.extractSlot(ctx)
	if err != nil {
		return err
	}
	defer release()
	drv, err := c.resolver(n.StorageID)
	if err != nil {
		return fmt.Errorf("content-index: resolve storage %d: %w", n.StorageID, err)
	}
	src, err := c.body.Resolve(ctx, drv, n.StorageID, n.Path, n)
	if err != nil {
		return fmt.Errorf("content-index: resolve %q: %w", n.Path, err)
	}
	rc, err := src.Open(ctx)
	if err != nil {
		return fmt.Errorf("content-index: read %q: %w", n.Path, err)
	}
	defer rc.Close()

	/* wiring:e2 — belt-and-suspenders magic sniff: an encrypted file that
	   escaped the marker walk (moved out of its folder, marker deleted
	   later) still starts with 'filexe2e' — index it with empty content
	   instead of feeding ciphertext to the extractor. */
	head := make([]byte, len(e2e.MagicPrefix))
	nRead, _ := io.ReadFull(rc, head)
	if nRead == len(head) && e2e.HasEncryptedPrefix(head) /* wiring:e2 fxe — a single encrypted file too */ {
		if c.index == nil {
			return nil
		}
		return c.indexText(ctx, n, "")
	}
	body := io.MultiReader(bytes.NewReader(head[:nRead]), rc)
	/* /wiring:e2 */

	// A PDF tells which of its pages have no text layer when OCR is on; the
	// text it has is indexed now, and those pages are recognised by the
	// content_ocr job, so this worker is free again in milliseconds.
	var text string
	var blank uint32
	scan := extract.IsPDF(ex) && n.Size <= extract.PDFOCRMaxBytes && c.ocrOn(ctx)
	if scan {
		text, err = contain.PDF(ctx, io.LimitReader(body, c.limit()), c.ceiling(), &blank)
	} else {
		text, err = c.extract(ctx, ex, n, io.LimitReader(body, c.limit()))
	}
	if err != nil {
		if ctx.Err() != nil {
			// The job itself was stopped (filex is shutting down): nothing
			// was learnt about the file, so it is not recorded as empty -
			// the job comes back.
			return ctx.Err()
		}
		// Extraction error — log + index empty content anyway so the
		// fingerprint lands and the node stops re-enqueueing. An extraction
		// stopped over its memory ceiling or its time limit lands here too
		// (contain.ErrStopped): the file is found by its name.
		slog.Warn("content-index: extract failed; indexing without content",
			slog.Int64("node", n.ID), slog.String("path", n.Path), slog.String("err", err.Error()))
		text = ""
	}
	// The slot is for reading and extracting; waiting for the index write is
	// not work, and holding the slot through it would keep the batch small.
	release()
	if c.index == nil {
		return nil
	}
	if err := c.indexText(ctx, n, text); err != nil {
		return fmt.Errorf("content-index: index node %d: %w", n.ID, err)
	}
	if scan && blank != 0 && int64(len(text)) < extract.DefaultLimit {
		c.enqueueOCR(ctx, n)
	}
	return nil
}

// HandleOCR processes one content_ocr op: it recognises the pages of a PDF
// that carry no text layer (extract.OCRPages) and indexes them with the text
// layer. A PDF over the ordinary source limit is recognised only when it has
// no text layer at all; its text layer is not indexed.
//
// It holds an extraction slot only while it copies the file and reads its
// text layer; the tools run outside it, one page at a time, at the
// extraction memory ceiling (contain.Tool). A failed or stopped tool keeps
// what was read: the file is indexed with its text layer.
func (c *ContentIndexer) HandleOCR(ctx context.Context, op Op) error {
	nodeID := payloadInt64(op.Payload, "node_id")
	if nodeID == 0 {
		return nil
	}
	n, err := c.store.GetNode(ctx, nodeID)
	if err != nil || n == nil {
		return nil
	}
	if !c.on() || !c.ocrOn(ctx) || !c.eligible(ctx, n) || !isPDF(n) || n.Size > extract.PDFOCRMaxBytes {
		return nil
	}
	/* wiring:e2 — never content from an encrypted subtree (see Handle). */
	if lk, ok := c.store.(e2e.NodeByPathLookup); ok && e2e.UnderEncrypted(ctx, lk, n.StorageID, n.Path) {
		if c.index == nil {
			return nil
		}
		return c.indexText(ctx, n, "")
	}
	/* /wiring:e2 */
	release, err := c.extractSlot(ctx)
	if err != nil {
		return err
	}
	defer release()
	source, encrypted, err := c.stageScan(ctx, n)
	if err != nil {
		return err
	}
	if source != "" {
		defer os.Remove(source)
	}
	var text string
	var blank uint32
	if !encrypted {
		text, err = c.readLayer(ctx, source, &blank)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Warn("content-ocr: text layer failed; indexing without content",
				slog.Int64("node", n.ID), slog.String("path", n.Path), slog.String("err", err.Error()))
			text, blank = "", 0
		}
	}
	release()
	if n.Size > c.limit() && strings.TrimSpace(text) != "" {
		// Over the ordinary limit with a text layer: not a scan, and its
		// text is not read (search.content_max_mb). Recorded empty, so the
		// file is not handed over again until it changes.
		text, blank = "", 0
	}
	if blank != 0 {
		text, err = extract.OCRPages(ctx, c.run(c.ceiling()), source, blank, text)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			slog.Warn("content-ocr: recognition incomplete",
				slog.Int64("node", n.ID), slog.String("path", n.Path), slog.String("err", err.Error()))
		}
	}
	if c.index == nil {
		return nil
	}
	if err := c.indexText(ctx, n, text); err != nil {
		return fmt.Errorf("content-ocr: index node %d: %w", n.ID, err)
	}
	return nil
}

// stageScan copies n's bytes, at most extract.PDFOCRMaxBytes, to a temporary
// file the tools can open by path, and returns its path. Poppler never sees
// a partly read file, and never ciphertext: an end-to-end encrypted file is
// reported as encrypted and not copied (source "").
func (c *ContentIndexer) stageScan(ctx context.Context, n *model.Node) (source string, encrypted bool, err error) {
	drv, err := c.resolver(n.StorageID)
	if err != nil {
		return "", false, fmt.Errorf("content-ocr: resolve storage %d: %w", n.StorageID, err)
	}
	src, err := c.body.Resolve(ctx, drv, n.StorageID, n.Path, n)
	if err != nil {
		return "", false, fmt.Errorf("content-ocr: resolve %q: %w", n.Path, err)
	}
	rc, err := src.Open(ctx)
	if err != nil {
		return "", false, fmt.Errorf("content-ocr: read %q: %w", n.Path, err)
	}
	defer rc.Close()
	/* wiring:e2 — the magic sniff of Handle. */
	head := make([]byte, len(e2e.MagicPrefix))
	nRead, _ := io.ReadFull(rc, head)
	if nRead == len(head) && e2e.HasEncryptedPrefix(head) {
		return "", true, nil
	}
	/* /wiring:e2 */
	tmp, err := os.CreateTemp("", "filex-scan-*.pdf")
	if err != nil {
		return "", false, err
	}
	written, err := io.Copy(tmp, io.LimitReader(io.MultiReader(bytes.NewReader(head[:nRead]), rc), extract.PDFOCRMaxBytes+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil && written > extract.PDFOCRMaxBytes {
		err = fmt.Errorf("content-ocr: %q grew past %d bytes", n.Path, int64(extract.PDFOCRMaxBytes))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return "", false, err
	}
	return tmp.Name(), false, nil
}

// readLayer reads the text layer of the staged PDF at source, in a process of
// its own, and marks its pages without one in blank.
func (c *ContentIndexer) readLayer(ctx context.Context, source string, blank *uint32) (string, error) {
	f, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return contain.PDF(ctx, f, c.ceiling(), blank)
}

// nodeExt returns the lower-case extension of name without the dot.
func nodeExt(name string) string {
	return strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
}

// payloadInt64 reads an integer payload field regardless of how the queue
// driver round-tripped it (JSON decodes numbers as float64; direct enqueue
// keeps int64).
func payloadInt64(p map[string]any, key string) int64 {
	switch v := p[key].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	case json.Number:
		n, _ := v.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	}
	return 0
}
