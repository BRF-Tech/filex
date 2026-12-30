package dav

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"time"

	"golang.org/x/net/webdav"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/filebody"
	"github.com/brf-tech/filex/backend/internal/filesum"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// ─────────────────────────────── fileInfo ─────────────────────────────────

// fileInfo adapts storage.Object to os.FileInfo and implements the webdav
// optional interfaces: ContentTyper (so PROPFIND never opens files just to
// sniff a mime type — critical on S3) and ETager (reuse the backend etag
// when the driver reports one).
type fileInfo struct {
	name  string
	size  int64
	mtime time.Time
	dir   bool
	mimeT string
	etag  string
}

func newFileInfo(o storage.Object) *fileInfo {
	return &fileInfo{
		name:  o.Name,
		size:  o.Size,
		mtime: o.Mtime,
		dir:   o.Kind == storage.KindDirectory,
		mimeT: o.Mime,
		etag:  o.Etag,
	}
}

func syntheticDirInfo(name string) *fileInfo {
	return &fileInfo{name: path.Base("/" + name), dir: true, mtime: time.Unix(0, 0)}
}

func (fi *fileInfo) Name() string { return fi.name }
func (fi *fileInfo) Size() int64  { return fi.size }
func (fi *fileInfo) Mode() os.FileMode {
	if fi.dir {
		return os.ModeDir | 0o755
	}
	return 0o644
}
func (fi *fileInfo) ModTime() time.Time { return fi.mtime }
func (fi *fileInfo) IsDir() bool        { return fi.dir }
func (fi *fileInfo) Sys() any           { return nil }

// ContentType implements webdav.ContentTyper.
func (fi *fileInfo) ContentType(context.Context) (string, error) {
	if fi.dir {
		return "httpd/unix-directory", nil
	}
	if fi.mimeT != "" {
		return fi.mimeT, nil
	}
	if ct := mime.TypeByExtension(path.Ext(fi.name)); ct != "" {
		return ct, nil
	}
	return "application/octet-stream", nil
}

// ETag implements webdav.ETager — backend etag when present, else the
// library's Apache-style mtime+size fallback.
func (fi *fileInfo) ETag(context.Context) (string, error) {
	if fi.etag == "" {
		return "", webdav.ErrNotImplemented
	}
	return `"` + fi.etag + `"`, nil
}

// ─────────────────────────────── dirFile ──────────────────────────────────

// dirFile is a read-only directory handle with a pre-computed child list, or
// with the reason there is none (unlisted).
type dirFile struct {
	fi     os.FileInfo
	childs []os.FileInfo
	off    int

	unlisted error
}

func newDirFile(fi os.FileInfo, childs []os.FileInfo) *dirFile {
	return &dirFile{fi: fi, childs: childs}
}

func (d *dirFile) Close() error              { return nil }
func (d *dirFile) Read([]byte) (int, error)  { return 0, fs.ErrInvalid }
func (d *dirFile) Write([]byte) (int, error) { return 0, os.ErrPermission }
func (d *dirFile) Seek(int64, int) (int64, error) {
	return 0, fs.ErrInvalid
}
func (d *dirFile) Stat() (os.FileInfo, error) { return d.fi, nil }

func (d *dirFile) Readdir(count int) ([]os.FileInfo, error) {
	if d.unlisted != nil {
		return nil, d.unlisted
	}
	if count <= 0 {
		out := d.childs[d.off:]
		d.off = len(d.childs)
		return out, nil
	}
	if d.off >= len(d.childs) {
		return nil, io.EOF
	}
	end := d.off + count
	if end > len(d.childs) {
		end = len(d.childs)
	}
	out := d.childs[d.off:end]
	d.off = end
	return out, nil
}

// ─────────────────────────────── readFile ─────────────────────────────────

// readFile is a lazy, seekable read handle over a filebody source — the
// storage driver, or filex's staging area while a staged upload is still
// transferring, decided once when the handle is opened.
//
// Seek is emulated: forward gaps are discarded, a backward seek closes and
// re-opens the stream. That makes http.ServeContent's probe seeks (0,end then
// 0,start) free and range requests O(offset) — fine for the drives WebDAV
// clients mount. When the source CAN range (staging always can, and so can the
// local/S3 drivers) the re-open starts at the offset instead, so nothing is
// re-read to reach it.
type readFile struct {
	ctx  context.Context
	src  *filebody.Source
	fi   os.FileInfo
	size int64

	rc   io.ReadCloser
	pos  int64 // logical read position
	rpos int64 // underlying stream position

	act *activity.Read // the download being recorded, or nil
}

func newReadFile(ctx context.Context, src *filebody.Source, fi os.FileInfo) *readFile {
	return &readFile{ctx: ctx, src: src, fi: fi, size: fi.Size()}
}

