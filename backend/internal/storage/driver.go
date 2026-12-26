// Package storage provides the abstract Storage Driver interface used to
// front any byte-stream backend (local FS, S3, SFTP, WebDAV, …).
//
// The base Driver interface is intentionally tiny — additional capabilities
// are advertised through optional sub-interfaces (Writer, Mover, Copier,
// Deleter, Mkdirer, Presigner, Watcher), AList-style. The Capabilities
// helper computes the runtime feature set by checking which sub-interfaces
// the concrete driver satisfies.
package storage

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"time"
)

// ErrNotFound is returned by drivers when a path does not exist.
var ErrNotFound = errors.New("storage: not found")

// ErrReadOnly is returned when a write op hits a read-only mount.
var ErrReadOnly = errors.New("storage: read-only")

// ErrUnsupported is returned when an op is not supported by this driver.
var ErrUnsupported = errors.New("storage: unsupported")

// ErrUnavailable is wrapped around a failure that means the backend could not
// be reached or would not answer (connection refused, no answer in time, a
// name that does not resolve, a 5xx after the retries): the storage is down,
// the request was fine. Answer it with 503 and "try again later", never with
// "check your input". A refusal the backend answered (403, a missing bucket)
// is not this.
var ErrUnavailable = errors.New("storage: unavailable")

// Driver is the minimum surface a backend must implement. All paths use
// POSIX-style forward slashes and are relative to the storage root.
type Driver interface {
	Init(ctx context.Context, cfg map[string]any) error
	Name() string
	List(ctx context.Context, path string) ([]Object, error)
	Stat(ctx context.Context, path string) (Object, error)
	Read(ctx context.Context, path string) (io.ReadCloser, error)
	Capabilities() Capabilities
}

// TreeWalker lets a backend hand over a whole subtree in ONE pass instead of
// being asked for every directory separately.
//
// List is one round trip per directory. A poll over an object store with
// 150,000 objects in a few thousand prefixes therefore made a few thousand
// ListObjectsV2 calls — each a network round trip — and a scan took longer
// than its own interval (issue #33). An object store has no directories to
// descend into: a single un-delimited listing returns every key under a
// prefix, 1,000 per page, so the same tree costs ~150 calls.
//
// Contract:
//
//   - fn is called once per object below `path`, files AND the directories
//     the driver derives from their paths (every ancestor exactly once, the
//     driver's own markers such as an empty-folder key excluded). Order is
//     the backend's; the caller groups by parent itself.
//   - Object.Path is the full logical path (as List would report it); a
//     directory's Kind is KindDirectory.
//   - Returning a non-nil error from fn stops the walk and is returned as-is,
//     so a caller can bound how much it is willing to hold.
//   - A path that does not exist yields no calls and a nil error (an empty
//     prefix is a listing, not a miss).
//
// Drivers with real directories (local, sftp, …) do not implement this: a
// recursive readdir is not cheaper than the per-directory walk, and the walk
// keeps its readdir order guarantees.
type TreeWalker interface {
	WalkTree(ctx context.Context, path string, fn func(Object) error) error
}

// EmptyMarker is the name of the hidden object that keeps an otherwise empty
// folder on an object store (the S3 driver's Mkdir). It is in no listing.
const EmptyMarker = ".empty"

// ObjectByObject reports whether d moves, copies and trashes a folder one
// object at a time: an object store (it walks a tree in one pass, TreeWalker),
// directly or as a replicated storage's primary. Moving or trashing a folder
// there takes as long as the folder is large - minutes, hours - where a
// storage with real folders renames it in one call; such a change fences the
// folder's prefixes rather than holding the storage's row gate
// (internal/rowgate FenceCtx, FenceFor).
func ObjectByObject(d Driver) bool {
	// ⚠ AsReplicated, not a type assertion: the server hands out the wrapper
	// in one of its shapes (Shaped), and none of those is a *ReplicatedDriver.
	if r, ok := AsReplicated(d); ok {
		d = r.Primary()
	}
	_, ok := d.(TreeWalker)
	return ok
}

