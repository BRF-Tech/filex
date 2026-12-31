package api

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"strconv"
	"sync"

	"github.com/brf-tech/filex/backend/internal/httpx"
)

// gzipAssets keeps the compressed form of the embedded build's fixed files:
// each is compressed once, as small as gzip goes, when a client first asks for
// it. One per embedded tree; the key is the file's name in it.
type gzipAssets struct {
	files sync.Map // name → *gzipAsset
}

type gzipAsset struct {
	once sync.Once
	gz   []byte // nil when compressing does not make the file smaller
}

// serve writes the file name, whose content is data, with the headers already
// set. ⚠ Only for a file that is the same on every request: a document dressed
// per request (index.html, the manifest, sw.js) is Compress's.
func (a *gzipAssets) serve(w http.ResponseWriter, r *http.Request, name string, data []byte) {
	h := w.Header()
	if len(data) >= compressMinBytes && compressible(h) {
		// Said for a file that stays plain too: Compress then leaves it alone
		// instead of trying it again on every request.
		h.Add("Vary", "Accept-Encoding")
		if r.Header.Get("Range") == "" && httpx.AcceptsGzip(r) {
			if gz := a.compressed(name, data); gz != nil {
				h.Set("Content-Encoding", "gzip")
				h.Set("Content-Length", strconv.Itoa(len(gz)))
				data = gz
			}
		}
	}
	_, _ = w.Write(data)
}

func (a *gzipAssets) compressed(name string, data []byte) []byte {
	v, _ := a.files.LoadOrStore(name, &gzipAsset{})
	f := v.(*gzipAsset)
	f.once.Do(func() {
		var b bytes.Buffer
		zw, err := gzip.NewWriterLevel(&b, gzip.BestCompression)
		if err != nil {
			return
		}
		if _, err := zw.Write(data); err != nil || zw.Close() != nil || b.Len() >= len(data) {
			return
		}
		f.gz = bytes.Clone(b.Bytes()) // without the buffer's spare room
	})
	return f.gz
}
