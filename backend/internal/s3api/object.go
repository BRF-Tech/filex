package s3api

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/httpx"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
)

// Reading an object. GET and HEAD are one function with one flag, because the
// only correct difference between them is the body: a HEAD whose headers
// disagree with the GET that follows it is worse than no HEAD at all, and
// separate code paths are how they drift.

// getObject serves GetObject and HeadObject.
func (h *Handler) getObject(w http.ResponseWriter, r *http.Request, p *protocolauth.Principal, st *model.Storage, key string, bodyWanted bool) {
	ctx := r.Context()

	set, err := p.ACL(ctx, st)
	if err != nil {
		logInternal(r, "permissions", err)
		h.objectError(w, r, bodyWanted, http.StatusInternalServerError, "InternalError", internalMessage)
		return
	}
	// ⚠ NoSuchKey, not AccessDenied. For an object the caller has no grant on,
	// answering "forbidden" confirms it exists — and across tenants that is an
	// existence oracle. S3 itself answers 404 cross-account for this reason.
	if !h.readable(p, set, key) {
		h.objectError(w, r, bodyWanted, http.StatusNotFound, "NoSuchKey", "the specified key does not exist")
		return
	}
	// The bytes of a visible object are a download (internal/perm). Refused
	// AFTER readable, so the answer can say AccessDenied without becoming an
	// existence oracle: this caller may already see the key.
	if bodyWanted && !set.AllowsAt(key, perm.FilesDownload) {
		h.objectError(w, r, bodyWanted, http.StatusForbidden, "AccessDenied", "permission denied: your account lacks the files.download permission")
		return
	}
	h.serveObject(w, r, st, key, bodyWanted)
}

