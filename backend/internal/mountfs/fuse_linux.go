//go:build linux

package mountfs

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sys/unix"

	"github.com/brf-tech/filex/backend/internal/cliclient"
)

// The FUSE binding.
//
// ⚠ Linux only, and pure Go on purpose. `hanwen/go-fuse` speaks the kernel
// protocol directly, so `filex mount` stays in the same CGO_ENABLED=0 binary as
// everything else — no compiler, no libfuse, nothing to install beyond a kernel
// that has FUSE (every desktop distribution since ~2005). macOS needs macFUSE
// and Windows needs WinFsp; both are separate installs with their own licences,
// and neither is pretended at here. On those platforms `filex mount` says so
// and points at the folder sync, which is honest and takes a second to read.

// Mount attaches fsys at mountpoint and blocks until it is unmounted.
func Mount(fsys *FS, mountpoint string, debug bool) (*Server, error) {
	root := &node{fs: fsys}
	sec := time.Duration(fsys.cfg.AttrTTL)
	opts := &fs.Options{
		AttrTimeout:  &sec,
		EntryTimeout: &sec,
		MountOptions: fuse.MountOptions{
			// ⚠ The name a user sees in `df` and in their file manager's
			// sidebar. Without it the mount shows up as "fuse", which tells
			// nobody which of several mounts this is.
			FsName: "filex",
			Name:   "filex",
			Debug:  debug,
			// AllowOther is deliberately NOT set. It would let every account on
			// the machine read the mount with this user's credential, and on a
			// shared box that is the whole point of having accounts.
			AllowOther: false,
			// Writes arrive as 128 KiB rather than 4 KiB, which is the
			// difference between one request per block and thirty-two.
			MaxWrite: 1 << 17,
		},
	}
	srv, err := fs.Mount(mountpoint, root, opts)
	if err != nil {
		return nil, err
	}
	return &Server{srv: srv, fs: fsys, mountpoint: mountpoint, untold: fsys.OnChange(root.changed)}, nil
}

// Server is a live mount.
type Server struct {
	srv        *fuse.Server
	fs         *FS
	mountpoint string
	untold     func()
}

// Wait blocks until the filesystem is unmounted.
func (s *Server) Wait() { s.srv.Wait() }

// Unmount detaches it.
//
// ⚠ A mount left behind after the process dies is worse than no mount: every
// `ls` in that directory hangs until somebody runs `fusermount -u` by hand. The
// command that owns this always unmounts on the way out, including on a signal.
//
// ⚠⚠ A program that saves waits in its close until the file is uploaded, and
// until then the kernel calls the mount busy. Giving up on that would end the
// process in the middle of the upload, so it is tried again until nothing is
// on its way any more.
func (s *Server) Unmount() error {
	var sent time.Time // when something was last on its way
	for {
		if s.uploading() {
			sent = time.Now()
		}
		err := s.srv.Unmount()
		if err == nil {
			s.untold()
			return nil
		}
		// The close comes back a moment after its upload is over.
		if time.Since(sent) > unmountAfterUpload {
			return err
		}
		time.Sleep(unmountAgain)
	}
}

const (
	unmountAgain       = 200 * time.Millisecond
	unmountAfterUpload = 2 * time.Second
)

func (s *Server) uploading() bool {
	return slices.ContainsFunc(s.fs.Uploads(), func(u Upload) bool { return u.State == UploadGoing || u.State == UploadQueued })
}

// Mountpoint is where it is attached.
func (s *Server) Mountpoint() string { return s.mountpoint }

// ─────────────────────────── nodes ───────────────────────────

// node is one file or folder of the mounted tree, as the kernel knows it.
//
// ⚠⚠ To the kernel an inode has one size and one set of cached pages, whoever
// has it open. So all the open files of one node are one content (content.go):
// when the file has changed on the server and is opened while a program still
// has the old version open, that open is for another node (Open, Lookup).
type node struct {
	fs.Inode
	fs *FS

	mu sync.Mutex
	// open are the open files, all of them one content.
	open []*File
}

