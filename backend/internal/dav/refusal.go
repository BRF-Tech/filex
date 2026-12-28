package dav

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/writehook"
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
//   - a file larger than the account may upload (quota.ErrFileTooLarge): 413
//     too, with words of its own;
//   - a PUT with no Content-Length past the owner's quota, which only Close
//     can see: 507 Insufficient Storage, what preGate answers when it can
//     tell from the Content-Length (RFC 4331 §5);
//   - a file whose content could not be kept as a version before the PUT
//     replaces it: 503, and the file is as it was;
//   - a MOVE or a COPY onto a file another write kept busy for the whole wait
//     (writehook.ErrBusy): 503, and both files are as they were;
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
	refusedOverLimit
	refusedTenantQuota
	refusedQuota
	refusedUnavailable
	refusedNotKept
	refusedBusy
)

type refusalNoteKey struct{}

// refusalNote is one request's record of what was refused.
type refusalNote struct {
	refused atomic.Int32
	id      string // the request's, for a refusal whose cause is only in the log
}

func (n *refusalNote) set(r refusal) { n.refused.Store(int32(r)) }
func (n *refusalNote) get() refusal  { return refusal(n.refused.Load()) }

// withRefusalNote gives a request its note. id is failureID's.
func withRefusalNote(ctx context.Context, id string) (context.Context, *refusalNote) {
	n := &refusalNote{id: id}
	return context.WithValue(ctx, refusalNoteKey{}, n), n
}

// note records r on the request ctx belongs to, when it has a note.
func note(ctx context.Context, r refusal) {
	if n, ok := ctx.Value(refusalNoteKey{}).(*refusalNote); ok {
		n.set(r)
	}
}

// noteNotKept notes that the file was not replaced because its content could
// not be kept, logs why, and hands err back. The guard's words name the
// server's disk (task #425): they go to the log under the id the client is
// given.
func noteNotKept(ctx context.Context, storageID int64, rel string, err error) error {
	note(ctx, refusedNotKept)
	id := ""
	if n, ok := ctx.Value(refusalNoteKey{}).(*refusalNote); ok {
		id = n.id
	}
	slog.Warn("dav: put refused: snapshot", slog.String("request_id", id),
		slog.Int64("storage", storageID), slog.String("path", rel), slog.String("err", err.Error()))
	return err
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
	case errors.Is(err, writehook.ErrBusy):
		note(ctx, refusedBusy)
	}
	return mapErr(err)
}

// noteQuota notes err on the request when it is the quota's refusal, and
// hands it back.
func noteQuota(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, quota.ErrFileTooLarge):
		note(ctx, refusedOverLimit)
	case errors.Is(err, quota.ErrTenantQuotaExceeded):
		note(ctx, refusedTenantQuota)
	case errors.Is(err, quota.ErrQuotaExceeded):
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
	// overLimitText has no line end: the pre-gate's http.Error adds one.
	overLimitText = "the file is larger than your per-file upload limit"
	quotaText     = "quota exceeded\n"
	unavailText   = "filex cannot look this up at the moment, try again"
	busyText      = "another write to the destination is still running, try again\n"
	// The folder a PROPFIND asked for, and the server's own account may not
	// list it (davFS.unreadable).
	unreadableText = "the server's own account may not read this folder"
)

// answer is the status and the words a refusal goes out with.
func (n *refusalNote) answer() (int, string) {
	switch n.get() {
	case refusedNameTooLong:
		return http.StatusBadRequest, tooLongText
	case refusedTooLarge:
		return http.StatusRequestEntityTooLarge, tooLargeText
	case refusedOverLimit:
		return http.StatusRequestEntityTooLarge, overLimitText + "\n"
	case refusedTenantQuota:
		return http.StatusInsufficientStorage, "tenant storage quota exceeded\n"
	case refusedQuota:
		return http.StatusInsufficientStorage, quotaText
	case refusedUnavailable:
		return http.StatusServiceUnavailable, unavailText + "\n"
	case refusedBusy:
		return http.StatusServiceUnavailable, busyText
	case refusedNotKept:
		return http.StatusServiceUnavailable, "could not preserve the existing file, so it was not replaced; try again (request id " + n.id + ")\n"
	}
	return 0, ""
}

// refusalWriter is the ResponseWriter the library writes to: an error status
// on a request with a refusal noted goes out as that refusal's status and
// words (refusalNote.answer), and the library's own text after it is dropped.
// Every other response passes through untouched.
type refusalWriter struct {
	http.ResponseWriter
	note    *refusalNote
	swapped bool
	status  int // what went out
}

func (t *refusalWriter) WriteHeader(code int) {
	if code >= http.StatusBadRequest {
		if status, text := t.note.answer(); status != 0 {
			t.swapped, t.status = true, status
			h := t.ResponseWriter.Header()
			h.Del("Content-Length")
			h.Set("Content-Type", "text/plain; charset=utf-8")
			t.ResponseWriter.WriteHeader(status)
			_, _ = t.ResponseWriter.Write([]byte(text))
			return
		}
	}
	t.status = code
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