// serveObject answers the headers and bytes of one object after the caller
// has been authorized. Both the signed path and a public bucket's anonymous
// GET/HEAD go through here, so Range, ETag, Last-Modified and the inert
// content policy stay identical on every S3 read.
func (h *Handler) serveObject(w http.ResponseWriter, r *http.Request, st *model.Storage, key string, bodyWanted bool) {
	ctx := r.Context()
	drv, err := h.cfg.Resolver(st.ID)
	if err != nil {
		h.objectError(w, r, bodyWanted, http.StatusInternalServerError, "InternalError", "storage unavailable")
		return
	}

	// ⚠ A key ending in "/" asks about a FOLDER. Clients HEAD the marker right
	// after creating it to confirm the folder is there, and a 404 tells them
	// the mkdir failed — so this answers from the directory itself rather than
	// from a zero-byte object filex never stored.
	if isDirKey(key) {
		h.headDirectoryMarker(w, r, drv, bodyWanted, key)
		return
	}

	src, err := h.cfg.Body.Resolve(ctx, drv, st.ID, key, nil)
	if err != nil {
		h.storageFailed(w, r, bodyWanted, err)
		return
	}
	stat, err := src.Stat(ctx)
	if err != nil {
		h.storageFailed(w, r, bodyWanted, err)
		return
	}
	if stat.Kind == storage.KindDirectory {
		// A folder is not an object. S3 has no directories, only prefixes, so
		// the honest answer is that this key does not exist.
		h.objectError(w, r, bodyWanted, http.StatusNotFound, "NoSuchKey", "the specified key does not exist")
		return
	}

	// The backend's ETag when it has one, a computed MD5 when it does not, and
	// nothing at all when it cannot be known — never a synthesised value. See
	// etag.go.
	etag := h.etagFor(ctx, src, stat, st.ID, key)

	// runs: this answer lets a page or script run (the switch is on, and the
	// object is a kind the inert policy would otherwise stop). Such an answer
	// is never kept by a browser or a proxy, and never confirmed with a 304:
	// the policy is not part of the object's ETag or Last-Modified, so a copy
	// kept while the switch was on would go on running after the switch is
	// turned off, and a 304 to a copy kept while it was off would leave the
	// page inert after it is turned on. Found by the 0.70.1 trial on a real
	// install (task #506): switch off, and the page a browser had opened a
	// minute before still ran. Media and other kinds the policy never stops
	// cache as before.
	active := h.publicActiveContent(r, st)
	runs := active && httpx.InertPolicy(httpx.ServedType(stat.Mime, key)) != ""
	if code, ok := preconditionFailed(r, etag, stat.Mtime); !ok && !(runs && code == http.StatusNotModified) {
		h.objectError(w, r, bodyWanted, code, precondCode(code), "the precondition you specified did not hold")
		return
	}

	setObjectHeaders(w, stat, etag, key, !active)
	if runs {
		w.Header().Set("Cache-Control", "no-store")
	}

	if !bodyWanted {
		w.WriteHeader(http.StatusOK)
		return
	}

	// ⚠ No "preparing" 202 here, ever. The manager API answers 202 with a JSON
	// progress body while a slow backend fills the cache; an S3 client cannot
	// read that — it would write the JSON into the file. On this surface a slow
	// read is a slow read.
	rng, err := parseRange(r.Header.Get("Range"), stat.Size)
	switch {
	case errors.Is(err, errUnsatisfiable):
		w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(stat.Size, 10))
		WriteError(w, r, http.StatusRequestedRangeNotSatisfiable, "InvalidRange", "the requested range is not satisfiable")
		return
	case err != nil:
		// An unparseable Range is ignored, not refused — that is what every
		// HTTP server does, and refusing would break clients that send a
		// header we simply do not understand.
		rng = nil
	}

	// A GET of the object from its first byte is a download, and a row of
	// the file activity log once the body is out (a ranged read further in
	// is a piece of one).
	if bodyWanted && r.Method == http.MethodGet && (rng == nil || !src.CanRange() || rng.off == 0) {
		read := activity.NewRead(ctx, st.ID, key, stat.Size)
		if rng != nil && src.CanRange() {
			// A client that downloads in parts asks for the first one from
			// byte 0: that request is the download, and complete when its
			// part is.
			read.Expect(rng.length)
		}
		w = activity.ReadWriter(w, read, 0)
		defer read.Done()
	}

	if rng != nil && src.CanRange() {
		body, rerr := src.ReadRange(ctx, rng.off, rng.length)
		if rerr != nil {
			h.storageFailed(w, r, true, rerr)
			return
		}
		defer body.Close()
		w.Header().Set("Content-Length", strconv.FormatInt(rng.length, 10))
		w.Header().Set("Content-Range", rng.contentRange(stat.Size))
		w.WriteHeader(http.StatusPartialContent)
		copyBody(w, body, r)
		return
	}

	body, err := src.Open(ctx)
	if err != nil {
		h.storageFailed(w, r, true, err)
		return
	}
	defer body.Close()
	w.Header().Set("Content-Length", strconv.FormatInt(stat.Size, 10))
	w.WriteHeader(http.StatusOK)
	copyBody(w, body, r)
}

// headDirectoryMarker answers a GET or HEAD of `folder/`.
//
// The answer is a zero-byte object with the content type clients recognise as
// a folder. It is not a fiction: the directory exists, and this is the only
// spelling S3 has for it.
func (h *Handler) headDirectoryMarker(w http.ResponseWriter, r *http.Request, drv storage.Driver, bodyWanted bool, key string) {
	stat, err := drv.Stat(r.Context(), dirOf(key))
	if err != nil || stat.Kind != storage.KindDirectory {
		h.objectError(w, r, bodyWanted, http.StatusNotFound, "NoSuchKey", "the specified key does not exist")
		return
	}
	w.Header().Set("Content-Length", "0")
	w.Header().Set("ETag", `"`+emptyMD5+`"`)
	w.Header().Set("Content-Type", "application/x-directory")
	if !stat.Mtime.IsZero() {
		w.Header().Set("Last-Modified", stat.Mtime.UTC().Format(http.TimeFormat))
	}
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("x-amz-request-id", requestID(r))
	w.WriteHeader(http.StatusOK)
}

// readable applies the confinement and the grant to one key.
func (h *Handler) readable(p *protocolauth.Principal, set *acl.Set, key string) bool {
	// The shared gate GET and HEAD both run through, so refusing filex's own
	// internal trees here is what stops a caller who already knows (or
	// guesses) a key like .versions/42/1 from reading it directly — not just
	// from finding it in a listing, which is list.go's half.
	if syspath.InDir(key) {
		return false
	}
	if c := p.Confine; c != nil && c.Rel != "" {
		if key != c.Rel && !strings.HasPrefix(key, c.Rel+"/") {
			return false
		}
	}
	return set.Effective(key) >= acl.LevelViewer
}

