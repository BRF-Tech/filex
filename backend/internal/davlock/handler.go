package davlock

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/webdav"

	"github.com/brf-tech/filex/backend/internal/filelock"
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
//
// # A folder with somebody else's lock in it
//
// The library asks about the name a request takes something away from and not
// about what is below it, so a folder went away under the person editing a
// file in it, who then saved into nothing. RFC 4918 §9.6.1: a DELETE that
// cannot take a locked member fails with 423. So a DELETE, a MOVE and what a
// MOVE or a COPY replaces are refused while somebody ELSE has a lock below;
// one's own are no obstacle, as they never were. The way out for the folder's
// owner and an administrator is to end the lock (POST /api/files/locks/break).
//
// # How long a lock lasts
//
// The server chooses (RFC 4918 §6.6, §10.7). A client that asks for a lock
// without an end, or names no time at all, gets filelock.MaxLease and is told
// so: an endless one left by a program that crashed locked its file for good.
type Handler struct {
	// Prefix, FileSystem and Logger are webdav.Handler's.
	Prefix     string
	FileSystem webdav.FileSystem
	Logger     func(*http.Request, error)
	// Locks is the lock table, shared by every request.
	Locks *System
	// Place is where a name is: the storage it is in and the path there. nil:
	// a server of one tree, whose names are the paths themselves.
	Place func(ctx context.Context, name string) (filelock.Place, error)
	// Holder is whose request it is; the locks it takes are theirs.
	Holder filelock.Holder
	// Exists reports whether something is at name, whoever asks: a resource
	// hidden from the caller is there. nil asks FileSystem.Stat.
	Exists func(ctx context.Context, name string) (bool, error)
	// Unavailable, when given, is told that the lock table did not answer a
	// request that cannot go on without it: a LOCK, an UNLOCK, or one that
	// presents a token. The library then answers 500, which this may turn into
	// a 503. ⚠ A request without a token goes on (Session.hold).
	Unavailable func(ctx context.Context)
	// OwnDates: FileSystem never shows two versions of a file with the same
	// second, so its dates go out as they are, the same in a GET as in a
	// PROPFIND (unsettled).
	OwnDates bool
}

// settleWait bounds how long a request may spend asking which locked resources
// are still there (one question per lock under what it took away).
const settleWait = 10 * time.Second

// foreignLockText is the answer to taking a folder away around somebody's lock.
const foreignLockText = "somebody else is editing a file in this folder: it can be deleted, moved or replaced when they have closed the file, or when the folder's owner or an administrator has removed the lock"

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "LOCK" {
		r = r.Clone(r.Context())
		r.Header.Set("Timeout", cappedTimeout(r.Header.Get("Timeout")))
	}
	if r.Method == "MOVE" && r.Header.Get("Overwrite") == "" {
		// RFC 4918 §10.6: without the header it is as if T had been sent. The
		// library takes that for a COPY and not for a MOVE. macOS sends none,
		// so nothing could be renamed over a file on a Mac: "invalid argument"
		// (filex-windows-lab run 52397717463).
		r = r.Clone(r.Context())
		r.Header.Set("Overwrite", "T")
	}
	q := &request{FileSystem: h.FileSystem, h: h, r: r}
	q.Session = &Session{sys: h.Locks, ctx: r.Context(), place: h.Place, who: h.Holder, storage: q.ownStorage}
	switch others, err := q.othersInTheWay(); {
	case err != nil:
		if h.Logger != nil {
			h.Logger(r, err)
		}
		http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
		return
	case others:
		http.Error(w, foreignLockText, http.StatusLocked)
		return
	}
	if !h.OwnDates && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		w = &unsettled{ResponseWriter: w}
	}
	(&webdav.Handler{Prefix: h.Prefix, FileSystem: q, LockSystem: q, Logger: h.Logger}).ServeHTTP(w, r)
}

// unsettled answers a GET or a HEAD. Last-Modified counts whole seconds: a file
// read in the second it was saved in may be saved again in that second, and
// then has another content under the same date. Windows' WebDAV client asks for
// the copy it keeps with If-Modified-Since alone, never by ETag, and was told
// "not modified" about the older content for good (task #632).
//
// So the date of a file saved less than two seconds ago (two, for a disk that
// keeps even seconds) goes out one second earlier: the copy is asked for again
// and read, and the date it then has is the file's own. ⚠ Earlier, not left
// out: a client without a date from here takes the one a PROPFIND has.
type unsettled struct {
	http.ResponseWriter
	sent bool
}

func (u *unsettled) settle() {
	if u.sent {
		return
	}
	u.sent = true
	h := u.Header()
	at, err := http.ParseTime(h.Get("Last-Modified"))
	if err == nil && time.Since(at) < 2*time.Second {
		h.Set("Last-Modified", at.Add(-time.Second).Format(http.TimeFormat))
	}
}

func (u *unsettled) WriteHeader(code int) {
	u.settle()
	u.ResponseWriter.WriteHeader(code)
}