// downloadKey marks a GET that reads a file from its first byte (ServeHTTP):
// the file it opens is a download, and the file activity log gets its row
// when the handle closes. A PROPFIND opens files too, and is no download.
type downloadKey struct{}

// tracked is readFile counting what it hands over, for the activity log.
func (r *readFile) tracked(storageID int64, rel string) *readFile {
	if v, _ := r.ctx.Value(downloadKey{}).(bool); v {
		r.act = activity.NewRead(r.ctx, storageID, rel, r.size)
	}
	return r
}

// davCredential names the API key a WebDAV client signed in with; a password
// sign-in names none.
func davCredential(p *principal) string {
	if p == nil || p.Token == nil {
		return ""
	}
	return "token:" + p.Token.Label
}

func (r *readFile) Stat() (os.FileInfo, error)         { return r.fi, nil }
func (r *readFile) Readdir(int) ([]os.FileInfo, error) { return nil, fs.ErrInvalid }
func (r *readFile) Write([]byte) (int, error)          { return 0, os.ErrPermission }

func (r *readFile) Close() error {
	r.act.Done()
	if r.rc != nil {
		err := r.rc.Close()
		r.rc = nil
		return err
	}
	return nil
}

func (r *readFile) Seek(offset int64, whence int) (int64, error) {
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = r.pos + offset
	case io.SeekEnd:
		abs = r.size + offset
	default:
		return 0, fs.ErrInvalid
	}
	if abs < 0 {
		return 0, fs.ErrInvalid
	}
	r.pos = abs
	return abs, nil
}

func (r *readFile) Read(p []byte) (int, error) {
	if r.rc == nil || r.pos < r.rpos {
		if err := r.reopen(); err != nil {
			return 0, err
		}
	}
	if r.pos > r.rpos {
		if _, err := io.CopyN(io.Discard, r.rc, r.pos-r.rpos); err != nil {
			if errors.Is(err, io.EOF) {
				r.rpos = r.pos
				return 0, io.EOF
			}
			return 0, err
		}
		r.rpos = r.pos
	}
	n, err := r.rc.Read(p)
	r.act.Saw(r.pos, n)
	r.pos += int64(n)
	r.rpos += int64(n)
	return n, err
}

func (r *readFile) reopen() error {
	if r.rc != nil {
		_ = r.rc.Close()
		r.rc = nil
	}
	if r.pos > 0 && r.src.CanRange() {
		rc, err := r.src.ReadRange(r.ctx, r.pos, -1)
		if err != nil {
			return mapErr(err)
		}
		r.rc = rc
		r.rpos = r.pos
		return nil
	}
	rc, err := r.src.Open(r.ctx)
	if err != nil {
		return mapErr(err)
	}
	r.rc = rc
	r.rpos = 0
	return nil
}

// ─────────────────────────────── propFile ─────────────────────────────────

// propFile is what a write-open that is not an upload gets (see OpenFile): it
// describes the file and does nothing else. Its Close is a no-op on purpose —
// the upload spool's Close is a commit, and a commit of nothing is a truncation.
type propFile struct{ info os.FileInfo }

func (p *propFile) Close() error                       { return nil }
func (p *propFile) Read([]byte) (int, error)           { return 0, fs.ErrInvalid }
func (p *propFile) Write([]byte) (int, error)          { return 0, fs.ErrInvalid }
func (p *propFile) Seek(int64, int) (int64, error)     { return 0, fs.ErrInvalid }
func (p *propFile) Readdir(int) ([]os.FileInfo, error) { return nil, fs.ErrInvalid }
func (p *propFile) Stat() (os.FileInfo, error)         { return p.info, nil }

// ─────────────────────────────── writeFile ────────────────────────────────

// writeFile spools an upload to a local temp file and hands the whole
// object to storage.Writer.Write on Close — Driver writes are whole-object
// (S3 PUT, SFTP create), so streaming into the backend mid-request isn't an
// option. Close also runs the best-effort DB/index/thumbnail sync.
type writeFile struct {
	ctx    context.Context
	h      *Handler
	p      *principal
	st     *model.Storage
	drv    storage.Driver
	rel    string
	tmp    *os.File
	size   int64
	closed bool
	began  time.Time // when the client opened it (protocolsync.UploadBegan)
	// inTurn: the request holds the file's turn already (davFS.takeTurn).
	inTurn bool
	broken error // the content did not arrive whole: Close stores nothing
}

func newWriteFile(ctx context.Context, h *Handler, p *principal, st *model.Storage, drv storage.Driver, rel string, inTurn bool) (webdav.File, error) {
	tmp, err := os.CreateTemp("", "filex-dav-*")
	if err != nil {
		return nil, err
	}
	return &writeFile{ctx: ctx, h: h, p: p, st: st, drv: drv, rel: rel, tmp: tmp, inTurn: inTurn, began: time.Now()}, nil
}

