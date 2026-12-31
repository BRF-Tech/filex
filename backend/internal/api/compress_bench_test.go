package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/brf-tech/filex/backend/internal/api"
)

// listingJSON is a folder listing of n files, much as the file manager answers
// one.
func listingJSON(n int) []byte {
	type row struct {
		ID         int    `json:"id"`
		Path       string `json:"path"`
		Basename   string `json:"basename"`
		Extension  string `json:"extension"`
		Type       string `json:"type"`
		Mime       string `json:"mime_type"`
		Size       int    `json:"file_size"`
		Modified   int    `json:"last_modified"`
		Visibility string `json:"visibility"`
	}
	rows := make([]row, n)
	for i := range rows {
		name := fmt.Sprintf("IMG_%05d.jpg", i)
		rows[i] = row{i + 1, "photos://2026/summer/" + name, name, "jpg", "file", "image/jpeg",
			1_000_000 + i*7919%4_000_000, 1_780_000_000 + i*61, "public"}
	}
	b, _ := json.Marshal(map[string]any{"adapter": "photos", "dirname": "photos://2026/summer", "files": rows})
	return b
}

// BenchmarkCompress is what sending one 10,000-entry listing costs with and
// without gzip; wire-bytes is the size of the answer.
func BenchmarkCompress(b *testing.B) {
	listing := listingJSON(10_000)
	h := api.Compress(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(listing)
	}))
	for _, enc := range []string{"identity", "gzip"} {
		b.Run(enc, func(b *testing.B) {
			req := httptest.NewRequest(http.MethodGet, "/api/files/manager", nil)
			req.Header.Set("Accept-Encoding", enc)
			w := &countingWriter{h: http.Header{}}
			b.ReportAllocs()
			b.SetBytes(int64(len(listing)))
			for b.Loop() {
				clear(w.h)
				w.n = 0
				h.ServeHTTP(w, req)
			}
			b.ReportMetric(float64(w.n), "wire-bytes")
		})
	}
}

type countingWriter struct {
	h http.Header
	n int
}

func (w *countingWriter) Header() http.Header         { return w.h }
func (w *countingWriter) WriteHeader(int)             {}
func (w *countingWriter) Write(p []byte) (int, error) { w.n += len(p); return len(p), nil }
