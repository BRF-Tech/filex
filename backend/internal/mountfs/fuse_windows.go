//go:build windows

package mountfs

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"sync"
	"time"

	"github.com/winfsp/cgofuse/fuse"

	"github.com/brf-tech/filex/backend/internal/cliclient"
)

// The Windows binding, on WinFsp.
//
// # Why this can exist at all
//
// The obvious objection is CGO: filex ships CGO_ENABLED=0 everywhere, and a
// FUSE binding that needs a C toolchain would end that. cgofuse has a
// **CGO-free path on Windows** (`host_nocgo_windows.go`, build tag
// `!cgo && windows`) which loads `winfsp-x64.dll` at run time with
// syscall.LoadDLL instead of linking it. So `filex mount` on Windows is the
// same single binary as everywhere else.
//
// # Licences, since they decided the design elsewhere
//
//   - cgofuse is MIT.
//   - WinFsp is GPLv3 with a FLOSS exception. filex neither ships nor fetches
//     it — the DLL is loaded from wherever the USER installed it, and the
//     exception covers filex (MIT) in any case. The day filex ships
//     closed-source this is a question again, which is worth knowing now
//     rather than then.
//
// # What is different from Linux
//
//   - No /proc, so a write spool cannot be an unlinked fd with a name. It is a
//     real temp file, removed after the upload (spool_other.go).
//   - The mountpoint may be a DRIVE LETTER (`Z:`) as well as a directory, and
//     a drive letter is what most people want on Windows.
//   - cgofuse's interface is path-based rather than a node tree, which happens
//     to match mountfs.FS exactly — this file is a thin adapter, not a second
//     implementation of the filesystem.

// Mount attaches fsys at mountpoint.
//
// ⚠ `host.Mount` BLOCKS for the life of the mount, so it runs on its own
// goroutine and this waits to see whether it came up. Returning "mounted" for
// something that failed a moment later would hand the user a drive letter that
// is not there.
func Mount(fsys *FS, mountpoint string, debug bool) (*Server, error) {
	impl := &winFS{fs: fsys, handles: map[uint64]*File{}}
	host := fuse.NewFileSystemHost(impl)
	host.SetCapReaddirPlus(true)

	srv := &Server{host: host, mountpoint: mountpoint, done: make(chan struct{})}
	srv.untold = fsys.OnChange(func(c Change) {
		for _, n := range notifications(c) {
			host.Notify(n.path, n.action)
		}
	})

	opts := []string{
		// The label shown next to the drive in Explorer. Without it the mount
		// is an unnamed volume, which tells nobody which of several it is.
		"-o", "volname=filex",
		// The mount belongs to whoever runs it. ⚠ These options say nothing
		// about letter case: a name goes to the server as the program spelled
		// it, and the server answers for the name as the storage holds it.
		"-o", "uid=-1", "-o", "gid=-1",
		// ⚠⚠ WinFsp answers an open with the size it asked for a moment EARLIER,
		// by name, which is a listing's - and by default repeats it for a second
		// to whoever asks. A program that opens a file, takes its size and reads
		// that much would get half of a file somebody has just made longer. With
		// no such second, the size comes from the open file (Getattr), which has
		// asked the server. The timeouts after it are what they were.
		//
		// It also must never be -1: that is what makes Windows keep a file's
		// bytes in its own cache from one open to the next.
		"-o", "FileInfoTimeout=0",
		"-o", "DirInfoTimeout=1000", "-o", "VolumeInfoTimeout=1000", "-o", "EaTimeout=1000",
	}
	if debug {
		opts = append(opts, "-d")
	}

	var why error // read once srv.done is closed
	go func() {
		defer close(srv.done)
		why = winfsp.hosted(func() bool { return host.Mount(mountpoint, opts) })
	}()
	// The caller may attach fsys another way after a failure.
	up := false
	defer func() {
		if !up {
			srv.untold()
		}
	}()

	// Wait for it to be real. WinFsp takes a moment to register the volume,
	// and the honest test is whether the path can be listed.
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-srv.done:
			if why == nil {
				why = ErrMountFailed
			}
			return nil, why
		default:
		}
		if _, err := os.Stat(ensureSlash(mountpoint)); err == nil {
			up = true
			return srv, nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	_ = host.Unmount()
	return nil, ErrMountTimeout
}