func (w *writeFile) Write(p []byte) (int, error) {
	n, err := w.tmp.Write(p)
	w.size += int64(n)
	if err != nil {
		w.broken = err
	}
	return n, err
}

// ReadFrom is how io.Copy fills the file. ⚠ It is here for the error: the
// library closes the file whether or not the copy ended well, and Close stored
// what had arrived. A PUT whose connection was lost, or a COPY whose source
// could not be read to its end, left half a file in the document's place.
func (w *writeFile) ReadFrom(src io.Reader) (int64, error) {
	n, err := io.Copy(w.tmp, src)
	w.size += n
	if err != nil {
		w.broken = err
	}
	return n, err
}

func (w *writeFile) Read([]byte) (int, error)           { return 0, fs.ErrInvalid }
func (w *writeFile) Seek(int64, int) (int64, error)     { return 0, fs.ErrInvalid }
func (w *writeFile) Readdir(int) ([]os.FileInfo, error) { return nil, fs.ErrInvalid }

func (w *writeFile) Stat() (os.FileInfo, error) {
	return &fileInfo{name: path.Base(w.rel), size: w.size, mtime: time.Now()}, nil
}

func (w *writeFile) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	defer func() {
		name := w.tmp.Name()
		_ = w.tmp.Close()
		_ = os.Remove(name)
	}()

	if w.broken != nil {
		return w.broken
	}
	if _, err := w.tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	wr, ok := w.drv.(storage.Writer)
	if !ok {
		return storage.ErrUnsupported
	}
	// WithoutCancel: a client that drops the connection right after the last
	// body byte must not abort the backend flush halfway through.
	ctx := context.WithoutCancel(w.ctx)

	// ⚠ The quota backstop. preGate already refused anything that declared a
	// Content-Length over the ceiling, with a proper 507 and before a byte was
	// sent; this catches the PUT that declared no length at all (chunked
	// transfer encoding). x/net/webdav turns a Close error into 405, so the
	// refusal is noted on the request and the response writer answers the
	// same 507 preGate does (refusal.go).
	if u := auth.UserFrom(ctx); u != nil && w.h.cfg.Quota != nil {
		if err := w.h.cfg.Quota.CheckFileOn(ctx, u.ID, w.st.ID, w.size, w.size); err != nil {
			return noteQuota(ctx, err)
		}
	}
	// A PUT onto an existing collection would leave `X` and `X/…` side by side
	// on an object store (storage.ErrKindConflict). macOS writing sidecars over
	// /dav is exactly the traffic that produces these names.
	if err := storage.EnsureFileTarget(ctx, w.drv, w.rel); err != nil {
		return noteMapErr(ctx, err)
	}
	// The document an empty PUT is about to empty: how it is got back when the
	// PUT of the content is refused (refusedsave.go).
	emptied := func() *departure { return nil }
	if w.size == 0 {
		emptied = w.h.emptying(ctx, w.st, w.drv, w.rel)
	}
	// Keep what is there and replace it, in one turn of the file. Here and not
	// before the body came in, where it used to be: a second PUT of the same
	// file could land in between and lose its content for good. A refusal goes
	// out as a 503 (refusal.go), which a client tries again after; the 405 the
	// library answers a failed Close with says that uploads are not taken here.
	done, err := func() {}, error(nil)
	if w.inTurn {
		err = writehook.BeforeOverwrite(ctx, w.st.ID, w.rel)
	} else {
		done, err = writehook.Overwrite(ctx, w.st.ID, w.rel)
	}
	defer done()
	if err != nil {
		return noteNotKept(ctx, w.st.ID, w.rel, err)
	}
	ctx, err = filesum.Write(ctx, wr, w.rel, w.tmp, w.size)
	if err != nil {
		return noteMapErr(ctx, err)
	}
	w.h.syncWrite(protocolsync.UploadBegan(ctx, w.began), w.st, w.rel, w.size, sniffTempMime(w.tmp, w.rel))
	w.h.noteWritten(ctx, w.p, w.st, w.drv, w.rel, w.size, emptied())
	return nil
}

// sniffTempMime detects the uploaded file's mime from its first bytes, with
// the storage package's office-container refinement, falling back to the
// extension. Best-effort: an empty result is fine (sync stores "").
func sniffTempMime(tmp *os.File, rel string) string {
	head := make([]byte, 512)
	n, _ := tmp.ReadAt(head, 0)
	if n <= 0 {
		return mime.TypeByExtension(path.Ext(rel))
	}
	return storage.RefineOfficeMime(http.DetectContentType(head[:n]), path.Base(rel))
}