// FenceFor answers the prefixes a change of a folder must fence on d instead
// of holding the storage's row gate (rowgate.HoldCtx): paths - the folder's
// path and, for a move, its destination's - when the change is a folder (dir)
// moved or trashed object by object (ObjectByObject); nil for every other
// change, which holds the gate as before. Empty paths are left out (a trash's
// destination is the storage's trash, which no scan walks).
func FenceFor(d Driver, dir bool, paths ...string) []string {
	if !dir || d == nil || !ObjectByObject(d) {
		return nil
	}
	var out []string
	for _, p := range paths {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// FenceAt is FenceFor asking d whether paths[0], the change's source, is a
// folder: one Stat, and only on an object store. A Stat that fails answers nil
// (the change holds the gate, as before).
func FenceAt(ctx context.Context, d Driver, paths ...string) []string {
	if len(paths) == 0 || d == nil || !ObjectByObject(d) {
		return nil
	}
	obj, err := d.Stat(ctx, paths[0])
	if err != nil {
		return nil
	}
	return FenceFor(d, obj.Kind == KindDirectory, paths...)
}

// Writer adds upload support.
type Writer interface {
	Write(ctx context.Context, path string, r io.Reader, size int64) error
}

// MimeWriter adds uploads with a declared content type. A driver implements
// it when the backend keeps per-object type metadata that Stat reports as
// Object.Mime (S3's Content-Type, for example). Callers that know the type use
// WriteWithMime; a driver without metadata falls back to Writer.Write.
type MimeWriter interface {
	WriteWithMime(ctx context.Context, path string, r io.Reader, size int64, mime string) error
}

// WriteWithMime writes through w's MimeWriter when it has one; otherwise it
// falls back to Writer.Write.
func WriteWithMime(ctx context.Context, w Writer, path string, r io.Reader, size int64, mime string) error {
	if mw, ok := w.(MimeWriter); ok {
		return mw.WriteWithMime(ctx, path, r, size, mime)
	}
	return w.Write(ctx, path, r, size)
}

// KeepsMime reports whether d's backing store retains the MIME a write
// declared. A file-backed driver answers false: the catalogue's MIME is the
// only place that type lives, so readers fall back to it instead of letting a
// sniff of the bytes replace it. A replicated wrapper answers for its primary.
func KeepsMime(d Driver) bool {
	if k, ok := d.(interface{ KeepsMime() bool }); ok {
		return k.KeepsMime()
	}
	_, ok := d.(MimeWriter)
	return ok
}

// RangeReader adds ranged (partial) reads, so a caller can fetch a byte
// window without pulling the whole object. Implemented only by backends
// that can genuinely start a transfer at an offset — a driver that
// silently returns the object from byte 0 would hand corrupt data to
// http.ServeContent, so leaving this unimplemented is always correct and
// callers must be able to fall back to Read.
//
// Contract:
//
//   - off is an absolute offset from the start of the object and must be
//     >= 0; a negative off is an error (suffix ranges are resolved by the
//     caller, which knows the size).
//   - length < 0 means "to the end of the object". length == 0 yields a
//     reader that is immediately at EOF, without touching the backend.
//   - off at or past EOF is NOT an error: the returned ReadCloser reports
//     io.EOF on the first Read. (S3 answers 416 for that case and the
//     driver maps it back; local/SFTP get it for free.) The caller cannot
//     always know the current size — it may have shrunk since Stat — so a
//     short read is the honest answer, not a failure.
//   - length beyond EOF is clamped by the backend: the reader ends early
//     rather than erroring.
//   - A missing path returns ErrNotFound, exactly like Read.
//
// The returned ReadCloser must be closed by the caller.
type RangeReader interface {
	ReadRange(ctx context.Context, path string, off, length int64) (io.ReadCloser, error)
}

// LocalOpener is implemented by a driver whose files are regular files on
// this machine. OpenLocal returns the file itself, opened read-only through
// the same root, symlink and regular-file checks as Read, so a program filex
// runs (ffmpeg, ghostscript) can be handed the file in place instead of a
// copy of it (issue #114: a 7 GB film copied to /tmp to draw one frame).
// A missing path returns ErrNotFound, exactly like Read.
type LocalOpener interface {
	OpenLocal(ctx context.Context, path string) (*os.File, error)
}

// LimitReadCloser caps rc at n bytes while still closing the underlying
// stream — the shape every RangeReader needs when the backend can start at
// an offset but not stop at one (local seek, SFTP seek, FTP REST). n < 0
// returns rc untouched ("to the end of the object").
func LimitReadCloser(rc io.ReadCloser, n int64) io.ReadCloser {
	if n < 0 {
		return rc
	}
	return limitedReadCloser{Reader: io.LimitReader(rc, n), c: rc}
}

type limitedReadCloser struct {
	io.Reader
	c io.Closer
}

func (l limitedReadCloser) Close() error { return l.c.Close() }

// SeekOpened moves a file just opened for a ranged read to off (nothing to
// do at 0) and closes it when that fails, so a failed open leaves no handle
// behind. The shape the SFTP and SMB drivers share.
func SeekOpened(f interface {
	io.Seeker
	io.Closer
}, off int64) error {
	if off <= 0 {
		return nil
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		_ = f.Close()
		return err
	}
	return nil
}

// ReadAhead gives a file reader its read-ahead: buffer bytes, or less for a
// short ranged read (length > 0), never under 32 KiB. Close closes fr.
func ReadAhead(fr io.ReadCloser, buffer int, length int64) io.ReadCloser {
	size := buffer
	if length > 0 && length < int64(size) {
		size = max(int(length), 32<<10)
	}
	return limitedReadCloser{Reader: bufio.NewReaderSize(fr, size), c: fr}
}

// emptyReadCloser is at EOF immediately — the answer for a zero-length
// window and for an offset at or past EOF.
type emptyReadCloser struct{}

func (emptyReadCloser) Read([]byte) (int, error) { return 0, io.EOF }
func (emptyReadCloser) Close() error             { return nil }

// EmptyReadCloser returns a ReadCloser that is immediately at EOF.
func EmptyReadCloser() io.ReadCloser { return emptyReadCloser{} }

// CloseDriver releases what a driver holds once nothing will use it again -
// a connection (sftp, ftp, smb), or the instance a storage plugin keeps with
// the storage's configuration and credentials in it. Driver does not require
// Close, so this is best effort by contract: a driver without one holds
// nothing worth releasing.
func CloseDriver(d Driver) {
	if c, ok := d.(interface{ Close() error }); ok {
		_ = c.Close()
	}
}

// ErrMoveAcross is a Move that had to copy across a filesystem boundary inside
// a storage (a mount under a local root) and failed. The object is real and its
// move has been attempted whole.
//
// ⚠⚠ A caller that answers a failed folder move by moving what is inside it
// one object at a time, which is what an object-store folder needs, stops here.
// Out of disk space half way through a folder, that walk would put the first
// files in the trash with no row to find them by, and clean up the rest of the
// folder as a marker (issue #133).
var ErrMoveAcross = errors.New("storage: move across filesystems failed")

// Mover renames/moves objects.
type Mover interface {
	Move(ctx context.Context, src, dst string) error
}

// Copier copies objects (server-side if possible).
type Copier interface {
	Copy(ctx context.Context, src, dst string) error
}

// Deleter removes objects (idempotent — no error on missing).
type Deleter interface {
	Delete(ctx context.Context, path string) error
}

// Toucher sets an object's modification time.
//
// This is what carries a file's own timestamp through a transfer instead of
// stamping it with the moment it arrived. rclone, s3fs and the desktop sync all
// send the source mtime alongside the bytes (`x-amz-meta-mtime` over S3); a
// server that drops it reports every synced file as modified-now, and the next
// run copies the lot again.
//
// ⚠ Optional on purpose. An object store has no settable modification time, and
// a driver that accepted one and quietly ignored it would be worse than one that
// does not implement this at all: callers can see the difference between "not
// supported" and "supported and applied", and cannot see the difference between
// "applied" and "pretended".
type Toucher interface {
	SetMtime(ctx context.Context, path string, mtime time.Time) error
}

// Mkdirer creates directories — drivers without a directory concept may
// no-op or persist a placeholder.
type Mkdirer interface {
	Mkdir(ctx context.Context, path string) error
}

// Presigner returns URLs for browser-direct upload/download.
type Presigner interface {
	PresignUpload(ctx context.Context, path string, size int64) (PresignedUpload, error)
	PresignDownload(ctx context.Context, path string, ttl time.Duration) (string, error)
}

// MultipartUploader is implemented by drivers (S3, GCS, Azure) that support
// multipart uploads. partURLs is historical: since 0.54 no caller reads it (the
// presigned browser upload was removed) and a driver may return nil.
type MultipartUploader interface {
	InitMultipart(ctx context.Context, path string, totalSize int64, partCount int) (uploadID string, partURLs []string, err error)
	CompleteMultipart(ctx context.Context, path string, uploadID string, parts []PartCompletion) error
	AbortMultipart(ctx context.Context, path string, uploadID string) error
}

// PartUploader is MultipartUploader plus a SERVER-SIDE part upload.
//
// MultipartUploader on its own only starts, completes and aborts an upload.
// The staged upload path (internal/staging, docs/UPLOADS.md) holds the bytes
// itself and must push them, so it needs a way to send one part from an
// io.Reader and get its ETag back.
//
// ⚠ The part boundaries here are the DRIVER's, not the client's. A client that
// staged 1 MiB chunks must not break an S3 backend, where every non-final part
// has to be at least MinBackendPartSize — so the commit step re-chunks.
type PartUploader interface {
	MultipartUploader
	UploadPart(ctx context.Context, path, uploadID string, partNumber int, r io.Reader, size int64) (etag string, err error)
}

// MinBackendPartSize is the smallest non-final multipart part S3 accepts.
// Anything smaller is rejected with EntityTooSmall at CompleteMultipartUpload
// time — that is, after every byte has already been sent.
const MinBackendPartSize = 5 * 1024 * 1024

// PartCompletion is a finished multipart segment (stored in DB during upload).
type PartCompletion struct {
	PartNumber int
	Etag       string
}

// Watcher streams change events from the backend.
type Watcher interface {
	Subscribe(ctx context.Context) (<-chan Event, error)
}

// ComputeCapabilities introspects a Driver to figure out which optional
// interfaces it implements. Drivers that lie in their static Capabilities()
// are still trumped by reality here.
func ComputeCapabilities(d Driver) Capabilities {
	c := d.Capabilities()
	if _, ok := d.(Writer); ok {
		c.Write = true
	}
	if _, ok := d.(RangeReader); ok {
		c.Range = true
	}
	if _, ok := d.(Mover); ok {
		c.Move = true
	}
	if _, ok := d.(Copier); ok {
		c.Copy = true
	}
	if _, ok := d.(Deleter); ok {
		c.Delete = true
	}
	if _, ok := d.(Mkdirer); ok {
		c.Mkdir = true
	}
	if _, ok := d.(Presigner); ok {
		c.Presign = true
	}
	if _, ok := d.(Watcher); ok {
		c.Watch = true
	}
	return c
}
