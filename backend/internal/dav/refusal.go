package dav

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// Some refusals are the client's to act on, and it has to be told which one
// it met. x/net/webdav cannot say it: the library picks the status from the
// kind of call that failed - a refused PUT is 405 "Method Not Allowed", which
// Windows' WebDAV client reads as "this server does not take uploads here", a
// refused MKCOL 405, a MOVE 403, a COPY 500 - and writes it itself.
//
// So the FileSystem notes the refusal on the request (noteMapErr, noteQuota),
// and the response writer the library is handed turns the library's error
// status for that request into the one that says what happened:
//
//   - a name longer than the storage holds (storage.IsNameTooLong: 255 bytes
//     of UTF-8 in one name on a local disk): 400 (task #238);
//   - a file larger than the storage takes (storage.IsTooLarge: an object
//     store's EntityTooLarge, a FAT32 disk's 4 GiB): 413, the status HTTP
//     keeps for a body too large to take - a 405 or a 500 had a client try
//     again, sending the whole file each time (issue #159);
//   - a PUT with no Content-Length past the owner's quota, which only Close
//     can see: 507 Insufficient Storage, what preGate answers when it can
//     tell from the Content-Length (RFC 4331 §5);
//   - a question the catalogue did not answer: 503 Service Unavailable. It
//     was a 404, and the client took the storage and everything in it for
//     deleted. The answer is the same for every name, so it tells nobody
//     which storages there are.

// refusal is what the storage, or the quota, refused a request for.
type refusal int32

const (
	refusedNothing refusal = iota
	refusedNameTooLong
	refusedTooLarge
	refusedTenantQuota
	refusedQuota
	refusedUnavailable
)

type refusalNoteKey struct{}

// refusalNote is one request's record of what was refused.
type refusalNote struct{ refused atomic.Int32 }

func (n *refusalNote) set(r refusal) { n.refused.Store(int32(r)) }
func (n *refusalNote) get() refusal  { return refusal(n.refused.Load()) }

// withRefusalNote gives a request its note.
func withRefusalNote(ctx context.Context) (context.Context, *refusalNote) {
	n := &refusalNote{}
	return context.WithValue(ctx, refusalNoteKey{}, n), n
}

// note records r on the request ctx belongs to, when it has a note.
func note(ctx context.Context, r refusal) {
	if n, ok := ctx.Value(refusalNoteKey{}).(*refusalNote); ok {
		n.set(r)
	}
}

// noteMapErr is mapErr with the client's refusals noted on the request first:
// for a driver call that names something or writes bytes (a write, a mkdir, a
// move, the Stat the library asks of a MOVE's or COPY's destination before it
// moves anything).
func noteMapErr(ctx context.Context, err error) error {
	switch {
	case storage.IsNameTooLong(err):
		note(ctx, refusedNameTooLong)
	case storage.IsTooLarge(err):
		note(ctx, refusedTooLarge)
	}
	return mapErr(err)
}

// noteQuota notes err on the request when it is the quota's refusal, and
// hands it back.
func noteQuota(ctx context.Context, err error) error {
	if errors.Is(err, quota.ErrTenantQuotaExceeded) {
		note(ctx, refusedTenantQuota)
	} else if errors.Is(err, quota.ErrQuotaExceeded) {
		note(ctx, refusedQuota)
	}
	return err
}

// noteUnavailable notes on the request that filex itself could not answer, and
// hands err back.
func noteUnavailable(ctx context.Context, err error) error {
	note(ctx, refusedUnavailable)
	return err
}

// The words the client reads instead of the library's status text.
const (
	tooLongText  = "a name in this path is too long for this storage\n"
	tooLargeText = "the file is larger than this storage takes\n"
	quotaText    = "quota exceeded\n"
	unavailText  = "filex cannot look this up at the moment, try again"
)

// answer is the status and the words a refusal goes out with.
func (r refusal) answer() (int, string) {
	switch r {
	case refusedNameTooLong:
		return http.StatusBadRequest, tooLongText
	case refusedTooLarge:
		return http.StatusRequestEntityTooLarge, tooLargeText
	case refusedTenantQuota:
		return http.StatusInsufficientStorage, "tenant storage quota exceeded\n"
	case refusedQuota:
		return http.StatusInsufficientStorage, quotaText
	case refusedUnavailable:
		return http.StatusServiceUnavailable, unavailText + "\n"
	}
	return 0, ""
}

// refusalWriter is the ResponseWriter the library writes to: an error status
// on a request with a refusal noted goes out as that refusal's status and
// words (refusal.answer), and the library's own text after it is dropped.
// Every other response passes through untouched.
type refusalWriter struct {
	http.ResponseWriter
	note    *refusalNote
	swapped bool
}

func (t *refusalWriter) WriteHeader(code int) {
	if code >= http.StatusBadRequest {
		if status, text := t.note.get().answer(); status != 0 {
			t.swapped = true
			h := t.ResponseWriter.Header()
			h.Del("Content-Length")
			h.Set("Content-Type", "text/plain; charset=utf-8")
			t.ResponseWriter.WriteHeader(status)
			_, _ = t.ResponseWriter.Write([]byte(text))
			return
		}
	}
	t.ResponseWriter.WriteHeader(code)
}

func (t *refusalWriter) Write(b []byte) (int, error) {
	if t.swapped {
		return len(b), nil
	}
	return t.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the connection's own writer.
func (t *refusalWriter) Unwrap() http.ResponseWriter { return t.ResponseWriter }

// failureID is the id a failure of the server's own is answered and logged
// with: the X-Request-Id a proxy or the client sent, or a fresh one. The
// answer carries the id and the log line the cause, never the other way
// round (task #425).
func failureID(r *http.Request) string {
	if id := strings.TrimSpace(r.Header.Get("X-Request-Id")); id != "" && len(id) <= 128 {
		return id
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
