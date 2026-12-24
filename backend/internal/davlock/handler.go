package davlock

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/webdav"
)

// Handler is golang.org/x/net/webdav's Handler over a System, and it ends the
// locks the library leaves behind. Every WebDAV server filex has is one: /dav
// (internal/dav) and `filex vault mount` (cmd/filex).
//
// # A lock ends with what it is on
//
// The library asks a lock before a DELETE, a MOVE or a COPY and never ends
// one, so a deleted or moved file's lock stayed on a name with nothing at it,
// and everybody who saved to that name without its token got 423 until the
// lock ran out. RFC 4918 says otherwise: "If a request causes the lock-root of
// any lock to become an unmapped URL, then the lock MUST also be deleted by
// that request" (§6.1), for a DELETE "A successful DELETE ... MUST destroy
// locks rooted on the deleted resource" (§9.6), and a MOVE "MUST NOT move the
// write lock with the resource" (§7.5).
//
// ⚠ What that cost: Windows' save window makes the file, locks it and deletes
// it again to see whether the name can be written, and then the program saves
// - without a token, so the save was 423 and nothing new could be saved onto
// a mapped drive from Notepad or Excel (GitHub #194, task #529).
//
// So the request that took something away from a name ends the locks that were
// on it or below it, under four rules:
//
//   - only where nothing is left. A DELETE or a MOVE that succeeded left
//     nothing; after one that failed half-way, and for the destination a MOVE
//     or a COPY replaced, each lock's own root is asked for (Exists), and a
//     lock whose root cannot be asked stays. What was put in the place of a
//     locked file is under that file's lock, so its holder goes on saving;
//   - never a lock from above: a folder's own lock covers what is in it and
//     is not on it;
//   - before the request lets go of its own hold on the name, so the request
//     after this one's answer never meets the old lock;
//   - only through the FileSystem's own answer. Who may delete what is
//     decided there and before it; nothing here is reached by asking for a
//     lock to go.
//
// ⚠ A file removed outside WebDAV (the web page, S3, SFTP) keeps its lock.
// Whoever holds it has the document open, and their next save presents the
// token: with the lock gone it would be a 412, a lost save, where today it
// puts the file back. The lock ends by UNLOCK or by its time, as ever.
type Handler struct {
	// Prefix, FileSystem and Logger are webdav.Handler's.
	Prefix     string
	FileSystem webdav.FileSystem
	Logger     func(*http.Request, error)
	// Locks is the lock table, shared by every request.
	Locks *System
	// Exists reports whether something is at name, whoever asks: a resource
	// hidden from the caller is there. nil asks FileSystem.Stat.
	Exists func(ctx context.Context, name string) (bool, error)
}

// settleWait bounds how long a request may spend asking which locked resources
// are still there (one question per lock under what it took away).
const settleWait = 10 * time.Second

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := &request{FileSystem: h.FileSystem, System: h.Locks, h: h, r: r}
	(&webdav.Handler{Prefix: h.Prefix, FileSystem: q, LockSystem: q, Logger: h.Logger}).ServeHTTP(w, r)
}

// request is the file system and the lock system one request sees: the
// handler's own, and what this request took away. The library uses both on
// the request's own goroutine.
type request struct {
	webdav.FileSystem
	*System

	h     *Handler
	r     *http.Request
	taken []takenAway
}

// takenAway is a name something was taken away from. sure: nothing is left at
// it or below it. Otherwise each lock there is asked about.
type takenAway struct {
	name string
	sure bool
}

// RemoveAll is the DELETE itself, or a MOVE's or a COPY's destination being
// cleared for what comes there next.
func (q *request) RemoveAll(ctx context.Context, name string) error {
	err := q.FileSystem.RemoveAll(ctx, name)
	q.taken = append(q.taken, takenAway{name: name, sure: err == nil && q.r.Method == http.MethodDelete})
	return err
}

func (q *request) Rename(ctx context.Context, oldName, newName string) error {
	err := q.FileSystem.Rename(ctx, oldName, newName)
	q.taken = append(q.taken, takenAway{name: oldName, sure: err == nil})
	return err
}

// Confirm claims the locks the request presented. Letting go of them is the
// library's last step, so it is where the locks of what is gone end.
func (q *request) Confirm(now time.Time, name0, name1 string, conditions ...webdav.Condition) (func(), error) {
	release, err := q.System.Confirm(now, name0, name1, conditions...)
	if errors.Is(err, webdav.ErrConfirmationFailed) && name1 != "" && q.isSource(name0) {
		release, err = q.confirmSource(now, name0, name1, conditions...)
	}
	if err != nil {
		return nil, err
	}
	return func() {
		q.settle()
		release()
	}, nil
}