var (
	_ fs.NodeGetattrer = (*node)(nil)
	_ fs.NodeLookuper  = (*node)(nil)
	_ fs.NodeReaddirer = (*node)(nil)
	_ fs.NodeOpener    = (*node)(nil)
	_ fs.NodeCreater   = (*node)(nil)
	_ fs.NodeMkdirer   = (*node)(nil)
	_ fs.NodeUnlinker  = (*node)(nil)
	_ fs.NodeRmdirer   = (*node)(nil)
	_ fs.NodeRenamer   = (*node)(nil)
	_ fs.NodeSetattrer = (*node)(nil)
	_ fs.NodeStatfser  = (*node)(nil)
)

// path is where the node is now: a rename moves it.
func (n *node) path() string { return "/" + n.Path(n.Root()) }

// at is the node of the path p, nil when the kernel has not asked for it. n is
// the root.
func (n *node) at(p string) *node {
	for _, name := range strings.Split(strings.Trim(p, "/"), "/") {
		if name == "" {
			continue
		}
		ch := n.GetChild(name)
		if ch == nil {
			return nil
		}
		known, ok := ch.Operations().(*node)
		if !ok {
			return nil
		}
		n = known
	}
	return n
}

// changed tells the kernel what somebody else did (FS.OnChange). n is the root.
//
// ⚠ A program that watches a folder (inotify) hears nothing of it: Linux makes
// those events out of what programs on this computer do. Whoever looks sees the
// change: `ls`, a size and a new open are right at once, and not only when the
// kernel's own copy has run out (AttrTTL).
//
// ⚠⚠ Nothing drops the pages of a file that is open: it may be an older version
// than the one on the server, and what is not in the kernel any more could not
// be read again. Its name is dropped, and leads to a node of its own then.
//
// ⚠⚠ The tree of nodes is not touched. A program may be opening the very name
// that is told here, and a node taken out of the tree under it has no path: the
// open fails. The kernel lets go of what it does not need by itself.
func (n *node) changed(c Change) {
	drop := func(p string) {
		if dir := n.at(path.Dir(p)); dir != nil {
			_ = dir.NotifyContent(-1, 0)
			_ = dir.NotifyEntry(path.Base(p))
		}
	}
	switch c.Kind {
	case Modified:
		if known := n.at(c.Path); known != nil && known.held() == nil {
			_ = known.NotifyContent(0, 0)
			return
		}
		drop(c.Path)
	case Renamed:
		drop(c.Path)
		drop(c.To)
	default:
		drop(c.Path)
	}
}

func (n *node) child(name string) string { return path.Join(n.path(), name) }

// held is one of the open files, or nil.
func (n *node) held() *File {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.open) == 0 {
		return nil
	}
	return n.open[0]
}

// took adds an open file, unless the node has another content open.
func (n *node) took(h *File) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.open) > 0 && !n.open[0].Shares(h) {
		return false
	}
	n.open = append(n.open, h)
	return true
}

func (n *node) gave(h *File) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.open = slices.DeleteFunc(n.open, func(o *File) bool { return o == h })
}

// anyway is a call that goes on when the program is interrupted.
//
// ⚠ The kernel interrupts a call for ANY signal its program gets - a window
// that was resized, a child that exited, the one the Go runtime sends its own
// threads - and no program expects to be told that a file on a disk could not
// be opened because of it. Passing the interruption on to the request made
// opens and saves fail at random with "input/output error".
func anyway(ctx context.Context) context.Context { return context.WithoutCancel(ctx) }

// modeOf synthesises the permission bits.
//
// ⚠ Same reasoning as every other protocol here: filex has no POSIX bits, the
// kernel ACTS on the ones it is given (it refuses a write to a file it was told
// is read-only before any request reaches this process), and a read-only mount
// that showed writable files would produce failures the user cannot explain.
func (n *node) modeOf(st *cliclient.Stat) uint32 {
	if st.IsDir {
		if n.fs.ReadOnly() {
			return fuse.S_IFDIR | 0o555
		}
		return fuse.S_IFDIR | 0o755
	}
	if n.fs.ReadOnly() {
		return fuse.S_IFREG | 0o444
	}
	return fuse.S_IFREG | 0o644
}

