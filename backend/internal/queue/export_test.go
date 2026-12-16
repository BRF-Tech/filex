package queue

import "github.com/brf-tech/filex/backend/internal/search/extract"

// SetOCRTools swaps how the content_ocr job finds and runs its tools, so a
// test runs without Poppler and Tesseract installed.
func (c *ContentIndexer) SetOCRTools(present func() bool, run func(ceiling uint64) extract.ToolRunner) {
	c.ocrTools, c.ocrRun = present, run
}