// confirmSource is Confirm for a MOVE whose token covers what it moves and not
// the name it moves it to. The library wants one for both, so whoever had the
// file open could rename it nowhere: 412, at a name nobody had locked - which
// is what Windows' ReplaceFile sends, the call many programs save with. A name
// nobody has locked needs no token; the request holds it for its length, as
// the library does when no token is presented at all. Locked by anybody, it is
// the 412 it was.
func (q *request) confirmSource(now time.Time, src, dst string, conditions ...webdav.Condition) (func(), error) {
	release, err := q.System.Confirm(now, src, "", conditions...)
	if err != nil {
		return nil, err
	}
	held, err := q.System.hold(now, webdav.LockDetails{Root: dst, Duration: -1, ZeroDepth: true})
	if err != nil {
		release()
		return nil, webdav.ErrConfirmationFailed
	}
	return func() {
		_ = q.System.Unlock(now, held)
		release()
	}, nil
}

// Stat and OpenFile are the file system's own, except for what a PROPFIND
// lists and is no longer there (goneFromListing).
func (q *request) Stat(ctx context.Context, name string) (fs.FileInfo, error) {
	fi, err := q.FileSystem.Stat(ctx, name)
	return fi, q.goneFromListing(ctx, "stat", name, err)
}

func (q *request) OpenFile(ctx context.Context, name string, flag int, perm fs.FileMode) (webdav.File, error) {
	f, err := q.FileSystem.OpenFile(ctx, name, flag, perm)
	return f, q.goneFromListing(ctx, "open", name, err)
}

// goneFromListing decides what a PROPFIND may leave out: what is no longer
// there, and what may not be read (fs.ErrPermission, which the library skips
// by itself and the folder's other entries go on). Everything else fails the
// listing.
//
// A file or a folder may be deleted between a folder's listing and the
// question about it (GitHub #201):
// Office deletes its lock file just as Windows lists the folder again. The
// library skips an entry only when the error is a *PathError. A plain "not
// found" it took for a failure of the whole listing, with the first files
// already sent: the client got a 207 whose XML was followed by "Internal
// Server Error", and the log a 500 that was never sent.
//
// ⚠ Only when nothing is there: an error that reads "not found" is not enough.
// The file system also says it for a folder its account may not list (FTP
// answers 550 for both), for a storage switched off or no longer visible in
// the middle of the listing. Left out, such an entry makes a listing that is
// whole XML and short, and a one-way sync client deletes its own copy of what
// is missing. So the entry itself is asked for (Exists), and unless the answer
// is that nothing is there, the listing fails. The address asked for is a 404
// as before.
//
// ⚠ And the other way round: a local disk's own failure (EIO, ESTALE from a
// network mount) IS a *PathError, so the library skipped it and the listing was
// short, or empty when it was the folder asked for. It is handed on as an error
// the library does not know.
func (q *request) goneFromListing(ctx context.Context, op, name string, err error) error {
	if err == nil || q.r.Method != "PROPFIND" || errors.Is(err, fs.ErrPermission) {
		return err
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s %s: %w", op, name, err)
	}
	if q.isSource(name) {
		return err
	}
	if there, xerr := q.exists(ctx, name); there || xerr != nil {
		// Not a *PathError, whatever err is: that is what the library skips.
		return fmt.Errorf("%s %s: in the folder's listing and not readable: %w", op, name, err)
	}
	return &fs.PathError{Op: op, Path: name, Err: fs.ErrNotExist}
}

// isSource reports whether name is what this request is addressed to. ⚠ The
// library asks for whatever name the If header was tagged with, and never for
// the request's own besides: a token for some other file must not be enough to
// move this one.
func (q *request) isSource(name string) bool {
	own, ok := strings.CutPrefix(q.r.URL.Path, q.h.Prefix)
	return ok && name != "" && slashClean(name) == slashClean(own)
}

// Create is a client's LOCK, or the hold the library takes on a name for the
// length of a request that presented no lock (confirmLocks).
func (q *request) Create(now time.Time, details webdav.LockDetails) (string, error) {
	if q.r.Method == "LOCK" {
		return q.System.Create(now, details)
	}
	return q.System.hold(now, details)
}

// Unlock is a client's UNLOCK, or the library letting go of such a hold.
func (q *request) Unlock(now time.Time, token string) error {
	q.settle()
	return q.System.Unlock(now, token)
}

// settle ends the locks on what this request took away.
func (q *request) settle() {
	taken := q.taken
	q.taken = nil
	if len(taken) == 0 {
		return
	}
	// Detached from the client: one that hung up must not leave a half deleted
	// folder's locks behind.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(q.r.Context()), settleWait)
	defer cancel()
	for _, t := range taken {
		if t.sure {
			q.System.end(t.name, nil)
			continue
		}
		q.System.end(t.name, func(root string) bool {
			there, err := q.exists(ctx, root)
			return err == nil && !there
		})
	}
}

func (q *request) exists(ctx context.Context, name string) (bool, error) {
	if q.h.Exists != nil {
		return q.h.Exists(ctx, name)
	}
	_, err := q.FileSystem.Stat(ctx, name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