func (n *node) fill(out *fuse.Attr, st *cliclient.Stat) {
	out.Mode = n.modeOf(st)
	out.Size = uint64(st.Size)
	if !st.ModTime.IsZero() {
		t, ns := uint64(st.ModTime.Unix()), uint32(st.ModTime.Nanosecond())
		out.Mtime, out.Ctime, out.Atime = t, t, t
		out.Mtimensec, out.Ctimensec, out.Atimensec = ns, ns, ns
	}
	// The mount belongs to whoever ran the command; there is nobody else to
	// attribute it to, and a foreign uid would make every file unopenable.
	out.Owner.Uid = uint32(os.Getuid())
	out.Owner.Gid = uint32(os.Getgid())
	out.Nlink = 1
	if st.IsDir {
		out.Nlink = 2
	}
}

func (n *node) Getattr(ctx context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if h := n.held(); h != nil {
		n.fill(&out.Attr, h.Stat())
		return 0
	}
	st, err := n.fs.Stat(anyway(ctx), n.path())
	if err != nil {
		return errnoOf(err)
	}
	n.fill(&out.Attr, st)
	return 0
}

func (n *node) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	st, err := n.fs.Stat(anyway(ctx), n.child(name))
	if err != nil {
		return nil, errnoOf(err)
	}
	n.fill(&out.Attr, st)
	mode := uint32(fuse.S_IFREG)
	if st.IsDir {
		mode = fuse.S_IFDIR
	}
	// The node it already has - unless that one is open in another version, or
	// is a file that somebody has given another name since.
	if ch := n.GetChild(name); ch != nil && ch.Mode() == mode {
		if known, ok := ch.Operations().(*node); ok {
			if h := known.held(); h == nil || n.fs.isAt(h, n.child(name), st) {
				return ch, 0
			}
		}
	}
	return n.NewInode(ctx, &node{fs: n.fs}, fs.StableAttr{Mode: mode}), 0
}

func (n *node) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	entries, err := n.fs.ReadDir(anyway(ctx), n.path())
	if err != nil {
		return nil, errnoOf(err)
	}
	out := make([]fuse.DirEntry, 0, len(entries))
	for _, e := range entries {
		mode := uint32(fuse.S_IFREG)
		if e.IsDir {
			mode = fuse.S_IFDIR
		}
		out = append(out, fuse.DirEntry{Name: e.Name, Mode: mode})
	}
	return fs.NewListDirStream(out), 0
}

func (n *node) Mkdir(ctx context.Context, name string, _ uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if err := n.fs.Mkdir(anyway(ctx), n.child(name)); err != nil {
		return nil, errnoOf(err)
	}
	child := &node{fs: n.fs}
	out.Attr.Mode = fuse.S_IFDIR | 0o755
	out.Attr.Owner.Uid = uint32(os.Getuid())
	out.Attr.Owner.Gid = uint32(os.Getgid())
	return n.NewInode(ctx, child, fs.StableAttr{Mode: fuse.S_IFDIR}), 0
}

func (n *node) Unlink(ctx context.Context, name string) syscall.Errno {
	return errnoOf(n.fs.Remove(anyway(ctx), n.child(name)))
}

func (n *node) Rmdir(ctx context.Context, name string) syscall.Errno {
	return errnoOf(n.fs.Remove(anyway(ctx), n.child(name)))
}

func (n *node) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	target, ok := newParent.(*node)
	if !ok {
		return syscall.EXDEV
	}
	from, to := n.child(name), target.child(newName)
	switch flags {
	case 0:
		return errnoOf(n.fs.Rename(anyway(ctx), from, to))
	case unix.RENAME_NOREPLACE:
		return errnoOf(n.fs.RenameNew(anyway(ctx), from, to))
	}
	return syscall.EINVAL // the two names exchanged, which nothing here can do at once
}