// publicActiveContent reports whether an object of st is answered without the
// inert policy: st is public, its administrator turned on
// `public_active_content` (storage.PublicActiveContentKey; off by default,
// task #506), and the request came in on the dedicated S3 host, where the
// bucket owner may serve lesson HTML/SCORM/JS inside its own site.
//
// ⚠ Every other read keeps the policy: /s3 on the app's host (the same object
// opened there would run on filex's origin), a private storage, and a public
// one with the switch off - exactly what every read got before the switch
// existed. The dedicated host is recognised by its name: routes.go hands the
// gateway every request whose Host matches FILEX_S3_DOMAIN before anything
// else of filex's sees it, so a request on /s3 never carries that Host.
func (h *Handler) publicActiveContent(r *http.Request, st *model.Storage) bool {
	return st.PublicAccess == model.PublicAccessRead &&
		h.cfg.Domain != "" && HostMatches(h.cfg.Domain, r.Host) &&
		storage.PublicActiveContentIn(st.ConfigJSON)
}

func setObjectHeaders(w http.ResponseWriter, stat storage.Object, etag, key string, protectActive bool) {
	// ⚠⚠ Content-Length, on HEAD as well as GET. A HEAD carries no body, so Go
	// answers `Content-Length: 0` unless the handler sets one — and the size is
	// the whole reason a client sends a HEAD. Without it rclone uploaded a file
	// correctly, read back "0", called the transfer corrupted and DELETED its
	// own upload (2026-08-16, found by the real-client E2E: the unit suite
	// compared HEAD and GET headers but had left this one out of the list).
	w.Header().Set("Content-Length", strconv.FormatInt(stat.Size, 10))
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	// The type recorded for the object, else the one its name implies - never
	// left for net/http to guess from the bytes, so a HEAD and the GET after
	// it agree - with the headers every file body filex serves carries: an
	// address of this gateway opened in a browser is a page of filex's origin
	// (/s3 shares the app's host), and an active kind (HTML, SVG, XML) must
	// render there as an inert document, never as one of filex's own pages
	// (httpx.ProtectServedFile). S3 clients read the type and ignore the rest.
	// The one exception is a public storage whose administrator turned on
	// `public_active_content`, read on the dedicated S3 host
	// (publicActiveContent): its owner embeds the objects (LMS lessons) and
	// needs their scripts to run (httpx.ServeActiveFile).
	contentType := httpx.ServedType(stat.Mime, key)
	if protectActive {
		httpx.ProtectServedFile(w.Header(), contentType)
	} else {
		httpx.ServeActiveFile(w.Header(), contentType)
	}
	if !stat.Mtime.IsZero() {
		w.Header().Set("Last-Modified", stat.Mtime.UTC().Format(http.TimeFormat))
		// The time a client gave the file, to the fraction it gave it with:
		// Last-Modified counts whole seconds (meta.go).
		w.Header().Set(amzMetaMtime, formatAmzMtime(stat.Mtime))
	}
	// Every S3 client checks this before trying a ranged read; without it,
	// restic and rclone fall back to whole-object downloads.
	w.Header().Set("Accept-Ranges", "bytes")
}

// objectError writes an error, or just the status when the caller asked for a
// HEAD — a HEAD response carries no body, so the XML would be dropped on the
// floor and the status is all a client can read.
func (h *Handler) objectError(w http.ResponseWriter, r *http.Request, bodyWanted bool, status int, code, msg string) {
	if !bodyWanted {
		w.Header().Set("x-amz-request-id", requestID(r))
		w.WriteHeader(status)
		return
	}
	WriteError(w, r, status, code, msg)
}