// driver is what this process knows about WinFsp.
type driver struct {
	mu   sync.Mutex
	gone error // why it cannot be used, once that is known
}

var winfsp driver

// hosted runs the mount and says why it did not come up, nil when it did and is
// over.
//
// ⚠⚠ cgofuse PANICS where WinFsp is not installed, which is most computers, and
// it does so on the goroutine of the mount: that ends the whole process, before
// the drive could be attached another way.
//
// ⚠⚠ And after a panic it is never asked again in this process. It looks for
// its library once: at the second call it takes a library without the functions
// it needs for a good one, and calls what it did not find. That is no panic but
// an access violation, which Windows reports on the goroutine's own stack, and
// where that has no room left the process ends with "exception dispatched below
// goroutine stack bottom" (windows-2025, 1 of 5 runs). WinFsp that is installed
// meanwhile is found when filex starts again, as before.
func (d *driver) hosted(mount func() bool) (err error) {
	d.mu.Lock()
	gone := d.gone
	d.mu.Unlock()
	if gone != nil {
		return gone
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%w (%v)", ErrNoDriver, r)
			d.mu.Lock()
			d.gone = err
			d.mu.Unlock()
		}
	}()
	if !mount() {
		return ErrMountFailed
	}
	return nil
}

// ensureSlash turns `Z:` into `Z:\` — os.Stat on a bare drive letter asks
// about the CURRENT DIRECTORY of that drive, not its root, which is a
// different question and usually the wrong answer.
func ensureSlash(mountpoint string) string {
	if len(mountpoint) == 2 && mountpoint[1] == ':' {
		return mountpoint + `\`
	}
	return mountpoint
}

// Server is a live mount.
type Server struct {
	host       *fuse.FileSystemHost
	mountpoint string
	done       chan struct{}
	untold     func()
}

// Wait blocks until the filesystem is unmounted.
func (s *Server) Wait() { <-s.done }

// Unmount detaches it.
func (s *Server) Unmount() error {
	if !s.host.Unmount() {
		return ErrUnmountFailed
	}
	s.untold()
	return nil
}

type notification struct {
	path   string
	action uint32
}

// notifications is c as Windows is told of it: Explorer and every program that
// watches a folder hear it as if it had been done on this computer. WinFsp has
// no word for a rename that it did not make itself.
func notifications(c Change) []notification {
	created, removed := uint32(fuse.NOTIFY_CREATE), uint32(fuse.NOTIFY_UNLINK)
	if c.Dir {
		created, removed = fuse.NOTIFY_MKDIR, fuse.NOTIFY_RMDIR
	}
	switch c.Kind {
	case Created:
		return []notification{{c.Path, created}}
	case Removed:
		return []notification{{c.Path, removed}}
	case Renamed:
		return []notification{{c.Path, removed}, {c.To, created}}
	}
	return []notification{{c.Path, fuse.NOTIFY_TRUNCATE | fuse.NOTIFY_UTIME}}
}

// Mountpoint is where it is attached.
func (s *Server) Mountpoint() string { return s.mountpoint }

// ─────────────────────────── the filesystem ───────────────────────────

type winFS struct {
	fuse.FileSystemBase
	fs *FS

	mu      sync.Mutex
	next    uint64
	handles map[uint64]*File
}

func (w *winFS) ctx() context.Context { return context.Background() }

// opener is ctx with the program that makes the call. WinFsp knows it for an
// open and a create, and for nothing else that is asked here.
func (w *winFS) opener() context.Context {
	_, _, pid := fuse.Getcontext()
	return asProcess(w.ctx(), max(pid, 0))
}

// errc turns an error into the negative errno cgofuse expects.
//
// ⚠ The JUDGEMENT of what each error means lives in Classify (errkind.go),
// shared with the Linux binding. Only the vocabulary is here — see the note
// there for why that split matters.
func errc(err error) int {
	switch Classify(err) {
	case ErrNone:
		return 0
	case ErrNotFound:
		return -fuse.ENOENT
	case ErrDenied, ErrEncrypted:
		return -fuse.EACCES
	case ErrExists:
		return -fuse.EEXIST
	case ErrReadOnlyFS:
		return -fuse.EROFS
	case ErrNoSpace:
		return -fuse.ENOSPC
	case ErrTooBig:
		return -fuse.EFBIG
	case ErrBadName:
		return -fuse.EINVAL
	case ErrNameTooLong:
		return -fuse.ENAMETOOLONG
	}
	// ErrStale too: WinFsp has no word for ESTALE.
	return -fuse.EIO
}

func (w *winFS) fill(stat *fuse.Stat_t, st *cliclient.Stat) {
	// ⚠ The permission bits are synthesised from the mount's read-only flag,
	// the same as on Linux and for the same reason: WinFsp maps them onto the
	// read-only file ATTRIBUTE, and Explorer acts on that before any request
	// reaches this process.
	if st.IsDir {
		stat.Mode = fuse.S_IFDIR | 0o755
		if w.fs.ReadOnly() {
			stat.Mode = fuse.S_IFDIR | 0o555
		}
		stat.Nlink = 2
	} else {
		stat.Mode = fuse.S_IFREG | 0o644
		if w.fs.ReadOnly() {
			stat.Mode = fuse.S_IFREG | 0o444
		}
		stat.Nlink = 1
	}
	stat.Size = st.Size
	// ⚠ A stand-in when there is none, rather than leaving it zero. A storage
	// folder has no modification time of its own, and zero renders in Explorer
	// as **01/01/1970** — which reads as a corrupt volume, not as "unknown".
	// The mount's own start time is stable for the life of the mount, which is
	// what matters: a timestamp that moved on every listing would make every
	// client think every folder had just changed.
	when := st.ModTime
	if when.IsZero() {
		when = mountStarted
	}
	t := fuse.NewTimespec(when)
	stat.Mtim, stat.Ctim, stat.Atim, stat.Birthtim = t, t, t, t
}

// mountStarted is fixed at process start; see fill.
var mountStarted = time.Now()

func (w *winFS) Getattr(p string, stat *fuse.Stat_t, fh uint64) int {
	if h := w.get(fh); h != nil {
		w.fill(stat, h.Stat())
		return 0
	}
	st, err := w.fs.Stat(w.ctx(), p)
	if err != nil {
		return errc(err)
	}
	w.fill(stat, st)
	return 0
}

func (w *winFS) Readdir(
	p string,
	fill func(name string, stat *fuse.Stat_t, ofst int64) bool,
	_ int64,
	_ uint64,
) int {
	entries, err := w.fs.ReadDir(w.ctx(), p)
	if err != nil {
		return errc(err)
	}
	// ⚠ "." and ".." are required. Explorer copes without them, but `dir` and
	// a good deal of older software do not, and their absence shows up as an
	// empty folder rather than an error.
	fill(".", nil, 0)
	fill("..", nil, 0)
	for _, e := range entries {
		var stat fuse.Stat_t
		w.fill(&stat, e)
		if !fill(path.Base(e.Name), &stat, 0) {
			break
		}
	}
	return 0
}

// Statfs is the drive's size and free space in Explorer, with the server's
// figures (FS.Space).
func (w *winFS) Statfs(p string, stat *fuse.Statfs_t) int {
	const block = 4096
	stat.Bsize, stat.Frsize = block, block
	stat.Blocks, stat.Bfree, stat.Bavail = w.fs.Space(context.Background(), p).Blocks(block)
	stat.Files, stat.Ffree = 1<<20, 1<<19
	stat.Namemax = 255
	return 0
}

// openFlags says flags in Go's numbers.
//
// ⚠⚠ WinFsp's are the C runtime's, and Go's on Windows are not: O_EXCL, which is
// on every file that is made, is the number Go calls O_APPEND. Handed on as it
// is, a copied file had its pieces put one after the other behind the size the
// copy had set first, and arrived twice as long as it was.
func openFlags(flags int) int {
	out := flags & fuse.O_ACCMODE
	if flags&fuse.O_APPEND != 0 {
		out |= os.O_APPEND
	}
	if flags&fuse.O_TRUNC != 0 {
		out |= os.O_TRUNC
	}
	return out
}

func (w *winFS) Open(p string, flags int) (int, uint64) {
	h, err := w.fs.OpenFile(w.opener(), p, openFlags(flags))
	if err != nil {
		return errc(err), ^uint64(0)
	}
	return 0, w.put(h)
}

// ⚠⚠ WinFsp asks for a new file here without having looked whether there is one:
// "make it, and fail when it is there" (CREATE_NEW) arrives as is, and the
// others only after an open found nothing. LibreOffice asks that way before
// every save; when it was told yes, it had an empty file in the document's
// place, and each save became a conflict copy.
func (w *winFS) Create(p string, flags int, _ uint32) (int, uint64) {
	if _, err := w.fs.Stat(w.ctx(), p); err == nil {
		return -fuse.EEXIST, ^uint64(0)
	} else if Classify(err) != ErrNotFound {
		return errc(err), ^uint64(0)
	}
	h, err := w.fs.CreateFile(w.opener(), p, openFlags(flags)|os.O_RDWR)
	if err != nil {
		return errc(err), ^uint64(0)
	}
	return 0, w.put(h)
}

func (w *winFS) Read(_ string, buff []byte, ofst int64, fh uint64) int {
	h := w.get(fh)
	if h == nil {
		return -fuse.EBADF
	}
	n, err := h.ReadAt(w.ctx(), buff, ofst)
	if err != nil && err != io.EOF {
		return errc(err)
	}
	return n
}

func (w *winFS) Write(_ string, buff []byte, ofst int64, fh uint64) int {
	h := w.get(fh)
	if h == nil {
		return -fuse.EBADF
	}
	n, err := h.WriteAt(w.ctx(), buff, ofst)
	if err != nil {
		return errc(err)
	}
	return n
}

func (w *winFS) Truncate(_ string, size int64, fh uint64) int {
	h := w.get(fh)
	if h == nil {
		return -fuse.EBADF
	}
	return errc(h.Truncate(w.ctx(), size))
}

func (w *winFS) Flush(_ string, fh uint64) int {
	h := w.get(fh)
	if h == nil {
		return 0
	}
	return errc(h.Save(w.ctx()))
}

// Release ends an open file. ⚠ Nobody hears the answer: Windows closes the
// file after CloseHandle has returned, and WinFsp throws the error away. What
// went wrong is said on the mount's own terminal (Config.Notice).
func (w *winFS) Release(_ string, fh uint64) int {
	h := w.take(fh)
	if h == nil {
		return 0
	}
	return errc(h.Close(w.ctx()))
}

func (w *winFS) Mkdir(p string, _ uint32) int {
	if w.fs.ReadOnly() {
		return -fuse.EROFS
	}
	return errc(w.fs.Mkdir(w.ctx(), p))
}

func (w *winFS) Unlink(p string) int {
	if w.fs.ReadOnly() {
		return -fuse.EROFS
	}
	return errc(w.fs.RemoveOnClose(w.ctx(), p))
}

func (w *winFS) Rmdir(p string) int {
	if w.fs.ReadOnly() {
		return -fuse.EROFS
	}
	return errc(w.fs.RemoveOnClose(w.ctx(), p))
}

func (w *winFS) Rename(oldpath, newpath string) int {
	if w.fs.ReadOnly() {
		return -fuse.EROFS
	}
	return errc(w.fs.RenameShown(w.ctx(), oldpath, newpath))
}

// Chmod / Chown / Utimens are accepted and ignored.
//
// ⚠ Accepted, not refused. filex has no POSIX bits to set, and Windows sets
// timestamps and attributes on almost every file it writes — a refusal here
// makes Explorer report "the file could not be copied" for a copy that fully
// succeeded.
func (w *winFS) Chmod(string, uint32) int            { return 0 }
func (w *winFS) Chown(string, uint32, uint32) int    { return 0 }
func (w *winFS) Utimens(string, []fuse.Timespec) int { return 0 }

// ─────────────────────────── handle table ───────────────────────────

func (w *winFS) put(h *File) uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.next++
	id := w.next
	w.handles[id] = h
	return id
}

func (w *winFS) get(fh uint64) *File {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.handles[fh]
}

func (w *winFS) take(fh uint64) *File {
	w.mu.Lock()
	defer w.mu.Unlock()
	h := w.handles[fh]
	delete(w.handles, fh)
	return h
}