func (u *unsettled) Write(b []byte) (int, error) {
	u.settle()
	return u.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the connection's own writer.
func (u *unsettled) Unwrap() http.ResponseWriter { return u.ResponseWriter }

// cappedTimeout is a LOCK's Timeout header as the library is to read it: a
// time no longer than the longest there is. What the library cannot read is
// left for it to refuse.
func cappedTimeout(s string) string {
	first, _, _ := strings.Cut(s, ",")
	first = strings.TrimSpace(first)
	limit := fmt.Sprintf("Second-%d", int(filelock.MaxLease/time.Second))
	if first == "" || strings.EqualFold(first, "Infinite") {
		return limit
	}
	digits, ok := strings.CutPrefix(first, "Second-")
	if !ok {
		return s
	}
	n, err := strconv.ParseUint(digits, 10, 64)
	if errors.Is(err, strconv.ErrRange) || (err == nil && n > uint64(filelock.MaxLease/time.Second)) {
		return limit
	}
	return s
}

// asked hands err on, and tells the handler when it is none of the library's
// own: the lock table did not answer.
func (q *request) asked(err error) error {
	for _, own := range []error{nil, webdav.ErrLocked, webdav.ErrNoSuchLock, webdav.ErrConfirmationFailed, webdav.ErrForbidden} {
		if errors.Is(err, own) {
			return err
		}
	}
	if q.h.Unavailable != nil {
		q.h.Unavailable(q.r.Context())
	}
	return err
}

// request is the file system and the lock system one request sees: the
// handler's own, and what this request took away. The library uses both on
// the request's own goroutine.
type request struct {
	webdav.FileSystem
	*Session

	h     *Handler
	r     *http.Request
	taken []takenAway
}

// own is the name the request is addressed to.
func (q *request) own() (string, bool) {
	name, ok := strings.CutPrefix(q.r.URL.Path, q.h.Prefix)
	return slashClean(name), ok
}

// ownStorage is the storage the request is addressed to: a token presented
// without a name (UNLOCK, a refresh) is one of a lock there.
func (q *request) ownStorage() (int64, error) {
	name, _ := q.own()
	at, err := q.at(name)
	return at.Storage, err
}

// othersInTheWay reports whether the request would take away something below
// which somebody else has a lock.
func (q *request) othersInTheWay() (bool, error) {
	var names []string
	if q.r.Method == http.MethodDelete || q.r.Method == "MOVE" {
		if name, ok := q.own(); ok {
			names = append(names, name)
		}
	}
	if q.r.Method == "MOVE" || q.r.Method == "COPY" {
		// A Destination the library would refuse is left for it to refuse.
		if u, err := url.Parse(q.r.Header.Get("Destination")); err == nil && u.Path != "" && (u.Host == "" || u.Host == q.r.Host) {
			if name, ok := strings.CutPrefix(u.Path, q.h.Prefix); ok {
				names = append(names, slashClean(name))
			}
		}
	}
	for _, name := range names {
		if others, err := q.othersBelow(time.Now(), name); others || err != nil {
			return others, err
		}
	}
	return false, nil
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
	release, err := q.Session.Confirm(now, name0, name1, conditions...)
	if errors.Is(err, webdav.ErrConfirmationFailed) && name1 != "" && q.isSource(name0) {
		release, err = q.confirmSource(now, name0, name1, conditions...)
	}
	if err != nil {
		return nil, q.asked(err)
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
	release, err := q.Session.Confirm(now, src, "", conditions...)
	if err != nil {
		return nil, err
	}
	held, err := q.hold(now, dst)
	if err != nil {
		release()
		if errors.Is(err, webdav.ErrLocked) {
			err = webdav.ErrConfirmationFailed
		}
		return nil, err
	}
	return func() {
		_ = q.Session.Unlock(now, held)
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
	own, ok := q.own()
	return ok && name != "" && slashClean(name) == own
}

// Create is a client's LOCK, or the hold the library takes on a name for the
// length of a request that presented no lock (confirmLocks).
func (q *request) Create(now time.Time, details webdav.LockDetails) (string, error) {
	if q.r.Method == "LOCK" {
		token, err := q.Session.Create(now, details)
		return token, q.asked(err)
	}
	if q.r.Method == "MKCOL" {
		return q.holdInTurn(now, details.Root)
	}
	return q.hold(now, details.Root)
}

// Refresh answers the lock's root by the name the client knows it by, which
// is the one the request itself is in.
func (q *request) Refresh(now time.Time, token string, duration time.Duration) (webdav.LockDetails, error) {
	ld, err := q.Session.Refresh(now, token, duration)
	if err != nil {
		return ld, q.asked(err)
	}
	name, _ := q.own()
	at, err := q.at(name)
	if err != nil {
		return ld, err
	}
	ld.Root = path.Join("/", strings.TrimSuffix(name, at.Rel), ld.Root)
	return ld, nil
}

// Unlock is a client's UNLOCK, or the library letting go of such a hold.
func (q *request) Unlock(now time.Time, token string) error {
	q.settle()
	return q.asked(q.Session.Unlock(now, token))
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
		var gone func(at filelock.Place) bool
		if !t.sure {
			from, err := q.at(t.name)
			if err != nil {
				continue
			}
			gone = func(at filelock.Place) bool {
				there, err := q.exists(ctx, path.Join(t.name, strings.TrimPrefix(at.Rel, from.Rel)))
				return err == nil && !there
			}
		}
		if err := q.end(ctx, t.name, gone); err != nil {
			// The lock is left, and runs out by its time.
			slog.Warn("webdav: a lock is still on what was taken away", slog.String("err", err.Error()))
		}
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

// slashClean is x/net/webdav's own path normaliser, reproduced because it is
// unexported there.
func slashClean(name string) string { return path.Clean("/" + name) }
