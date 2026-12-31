package api

import (
	"bufio"
	"compress/gzip"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

// gzipWriters are reused: a gzip.Writer allocates its whole window and hash
// tables, far more than most answers it compresses.
var gzipWriters = sync.Pool{New: func() any {
	zw, _ := gzip.NewWriterLevel(io.Discard, compressLevel) // a constant, valid level
	return zw
}}

// compressLevel is for answers compressed anew on every request, where the
// time counts more than the last few percent (BenchmarkCompress).
const compressLevel = gzip.BestSpeed

type compressState int

const (
	compressPending compressState = iota // nothing sent yet
	compressPlain                        // headers sent, bytes pass through
	compressGzip                         // headers sent, bytes go through zw
)

// compressWriter holds an answer back until its headers and its first
// compressMinBytes say whether it is compressed. A length the handler declared
// decides at once, a Flush decides for plain.
type compressWriter struct {
	http.ResponseWriter
	gzipOK bool // the client takes gzip for this request

	state    compressState
	code     int    // what WriteHeader was given; 0 until then
	buf      []byte // the body so far, while pending
	zw       *gzip.Writer
	declared int64 // the handler's Content-Length, -1 when it named none
	written  int64 // the handler's bytes, before compression
}

func (w *compressWriter) WriteHeader(code int) {
	// An informational answer (103 Early Hints) is not the response.
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols || w.state != compressPending {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	if w.code != 0 {
		return
	}
	w.code = code
	h := w.Header()
	if _, typed := h["Content-Type"]; code == http.StatusOK && !typed {
		return // the first bytes name the type, as in net/http
	}
	_ = w.decide()
}

// decide settles what the headers alone can settle. The answer stays pending
// when only its length is missing.
func (w *compressWriter) decide() error {
	h := w.Header()
	if w.code != http.StatusOK || !compressible(h) {
		return w.sendPlain()
	}
	w.declared = declaredLength(h)
	switch {
	case w.declared < 0:
		return nil
	case w.declared < compressMinBytes, w.declared > compressMaxBytes:
		return w.sendPlain()
	}
	return w.sendNegotiated()
}

func (w *compressWriter) Write(p []byte) (int, error) {
	if w.code == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if w.state == compressPending {
		held, err := w.hold(p)
		if err != nil {
			return 0, err
		}
		if held {
			return len(p), nil
		}
	}
	w.written += int64(len(p))
	if w.state == compressGzip {
		return w.zw.Write(p)
	}
	return w.ResponseWriter.Write(p)
}

// hold keeps p back while the body is too short to decide on, and reports
// whether it did; otherwise the answer is on its way and p is next.
func (w *compressWriter) hold(p []byte) (bool, error) {
	if len(p) == 0 {
		return true, nil
	}
	h := w.Header()
	if _, typed := h["Content-Type"]; !typed {
		h.Set("Content-Type", http.DetectContentType(p))
		if err := w.decide(); err != nil || w.state != compressPending {
			return false, err
		}
	}
	if len(w.buf)+len(p) < compressMinBytes {
		w.buf = append(w.buf, p...)
		return true, nil
	}
	return false, w.sendNegotiated()
}

// sendNegotiated sends the headers of an answer that is compressed for the
// clients that take gzip.
func (w *compressWriter) sendNegotiated() error {
	h := w.Header()
	h.Add("Vary", "Accept-Encoding") // beside the CORS layer's Origin
	if !w.gzipOK {
		return w.sendPlain()
	}
	h.Set("Content-Encoding", "gzip")
	h.Del("Content-Length")
	w.state = compressGzip
	w.ResponseWriter.WriteHeader(w.code)
	w.zw = gzipWriters.Get().(*gzip.Writer)
	w.zw.Reset(w.ResponseWriter)
	return w.sendHeld(w.zw)
}

func (w *compressWriter) sendPlain() error {
	w.state = compressPlain
	w.ResponseWriter.WriteHeader(w.code)
	return w.sendHeld(w.ResponseWriter)
}

func (w *compressWriter) sendHeld(to io.Writer) error {
	if len(w.buf) == 0 {
		return nil
	}
	n, err := to.Write(w.buf)
	w.written += int64(n)
	w.buf = nil
	return err
}

// finish ends the answer. returned is false when the handler panicked.
//
// ⚠ An answer cut short, by a panic or by a source that ended before the
// length the handler declared, must not end as a complete one: net/http would
// have noticed the length, which compressing took off. The write deadline
// breaks the connection instead (HTTP/2: the stream).
func (w *compressWriter) finish(returned bool) {
	switch {
	case w.state == compressGzip:
		if returned && w.written >= w.declared {
			_ = w.zw.Close()
		} else {
			_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now())
		}
		w.zw.Reset(io.Discard) // the pool must not keep the connection
		gzipWriters.Put(w.zw)
		w.zw = nil
	case w.state == compressPending && !returned:
		// Nothing went out: Recoverer answers, with a body of its own length.
		w.buf = nil
		w.Header().Del("Content-Length")
	case w.state == compressPending && w.code != 0:
		_ = w.sendPlain()
	}
	w.state = compressPlain
}

// FlushError is what http.ResponseController calls first: what was held back
// goes out now, uncompressed when it was too short to have been decided on.
func (w *compressWriter) FlushError() error {
	if w.code == 0 {
		w.WriteHeader(http.StatusOK)
	}
	var err error
	switch w.state {
	case compressPending:
		err = w.sendPlain()
	case compressGzip:
		err = w.zw.Flush()
	}
	if err != nil {
		return err
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

// Flush is http.Flusher, for a handler that asks for it by type.
func (w *compressWriter) Flush() { _ = w.FlushError() }

// Hijack hands the connection over, the answer's headers sent first as net/http
// does.
func (w *compressWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if w.state == compressPending && w.code != 0 {
		if err := w.sendPlain(); err != nil {
			return nil, nil, err
		}
	}
	return http.NewResponseController(w.ResponseWriter).Hijack()
}

// Unwrap lets http.ResponseController reach the connection's deadlines. What
// would go past the held bytes (Flush, Hijack) is implemented above.
func (w *compressWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