// Setattr accepts what it cannot keep.
//
// ⚠ Returning an error here breaks ordinary commands: `cp` chmods, editors
// truncate before writing, and `touch` sets times. filex has no permission bits
// to store and the REST API has no ranged write, so the honest thing is to
// accept the call, report what the file actually is, and let the write path
// decide the content — rather than failing an operation the user's tool
// considers routine.
func (n *node) Setattr(ctx context.Context, fh fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if sz, ok := in.GetSize(); ok {
		if err := n.truncate(anyway(ctx), fh, int64(sz)); err != nil {
			return errnoOf(err)
		}
	}
	return n.Getattr(ctx, fh, out)
}

// Fsync answers fsync(2) on a file and on a folder. What was done in a folder
// is on the server by the time it is answered.
//
// ⚠ Without it the kernel is told "not supported", which vi takes for a save
// that failed (task #532).
func (n *node) Fsync(ctx context.Context, fh fs.FileHandle, _ uint32) syscall.Errno {
	h, ok := fh.(*handle)
	if !ok {
		return 0
	}
	return errnoOf(h.file.Sync(anyway(ctx)))
}

// truncate sets the size through the open file, or - truncate(2), which names
// a path - through one opened for it.
func (n *node) truncate(ctx context.Context, fh fs.FileHandle, size int64) error {
	if h, ok := fh.(*handle); ok && h.file.write {
		return h.file.Truncate(ctx, size)
	}
	h, err := n.fs.OpenFile(ctx, n.path(), os.O_WRONLY)
	if err != nil {
		return err
	}
	return errors.Join(h.Truncate(ctx, size), h.Close(ctx))
}

// Statfs answers `df`, with the server's figures (FS.Space).
func (n *node) Statfs(ctx context.Context, out *fuse.StatfsOut) syscall.Errno {
	const blockSize = 4096
	out.Bsize = blockSize
	out.Frsize = blockSize
	out.Blocks, out.Bfree, out.Bavail = n.fs.Space(anyway(ctx), n.path()).Blocks(blockSize)
	out.Files = 1 << 30
	out.Ffree = 1 << 30
	out.NameLen = 255
	return 0
}

// ─────────────────────────── file handles ───────────────────────────

func (n *node) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	opener := processOf(ctx)
	ctx = asProcess(anyway(ctx), opener)
	h, err := n.fs.OpenFile(ctx, n.path(), int(flags))
	if Classify(err) == ErrNotFound {
		// It has gone since the kernel looked: a temporary file somebody else
		// saves through, say. ESTALE has it look once more, and a program that
		// wants to make a file of that name does so then.
		return nil, 0, syscall.ESTALE
	}
	if err != nil {
		return nil, 0, errnoOf(err)
	}
	if !n.took(h) {
		// A program has the old version open. ESTALE makes the kernel look the
		// name up again and open what it finds then: a node of the new one.
		_ = h.Close(ctx)
		return nil, 0, syscall.ESTALE
	}
	// The size the kernel remembers is a listing's. It reads no further than
	// that, and shows it to the program, so it has to ask again.
	_ = n.NotifyContent(-1, 0)
	// What it reads may come out of the kernel's pages, which another program's
	// reading has filled, and never be asked for here.
	if flags&syscall.O_ACCMODE != syscall.O_WRONLY && flags&syscall.O_TRUNC == 0 {
		h.sees()
	}
	return &handle{node: n, file: h, opener: opener}, 0, 0
}

func (n *node) Create(ctx context.Context, name string, flags uint32, _ uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	opener := processOf(ctx)
	h, err := n.fs.CreateFile(asProcess(anyway(ctx), opener), n.child(name), int(flags))
	if err != nil {
		return nil, nil, 0, errnoOf(err)
	}
	child := &node{fs: n.fs, open: []*File{h}}
	n.fill(&out.Attr, h.Stat())
	inode := n.NewInode(ctx, child, fs.StableAttr{Mode: fuse.S_IFREG})
	return inode, &handle{node: child, file: h, opener: opener}, 0, 0
}