func copyBody(w http.ResponseWriter, body io.Reader, r *http.Request) {
	if _, err := io.Copy(w, body); err != nil {
		// The status line is already written, so there is nothing to report to
		// the client: a truncated body is what it will see. Log it so an
		// operator can tell a disconnect from a backend failure.
		slog.Debug("s3api: body copy interrupted",
			slog.String("path", r.URL.Path), slog.Any("err", err))
	}
}

// ───────────────────────────── ranges ─────────────────────────────

var errUnsatisfiable = errors.New("s3api: unsatisfiable range")

type byteRange struct {
	off    int64
	length int64
}

func (b byteRange) contentRange(total int64) string {
	last := b.off + b.length - 1
	return "bytes " + strconv.FormatInt(b.off, 10) + "-" + strconv.FormatInt(last, 10) + "/" + strconv.FormatInt(total, 10)
}

// parseRange handles the single-range forms S3 clients actually send.
//
// ⚠ Multi-range (`bytes=0-10,20-30`) is deliberately NOT supported: it needs a
// multipart/byteranges body, no S3 client sends it, and answering it wrong
// hands back bytes from the wrong offsets. Returning nil (whole object) for a
// header we do not understand is the safe direction.
func parseRange(header string, size int64) (*byteRange, error) {
	header = strings.TrimSpace(header)
	if header == "" {
		return nil, nil
	}
	if !strings.HasPrefix(header, "bytes=") {
		return nil, errors.New("unsupported range unit")
	}
	spec := strings.TrimPrefix(header, "bytes=")
	if strings.Contains(spec, ",") {
		return nil, errors.New("multi-range not supported")
	}
	startStr, endStr, ok := strings.Cut(spec, "-")
	if !ok {
		return nil, errors.New("malformed range")
	}

	// A suffix range: the last N bytes.
	if startStr == "" {
		n, err := strconv.ParseInt(endStr, 10, 64)
		if err != nil || n <= 0 {
			return nil, errors.New("malformed suffix range")
		}
		if n > size {
			n = size
		}
		if size == 0 {
			return nil, errUnsatisfiable
		}
		return &byteRange{off: size - n, length: n}, nil
	}

	start, err := strconv.ParseInt(startStr, 10, 64)
	if err != nil || start < 0 {
		return nil, errors.New("malformed range start")
	}
	if start >= size {
		// ⚠ Past the end is 416, not an empty 206. A client that gets 206 here
		// concludes the object shrank and, in restic's case, calls the
		// repository damaged.
		return nil, errUnsatisfiable
	}
	end := size - 1
	if endStr != "" {
		end, err = strconv.ParseInt(endStr, 10, 64)
		if err != nil || end < start {
			return nil, errors.New("malformed range end")
		}
		if end > size-1 {
			end = size - 1
		}
	}
	return &byteRange{off: start, length: end - start + 1}, nil
}

// ─────────────────────────── preconditions ───────────────────────────

// preconditionFailed evaluates If-Match / If-None-Match / If-Modified-Since /
// If-Unmodified-Since, in the precedence RFC 9110 gives them.
func preconditionFailed(r *http.Request, etag string, mtime time.Time) (int, bool) {
	if v := r.Header.Get("If-Match"); v != "" {
		if !etagMatches(v, etag) {
			return http.StatusPreconditionFailed, false
		}
	} else if v := r.Header.Get("If-Unmodified-Since"); v != "" {
		if t, err := http.ParseTime(v); err == nil && mtime.After(t.Add(time.Second)) {
			return http.StatusPreconditionFailed, false
		}
	}
	if v := r.Header.Get("If-None-Match"); v != "" {
		if etagMatches(v, etag) {
			return http.StatusNotModified, false
		}
	} else if v := r.Header.Get("If-Modified-Since"); v != "" {
		if t, err := http.ParseTime(v); err == nil && !mtime.After(t.Add(time.Second)) {
			return http.StatusNotModified, false
		}
	}
	return 0, true
}

func etagMatches(header, etag string) bool {
	header = strings.TrimSpace(header)
	if header == "*" {
		return etag != ""
	}
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		part = strings.TrimPrefix(part, "W/")
		if part == etag {
			return true
		}
	}
	return false
}

func precondCode(status int) string {
	if status == http.StatusNotModified {
		return "NotModified"
	}
	return "PreconditionFailed"
}
