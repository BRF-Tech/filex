package activity

import "net/http"

// ReadWriter is w counting the body it carries into read, from byte off of
// the file: the HTTP surfaces that serve a file's bytes themselves (S3) give
// their download to the log the way a protocol handle does.
func ReadWriter(w http.ResponseWriter, read *Read, off int64) http.ResponseWriter {
	return &readWriter{ResponseWriter: w, read: read, pos: off}
}

type readWriter struct {
	http.ResponseWriter
	read *Read
	pos  int64
}

func (rw *readWriter) Write(b []byte) (int, error) {
	n, err := rw.ResponseWriter.Write(b)
	rw.read.Saw(rw.pos, n)
	rw.pos += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach the real writer.
func (rw *readWriter) Unwrap() http.ResponseWriter { return rw.ResponseWriter }
