package api

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// serveAsset is one request for an embedded file, below Compress as in the
// router.
func serveAsset(a *gzipAssets, name string, data []byte, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/"+name, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	Compress(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentTypeForName(name))
		a.serve(w, r, name, data)
	})).ServeHTTP(w, r)
	return w
}

func TestGzipAssets_CompressedOnceAndTheSameBytes(t *testing.T) {
	data := []byte(strings.Repeat("export const x=1;", 5000))
	a := &gzipAssets{}
	bodies := make([][]byte, 16)
	var wg sync.WaitGroup
	for i := range bodies {
		wg.Go(func() {
			w := serveAsset(a, "a.js", data, "Accept-Encoding", "gzip")
			assert.Equal(t, "gzip", w.Header().Get("Content-Encoding"))
			assert.Equal(t, []string{"Accept-Encoding"}, w.Header().Values("Vary"))
			assert.Equal(t, strconv.Itoa(w.Body.Len()), w.Header().Get("Content-Length"))
			bodies[i] = w.Body.Bytes()
		})
	}
	wg.Wait()
	zr, err := gzip.NewReader(bytes.NewReader(bodies[0]))
	require.NoError(t, err)
	got, err := io.ReadAll(zr)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(data, got))

	// Kept, not made again: a second call hands out the very same memory.
	first := a.compressed("a.js", data)
	assert.Same(t, &first[0], &a.compressed("a.js", data)[0])
	for _, b := range bodies {
		assert.True(t, bytes.Equal(first, b))
	}
}

func TestGzipAssets_PlainWhenItShouldBe(t *testing.T) {
	js := []byte(strings.Repeat("export const x=1;", 5000))
	noise := make([]byte, 8192)
	_, err := rand.Read(noise)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, file string
		data       []byte
		hdr        []string
		vary       bool
		tried      int
	}{
		{"client without gzip", "a.js", js, nil, true, 0},
		{"range", "a.js", js, []string{"Accept-Encoding", "gzip", "Range", "bytes=0-1"}, true, 0},
		{"not smaller", "a.wasm", noise, []string{"Accept-Encoding", "gzip"}, true, 1},
		{"small", "a.js", js[:100], []string{"Accept-Encoding", "gzip"}, false, 0},
		{"a font", "a.woff2", noise, []string{"Accept-Encoding", "gzip"}, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &gzipAssets{}
			w := serveAsset(a, tc.file, tc.data, tc.hdr...)
			assert.Empty(t, w.Header().Get("Content-Encoding"))
			assert.Equal(t, tc.vary, w.Header().Get("Vary") != "")
			assert.True(t, bytes.Equal(tc.data, w.Body.Bytes()))
			tried := 0
			a.files.Range(func(_, v any) bool {
				tried++
				assert.Nil(t, v.(*gzipAsset).gz)
				return true
			})
			assert.Equal(t, tc.tried, tried)
		})
	}
}