// handle is one open file (File), as the kernel holds it.
type handle struct {
	node *node
	file *File
	// opener is the process that opened it, 0 when that is not known.
	opener int
}

var (
	_ fs.FileReader   = (*handle)(nil)
	_ fs.FileWriter   = (*handle)(nil)
	_ fs.FileReleaser = (*handle)(nil)
	_ fs.FileFlusher  = (*handle)(nil)
)

func (h *handle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	was := h.file.Generation()
	n, err := h.file.ReadAt(anyway(ctx), dest, off)
	if h.file.Generation() != was {
		_ = h.node.NotifyContent(-1, 0) // another size than Open said
	}
	if err != nil && err != io.EOF {
		return nil, errnoOf(err)
	}
	return fuse.ReadResultData(dest[:n]), 0
}

func (h *handle) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	n, err := h.file.WriteAt(anyway(ctx), data, off)
	if err != nil {
		return 0, errnoOf(err)
	}
	return uint32(n), 0
}

// Flush runs on close(2), where the upload happens and where its answer still
// reaches the program.
//
// ⚠ On EVERY close of every copy of the descriptor, and a shell script that
// writes to `exec >log` hands one to each command it runs. Those closes are not
// the end of anything, and uploading the file after each command would leave
// the server a version per line. The process that opened the file says when it
// is done; failing that, Release does.
func (h *handle) Flush(ctx context.Context) syscall.Errno {
	if who := processOf(ctx); who != 0 && h.opener != 0 && who != h.opener {
		return 0
	}
	return errnoOf(h.file.Save(anyway(ctx)))
}

// Release runs when the last reference goes.
func (h *handle) Release(ctx context.Context) syscall.Errno {
	h.node.gave(h.file)
	return errnoOf(h.file.Close(anyway(ctx)))
}

// processOf is the process a call came from. The kernel names the thread, and
// a program may well open and close a file in two.
func processOf(ctx context.Context) int {
	c, ok := fuse.FromContext(ctx)
	if !ok || c.Pid == 0 {
		return 0
	}
	status, err := os.ReadFile("/proc/" + strconv.Itoa(int(c.Pid)) + "/status")
	if err != nil {
		return 0
	}
	_, rest, _ := strings.Cut(string(status), "\nTgid:")
	line, _, _ := strings.Cut(rest, "\n")
	pid, _ := strconv.Atoi(strings.TrimSpace(line))
	return pid
}

// errnoOf turns an error into the Linux errno the kernel expects.
//
// ⚠ The mapping matters more than it looks: a client behaves completely
// differently on ENOENT (create it) than on EACCES (tell the user) or EIO
// (retry, then give up). Collapsing everything to EIO makes a permission
// problem look like a broken disk.
//
// ⚠ The JUDGEMENT of what each error means lives in Classify (errkind.go),
// shared with the Windows binding. Only the vocabulary is here: two copies of
// "is this out-of-space or permission-denied?" would drift, and the drift
// would show as one platform reporting a quota rejection as a generic I/O
// error while the other got it right.
func errnoOf(err error) syscall.Errno {
	switch Classify(err) {
	case ErrNone:
		return 0
	case ErrNotFound:
		return syscall.ENOENT
	case ErrDenied, ErrEncrypted:
		return syscall.EACCES
	case ErrExists:
		return syscall.EEXIST
	case ErrReadOnlyFS:
		return syscall.EROFS
	case ErrNoSpace:
		return syscall.ENOSPC
	case ErrTooBig:
		return syscall.EFBIG
	case ErrBadName:
		return syscall.EINVAL
	case ErrNameTooLong:
		return syscall.ENAMETOOLONG
	case ErrStale:
		return syscall.ESTALE
	}
	return syscall.EIO
}
