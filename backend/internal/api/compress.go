package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/brf-tech/filex/backend/internal/httpx"
)

// compressMinBytes is the smallest body worth compressing: below it the gzip
// framing and the CPU buy nothing, the answer fits one packet either way.
const compressMinBytes = 1024

// compressMaxBytes is the longest declared answer compressed anew for every
// request. An app's package may hold files of 64 MiB, open to anybody.
const compressMaxBytes = 8 << 20

// compressedTypes are the answers filex writes itself that shrink. Everything
// else (pictures, archives, text/event-stream) goes out as it is.
var compressedTypes = map[string]bool{
	"application/json":          true,
	"application/javascript":    true,
	"text/javascript":           true,
	"text/css":                  true,
	"text/html":                 true,
	"image/svg+xml":             true,
	"application/manifest+json": true,
	"application/wasm":          true,
}

// uncompressedPaths are the routes whose answers are never compressed,
// whatever their headers say.
var uncompressedPaths = []string{
	// They can carry a session token or a one-time secret next to text the
	// caller chose; compressed, their length would give it away (BREACH).
	"/api/auth", "/api/oauth",
	// A stored file's own bytes, for programs that count them. The other file
	// routes say so in their headers (selfDescribed); these do not, always.
	"/api/ai/download", "/api/files/onlyoffice/fetch", "/dav", "/s3",
}

// Compress gzips the pages, scripts and JSON filex answers with, for a client
// that takes gzip. An answer it could have compressed says
// `Vary: Accept-Encoding` even when it goes out plain, so a cache never hands
// one client's encoding to another.
//
// ⚠ Files people store are never compressed: their length, ranges and
// validators are the file's. See uncompressedPaths and selfDescribed.
func Compress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// An upgrade takes the connection over: it gets the writer untouched.
		if r.Method == http.MethodConnect || r.Header.Get("Upgrade") != "" || neverCompressed(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		cw := &compressWriter{
			ResponseWriter: w,
			gzipOK:         r.Method != http.MethodHead && r.Header.Get("Range") == "" && httpx.AcceptsGzip(r),
			declared:       -1,
		}
		returned := false
		defer func() { cw.finish(returned) }()
		next.ServeHTTP(cw, r)
		returned = true
	})
}

func neverCompressed(path string) bool {
	for _, p := range uncompressedPaths {
		if rest, ok := strings.CutPrefix(path, p); ok && (rest == "" || rest[0] == '/') {
			return true
		}
	}
	return false
}

// compressible reports whether an answer with these headers may be compressed,
// its length aside.
func compressible(h http.Header) bool {
	mt, _, _ := strings.Cut(h.Get("Content-Type"), ";")
	return compressedTypes[strings.ToLower(strings.TrimSpace(mt))] && !selfDescribed(h)
}

// selfDescribed: the headers name these exact bytes (a file, a range of one, a
// strong validator over them), or the handler chose the encoding itself.
func selfDescribed(h http.Header) bool {
	for _, k := range []string{"Content-Encoding", "Content-Range", "Accept-Ranges", "Content-Disposition", "Etag"} {
		if h.Get(k) != "" {
			return true
		}
	}
	return listed(h, "Cache-Control", "no-transform") || listed(h, "Vary", "Accept-Encoding")
}

// listed reports whether the comma-separated header key has the entry want.
func listed(h http.Header, key, want string) bool {
	for _, v := range h.Values(key) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), want) {
				return true
			}
		}
	}
	return false
}

// declaredLength is the Content-Length the handler set, or -1.
func declaredLength(h http.Header) int64 {
	n, err := strconv.ParseInt(h.Get("Content-Length"), 10, 64)
	if err != nil {
		return -1
	}
	return n
}
