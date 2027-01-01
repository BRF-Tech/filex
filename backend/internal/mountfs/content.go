package mountfs

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/oslitter"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/unsaved"
)

// What an open file holds.
//
// ⚠⚠ One open file is ONE version of the remote file, from its open to its
// close. Every open asks the server which version it holds now (one small
// request, and the listing cache is not trusted for it), and every byte read
// through that open comes from that version or the read fails. That is the
// promise network file systems call close-to-open: what one computer saved and
// closed is what the next open reads, anywhere. Issue #195 is what happens
// without it: blocks of the old file served for hours, the new file's size
// around the old file's bytes, and an edit of those bytes uploaded over
// somebody else's save.
//
// All open files of one version share one content: what a program writes is
// what another one reading the same file through this mount sees. When the
// server's file has changed, a new open gets a content of its own and the
// files that are open keep theirs.
//
// Writes go to a local copy (the spool), because the REST API takes a whole
// file: there is no ranged write on the wire, and a partial upload committed
// under the real name would replace a good file with a torn one. The copy is
// made at the first write, so a program that opens for writing and changes
// nothing costs nothing, and one that empties the file first does not fetch
// the bytes it throws away. save.go puts it back on the server.

// errStale is a file that can no longer be read or saved as it was opened: the
// server has another version of it. ESTALE, where there is one.
var errStale = errors.New("mountfs: the file changed on the server since it was opened")

// errAgain is internal: the version moved under a read nobody has seen yet.
var errAgain = errors.New("mountfs: read again")

type content struct {
	fs *FS

	// wr is held by whoever changes the spool, and by a save for as long as it
	// reads it. It is never waited for while mu or FS.openMu is held.
	wr sync.Mutex

	mu   sync.Mutex
	path string // where in the mount it is saved
	ver  cliclient.FileVersion
	// there: ver is on the server under path. Not so for a file made here and
	// not uploaded yet.
	there bool
	// unreadable is the refusal every read gets: the account may see the file
	// but not download it.
	unreadable error
	size       int64
	// key is ver's blocks in the cache. settled: ver names its content for
	// good, so the next open may have them too.
	key     string
	settled bool
	// gen counts the versions this content has been. It moves only while
	// nothing of it has been seen (served).
	gen    int
	served bool

	spool *spool
	// baseSum is ver's digest, when the whole of it went through here.
	baseSum []byte
	// now is ver, for the programs that read it to remember (replace.go).
	now   *reading
	dirty bool // the spool is newer than the server
	// writers are the programs that wrote since the last save.
	writers map[int]struct{}
	// ending counts the saves and closes that have not uploaded what they have
	// to yet, ended says when one has. sent is when the last upload began.
	ending  int
	ended   *sync.Cond
	sent    time.Time
	touched time.Time
	// writing counts the open files that may write. born is when the file was
	// made here, zero for one that was there before.
	writing int
	born    time.Time
	gone    bool  // deleted through this mount: never saved again
	failed  error // the last save's

	refs int
	// waiting: every program has closed it, and it is saved once its folder is
	// unlocked again (locked.go). kept is the copy of it on this disk.
	waiting bool
	kept    string
	// item is what is written down of it for after a crash (journal.go), nil
	// when there is nothing to lose. leave: the spool stays on the disk for it.
	item  *unsaved.Item
	leave bool
	// meant is the document it is a new copy of.
	meant string
	// sending: an upload of it runs, and up of its bytes are on their way.
	sending bool
	up      atomic.Int64
	// looked is when the server was last asked about it (events.go).
	looked time.Time
	// placed counts the open files that write at offsets of their own, which
	// they may have worked out from the size they were told.
	placed int
}

// File is one open file.
type File struct {
	c *content
	// own is a file of the system's own instead (litter.go), and c is nil.
	own    *oslitter.File
	write  bool
	append bool
	closed atomic.Bool

	// by is the program that opened it, seen the version it was given, and
	// basis the ledger's note of that (replace.go).
	by     int
	seen   atomic.Pointer[reading]
	seeing sync.Mutex
	basis  *basis
}

const writeFlags = os.O_WRONLY | os.O_RDWR | os.O_APPEND | os.O_TRUNC

// OpenFile opens the file at p. flags are os.O_*.
func (f *FS) OpenFile(ctx context.Context, p string, flags int) (_ *File, err error) {
	defer func() { f.sayLocked(err) }()
	write := flags&writeFlags != 0
	if write && f.cfg.ReadOnly {
		return nil, errReadOnly
	}
	if f.littered(p) != nil {
		return f.openLitter(p, flags), nil
	}
	if write {
		if err := f.mayWrite(ctx, p); err != nil {
			return nil, err
		}
		// Before the version is asked: what the one who had it saved last has to
		// be in it.
		if err := f.locks.take(ctx, normalize(p)); err != nil {
			return nil, err
		}
	}
	// What this mount has not uploaded yet is newer than anything the server
	// could say about the file.
	by := processIn(ctx)
	h := f.attach(p, flags, by, nil, nil)
	if h == nil {
		remote, _ := f.remoteOf(p)
		rev := f.revision() // before the question (putAttr)
		ver, unreadable, err := f.version(ctx, remote)
		if err != nil {
			if Classify(err) == ErrNotFound {
				f.Forget(p)
			}
			return nil, err
		}
		f.putAttr(rev, p, statOf(p, ver), nil)
		h = f.attach(p, flags, by, &ver, unreadable)
	}
	if flags&os.O_TRUNC != 0 {
		if err := h.Truncate(ctx, 0); err != nil {
			_ = h.Close(ctx)
			return nil, err
		}
	}
	return h, nil
}

// CreateFile makes a file at p, which nothing was at a moment ago. It reaches
// the server when it is closed, empty or not.
func (f *FS) CreateFile(ctx context.Context, p string, flags int) (_ *File, err error) {
	defer func() { f.sayLocked(err) }()
	if f.cfg.ReadOnly {
		return nil, errReadOnly
	}
	if oslitter.Is(p) {
		return f.openLitter(p, flags|os.O_RDWR), nil
	}
	if f.isRoot(p) || f.isRoot(path.Dir(normalize(p))) {
		return nil, os.ErrPermission
	}
	if err := f.mayWrite(ctx, p); err != nil {
		return nil, err
	}
	by := processIn(ctx)
	if h := f.attach(p, flags, by, nil, nil); h != nil {
		return h, nil
	}
	if err := f.creating(ctx, normalize(p), by); err != nil {
		return nil, err
	}
	sp, err := f.newSpool(p)
	if err != nil {
		return nil, err
	}
	f.ledger.create(normalize(p), by)
	c := &content{fs: f, path: normalize(p), spool: sp, dirty: true, touched: time.Now(), born: time.Now()}
	f.openMu.Lock()
	defer f.openMu.Unlock()
	return f.register(c, flags, by), nil
}

// attach opens p over what this mount already has open: bytes not uploaded
// yet, or ver when that is the version. With a ver it always succeeds.
func (f *FS) attach(p string, flags, by int, ver *cliclient.FileVersion, unreadable error) *File {
	f.openMu.Lock()
	defer f.openMu.Unlock()
	if c := f.current[normalize(p)]; c != nil && c.takes(ver) {
		return c.open(flags, by)
	}
	if ver == nil {
		return nil
	}
	c := &content{fs: f, path: normalize(p), there: true, unreadable: unreadable}
	c.become(*ver)
	return f.register(c, flags, by)
}

// register makes c what an open of its path gets. The caller holds openMu.
func (f *FS) register(c *content, flags, by int) *File {
	c.ended, c.looked = sync.NewCond(&c.mu), time.Now()
	f.current[c.path] = c
	f.open[c] = struct{}{}
	return c.open(flags, by)
}

func (c *content) open(flags, by int) *File {
	h := &File{c: c, by: by, write: flags&writeFlags != 0, append: flags&os.O_APPEND != 0}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refs++
	c.waiting = false
	if h.write {
		c.writing++
	}
	if h.write && !h.append {
		c.placed++
	}
	return h
}

// takes reports whether a new open of the path may share c.
func (c *content) takes(ver *cliclient.FileVersion) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dirty || !c.there {
		return true
	}
	if ver == nil || !c.ver.Same(*ver) {
		return false
	}
	if !c.settled {
		c.become(*ver) // the blocks read so far may be another save's
	} else if c.ver.Transfer != "" {
		c.ver = *ver // perhaps it has arrived, and has its own date now
	}
	return true
}

// become sets the version. The caller holds mu, or is c's only holder.
func (c *content) become(ver cliclient.FileVersion) {
	if !c.settled && c.key != "" {
		c.fs.blocks.drop(c.key)
	}
	remote, _ := c.fs.remoteOf(c.path)
	c.ver, c.settled, c.now = ver, ver.Settled(), &reading{ver: ver}
	if c.spool == nil {
		c.size = ver.Size
	}
	c.key = remote + "\x00" + ver.String()
	if !c.settled {
		c.key += fmt.Sprintf("\x00%d", c.fs.nonce.Add(1))
	}
}

// version asks what the server holds at remote. An account that may see a file
// but not download it is answered by the listing, and unreadable is the
// refusal.
func (f *FS) version(ctx context.Context, remote string) (ver cliclient.FileVersion, unreadable, err error) {
	ver, err = f.cfg.Client.Version(ctx, remote)
	if _, locked := lockedFolder(err); locked || Classify(err) != ErrDenied {
		return ver, nil, err
	}
	st, serr := f.cfg.Client.StatPath(ctx, remote)
	if serr != nil || st.IsDir {
		return ver, nil, err
	}
	return st.Version(), err, nil
}

func statOf(p string, ver cliclient.FileVersion) *cliclient.Stat {
	return &cliclient.Stat{Name: path.Base(normalize(p)), Size: ver.Size, Stored: ver.Stored, ModTime: ver.ModTime}
}

func (c *content) stat() *cliclient.Stat {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := &cliclient.Stat{Name: path.Base(c.path), Size: c.size, ModTime: c.ver.ModTime}
	if c.dirty || !c.there {
		st.ModTime = c.touched
	}
	return st
}

// unsaved is the metadata of a file this mount has changed and not uploaded
// yet, or nil.
//
// ⚠⚠ Without it, creating a file FAILS on Windows. A write lands on the server
// only when the file is closed, so between Create and Release the path does not
// exist remotely - and WinFsp asks about it immediately, unlike Linux where
// go-fuse takes the attributes from the Create reply. The server answers 404
// and the write the user just made appears to fail. Measured 2026-08-17: every
// `Out-File` onto the mount.
func (f *FS) unsaved(p string) *cliclient.Stat {
	f.openMu.Lock()
	c := f.current[normalize(p)]
	f.openMu.Unlock()
	if c == nil {
		return nil
	}
	c.mu.Lock()
	newer := c.dirty || !c.there
	c.mu.Unlock()
	if !newer {
		return nil
	}
	return c.stat()
}

// withUnsaved is the listing of dir with what this mount has not uploaded yet.
//
// ⚠ Windows answers "is it there" from the last listing. A file that takes
// minutes to upload was missing in it, and so the program that had just written
// it did not find it.
func (f *FS) withUnsaved(dir string, list []*cliclient.Stat) []*cliclient.Stat {
	dir = normalize(dir)
	own := map[string]*cliclient.Stat{}
	f.openMu.Lock()
	var in []*content
	for p, c := range f.current {
		if p != dir && path.Dir(p) == dir {
			in = append(in, c)
		}
	}
	f.openMu.Unlock()
	for _, c := range in {
		c.mu.Lock()
		newer := (c.dirty || !c.there) && !c.gone
		c.mu.Unlock()
		if st := c.stat(); newer {
			own[st.Name] = st
		}
	}
	if len(own) == 0 {
		return list
	}
	out := make([]*cliclient.Stat, 0, len(list)+len(own))
	for _, st := range list {
		if mine := own[st.Name]; mine != nil {
			st = mine
			delete(own, st.Name)
		}
		out = append(out, st)
	}
	for _, st := range own {
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Stat is the file as this open sees it.
func (h *File) Stat() *cliclient.Stat {
	if h.own != nil {
		i, _ := h.own.Stat()
		return litterStat(i.(oslitter.Info))
	}
	return h.c.stat()
}

// Is reports whether the file its path shows now, st, is the one open here.
func (h *File) Is(st *cliclient.Stat) bool {
	if h.own != nil {
		here := h.Stat()
		return here.Size == st.Size && here.ModTime.Equal(st.ModTime)
	}
	c := h.c
	c.mu.Lock()
	newer, p := c.dirty || !c.there, c.path
	c.mu.Unlock()
	if newer {
		c.fs.openMu.Lock()
		defer c.fs.openMu.Unlock()
		return c.fs.current[p] == c
	}
	here := c.stat()
	return here.Size == st.Size && here.ModTime.Equal(st.ModTime)
}

// Shares reports whether two open files are one content: the same version,
// and each other's writes.
func (h *File) Shares(other *File) bool {
	if other == nil || (h.own != nil) != (other.own != nil) {
		return false
	}
	if h.own != nil {
		return h.own.Same(other.own)
	}
	return h.c == other.c
}

// Generation moves when the file turned out to be a newer version than the
// open was told, before anything of it was read.
func (h *File) Generation() int {
	if h.own != nil {
		return 0
	}
	h.c.mu.Lock()
	defer h.c.mu.Unlock()
	return h.c.gen
}

// ─────────────────────────── reading ───────────────────────────

// ReadAt fills dst from off. Fewer bytes than asked for means the end of the
// file and nothing else: a file system that answers short is believed.
func (h *File) ReadAt(ctx context.Context, dst []byte, off int64) (int, error) {
	if h.own != nil {
		n, err := h.own.ReadAt(dst, off)
		if n > 0 && errors.Is(err, io.EOF) {
			err = nil
		}
		return n, err
	}
	c := h.c
	for range 5 {
		c.mu.Lock()
		size, sp, gen := c.size, c.spool, c.gen
		c.mu.Unlock()
		if off >= size {
			return 0, io.EOF
		}
		dst := dst[:min(int64(len(dst)), size-off)]
		if sp != nil {
			n, err := sp.ReadAt(dst, off)
			if n > 0 && errors.Is(err, io.EOF) {
				err = nil // somebody has just made it shorter
			}
			h.sees()
			return n, err
		}
		err := c.readBlocks(ctx, gen, dst, off, true)
		if errors.Is(err, errAgain) {
			continue
		}
		if err != nil {
			return 0, err
		}
		h.sees()
		return len(dst), nil
	}
	return 0, errStale
}

// readBlocks fills dst from off out of the version gen. show: what it reads is
// handed to the program, so the version is fixed from here on.
func (c *content) readBlocks(ctx context.Context, gen int, dst []byte, off int64, show bool) error {
	c.mu.Lock()
	at := blockOf{key: c.key, of: c.ver}
	at.remote, _ = c.fs.remoteOf(c.path)
	now, rev := c.now, c.fs.revision()
	refused, moved := c.unreadable, c.gen != gen
	c.mu.Unlock()
	if refused != nil {
		return refused
	}
	if moved {
		return errAgain
	}
	bs := c.fs.cfg.BlockSize
	for n := 0; n < len(dst); {
		pos := off + int64(n)
		data, err := c.fs.block(ctx, at, pos/bs)
		var changed *cliclient.VersionChangedError
		switch {
		case errors.As(err, &changed):
			if c.moveTo(gen, rev, changed.Now) {
				return errAgain
			}
			return errStale
		case Classify(err) == ErrNotFound:
			return errStale // deleted under the open file
		case err != nil:
			return err
		}
		now.saw(pos/bs, data)
		n += copy(dst[n:], data[pos%bs:])
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return errAgain
	}
	if show {
		c.served = true
	}
	return nil
}

// moveTo makes c the server's new version, if nobody can tell: the file
// changed between its open and the first read of it. It reports whether the
// read should start over. rev is from before the read (putAttr).
func (c *content) moveTo(gen int, rev uint64, now cliclient.FileVersion) bool {
	c.mu.Lock()
	if c.gen != gen || c.spool != nil {
		c.mu.Unlock()
		return true
	}
	if c.served || c.placed > 0 {
		c.mu.Unlock()
		return false
	}
	c.gen++
	c.become(now)
	p := c.path
	c.mu.Unlock()
	c.fs.putAttr(rev, p, statOf(p, now), nil)
	return true
}

// ─────────────────────────── writing ───────────────────────────

// WriteAt writes data at off - at the end, for a file opened to append.
func (h *File) WriteAt(ctx context.Context, data []byte, off int64) (int, error) {
	if !h.write {
		return 0, os.ErrPermission
	}
	if h.own != nil {
		if h.append {
			off = h.Stat().Size
		}
		return h.own.WriteAt(data, off)
	}
	c := h.c
	c.wr.Lock()
	defer c.wr.Unlock()
	if err := c.startSpool(ctx, -1); err != nil {
		return 0, err
	}
	c.mu.Lock()
	sp, size, p := c.spool, c.size, c.path
	c.mu.Unlock()
	if size == 0 {
		c.fs.ledger.begins(p, h.by, false)
	}
	if h.append {
		off = size
	}
	if off+int64(len(data)) > c.fs.cfg.MaxSpool {
		return 0, ErrTooLarge
	}
	c.writes()
	n, err := sp.WriteAt(data, off)
	if n > 0 {
		c.changed(max(size, off+int64(n)), h.by)
	}
	return n, err
}

// Truncate makes the file size bytes long.
func (h *File) Truncate(ctx context.Context, size int64) error {
	if !h.write {
		return os.ErrPermission
	}
	if h.own != nil {
		return h.own.Truncate(size)
	}
	c := h.c
	if size > c.fs.cfg.MaxSpool {
		return ErrTooLarge
	}
	c.wr.Lock()
	defer c.wr.Unlock()
	c.mu.Lock()
	had, p := c.size, c.path
	c.mu.Unlock()
	if size == 0 {
		// What was there is gone, and all of the file is new from here on: a
		// temporary name left by an earlier save is used again this way.
		c.fs.ledger.begins(p, h.by, true)
	}
	if size == had {
		return nil
	}
	if err := c.startSpool(ctx, size); err != nil {
		return err
	}
	c.writes()
	if err := c.spool.Truncate(size); err != nil {
		return err
	}
	c.changed(size, h.by)
	return nil
}

func (c *content) changed(size int64, by int) {
	c.mu.Lock()
	first, p := len(c.writers) == 0, c.path
	if first {
		c.writers = map[int]struct{}{}
	}
	c.writers[by] = struct{}{}
	c.size, c.dirty, c.touched = size, true, time.Now()
	c.mu.Unlock()
	if first {
		c.fs.ledger.wrote(p)
	}
}

// startSpool makes the local copy, holding the file's first keep bytes (-1:
// all of it). The caller holds wr.
//
// ⚠ The existing bytes have to be here before the first write: an editor that
// opens a file, changes one line and writes only that region would otherwise
// commit a file containing just that region. And they have to be ONE
// version's, all of them, or the write fails: a copy that is short or mixed is
// a torn file as soon as it is uploaded.
func (c *content) startSpool(ctx context.Context, keep int64) error {
	for range 3 {
		c.mu.Lock()
		ready, size, gen, p := c.spool != nil, c.size, c.gen, c.path
		c.mu.Unlock()
		if ready {
			return nil
		}
		whole := keep < 0 || keep >= size
		if !whole {
			size = keep
		}
		if size > c.fs.cfg.MaxSpool {
			return ErrTooLarge
		}
		sp, err := c.fs.newSpool(p)
		if err != nil {
			return err
		}
		sum := sha256.New()
		err = c.copyTo(ctx, gen, io.MultiWriter(io.NewOffsetWriter(sp, 0), sum), size)
		if err == nil {
			c.mu.Lock()
			c.spool, c.size = sp, size
			if whole {
				c.baseSum = sum.Sum(nil)
			}
			c.mu.Unlock()
			return nil
		}
		sp.discard()
		if !errors.Is(err, errAgain) {
			return err
		}
	}
	return errStale
}

func (c *content) copyTo(ctx context.Context, gen int, w io.Writer, size int64) error {
	buf := make([]byte, min(size, 1<<20))
	for off := int64(0); off < size; {
		piece := buf[:min(int64(len(buf)), size-off)]
		if err := c.readBlocks(ctx, gen, piece, off, false); err != nil {
			return err
		}
		if _, err := w.Write(piece); err != nil {
			return err
		}
		off += int64(len(piece))
	}
	return nil
}

func (s *spool) sum(h hash.Hash, size int64) ([]byte, error) {
	if _, err := io.Copy(h, io.NewSectionReader(s, 0, size)); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// ─────────────────────────── the open files ───────────────────────────

// Save uploads what has been written, if anything has. It runs on close(2),
// so that a program which closes the file and immediately reads it back, here
// or on another computer, reads its own bytes.
//
// A file emptied and not written to yet is left to Close: `echo x > file`
// closes a copy of the file it has just emptied before it writes a byte, and
// everybody else would be given the empty file for a moment, and keep it in the
// file's history for good.
func (h *File) Save(ctx context.Context) error {
	if !h.write || h.own != nil {
		return nil
	}
	c := h.c
	defer c.ends()()
	c.wr.Lock()
	defer c.wr.Unlock()
	c.mu.Lock()
	empty := c.size == 0
	c.mu.Unlock()
	if empty {
		return nil
	}
	return c.save(ctx)
}

// Sync is fsync(2): the program goes on only when its bytes are on the server,
// or hears why they are not.
//
// ⚠ Not for the swap file vi keeps beside the document it edits: it syncs that
// every few seconds of typing, and each one would be a version on the server.
// That file goes up when it is closed, if it is still there.
func (h *File) Sync(ctx context.Context) error {
	h.c.mu.Lock()
	name := path.Base(h.c.path)
	h.c.mu.Unlock()
	if swapFile(name) {
		return nil
	}
	return h.Save(ctx)
}

// swapFile: `.plan.txt.swp`, and .swo, .swn and so on for a further vi.
func swapFile(name string) bool {
	ext := path.Ext(name)
	return strings.HasPrefix(name, ".") && len(ext) == 4 && strings.HasPrefix(ext, ".sw")
}

// ends counts one save or close in, until the function it answers is called.
func (c *content) ends() (done func()) {
	c.mu.Lock()
	c.ending++
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		c.ending--
		c.ended.Broadcast()
		c.mu.Unlock()
	}
}

// Close ends the open file, uploading what is not uploaded yet. Bytes that
// cannot be uploaded are kept on this computer (keep).
func (h *File) Close(ctx context.Context) error {
	if h.closed.Swap(true) || h.own != nil {
		return nil
	}
	h.forgets()
	c, f := h.c, h.c.fs
	var err error
	if h.write || c.alone() {
		done := c.ends()
		c.wr.Lock()
		err = c.save(ctx)
		c.wr.Unlock()
		done()
	}

	f.openMu.Lock()
	c.mu.Lock()
	c.refs--
	if h.write {
		c.writing--
	}
	if h.write && !h.append {
		c.placed--
	}
	last := c.refs == 0
	if _, locked := lockedFolder(err); last && locked && c.dirty && !c.gone && c.spool.folder != nil {
		c.waiting = true
		c.mu.Unlock()
		f.openMu.Unlock()
		f.waits(c, err)
		return err
	}
	if last {
		delete(f.open, c)
		if f.current[c.path] == c {
			delete(f.current, c.path)
		}
	}
	// A delete that met this file open may still be marking it gone; nothing
	// else reaches it from here on.
	lost := last && c.dirty && !c.gone
	if lost {
		c.gone = true
	}
	c.mu.Unlock()
	f.openMu.Unlock()
	if !last {
		return err
	}
	if lost {
		c.keep()
	}
	c.discard()
	return err
}

// dropKept deletes the copy the person was told of. The caller holds mu.
func (c *content) dropKept() {
	if c.kept != "" {
		_ = os.RemoveAll(c.kept)
		c.kept = ""
	}
}

// discard gives up what c has on this computer. Nothing reaches it any more.
func (c *content) discard() {
	if !c.settled {
		c.fs.blocks.drop(c.key)
	}
	if c.spool != nil && !c.leave {
		c.unrecord() // saved, or deleted; what is kept has let go of its item
		c.spool.discard()
	}
	c.mu.Lock()
	c.dropKept()
	c.mu.Unlock()
}

func (c *content) alone() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.refs == 1
}

// within reports whether p is dir or something in it.
func within(p, dir string) bool {
	return p == dir || dir == "/" || strings.HasPrefix(p, dir+"/")
}

// hold stops every write and save of the open files at p and under it, until
// release. The caller holds moving, the one lock under which more than one of
// them is ever held.
func (f *FS) hold(p string) (held []*content, release func()) {
	p = normalize(p)
	f.openMu.Lock()
	for c := range f.open {
		c.mu.Lock()
		if within(c.path, p) && !c.gone {
			held = append(held, c)
		}
		c.mu.Unlock()
	}
	f.openMu.Unlock()
	for _, c := range held {
		c.wr.Lock()
	}
	return held, func() {
		for _, c := range held {
			c.wr.Unlock()
		}
	}
}

// Uploading is a file whose upload has not ended by the time the caller had.
type Uploading struct{ Path string }

func (e *Uploading) Error() string { return e.Path + " is still being uploaded" }

// Settle waits for the uploads a rename or a delete of p waits for, for a
// caller that has to answer by a time. The error is *Uploading when ctx ended
// first, or that somebody else has p, or to when that is a name, locked.
func (f *FS) Settle(ctx context.Context, p, to string) error {
	p = normalize(p)
	if f.littered(p) != nil {
		return nil
	}
	if to != "" {
		for q, what := range map[string]string{p: "renamed", normalize(to): "replaced"} {
			if err := f.locks.guard(context.WithoutCancel(ctx), q, what); err != nil {
				return err
			}
		}
	}
	return f.finish(ctx, p, true)
}

// Arrive uploads what the file at p still has to, and answers whether it is on
// the server.
func (f *FS) Arrive(ctx context.Context, p string) error {
	p = normalize(p)
	f.openMu.Lock()
	c := f.current[p]
	f.openMu.Unlock()
	if c != nil {
		done := c.ends()
		c.wr.Lock()
		err := c.save(ctx)
		c.wr.Unlock()
		done()
		if err != nil {
			return err
		}
	}
	remote, _ := f.remoteOf(p) // and not what a listing said a moment ago
	_, err := f.cfg.Client.StatPath(ctx, remote)
	return err
}

// Tell has the person at this computer read the text server.mount.<code>.
func (f *FS) Tell(code string, vars srvtext.Vars) {
	f.notice(srvtext.Text(f.cfg.Lang, "server.mount."+code, vars))
}

// finish waits until the closed files its programs made for the document p are
// on the server.
//
// ⚠ Windows closes a file after CloseHandle has returned, so a program renames
// the document out of the way while its new copy is still being uploaded, by
// the Flush that comes before the Release (Save) or by the Release (Close).
// Without the wait the document would have no name on the server for as long as
// that takes, and the server joins the steps of a save only when they come
// within two minutes (protocolsync.ReplaceWindow). The caller does not hold
// moving.
//
// own: also for the uploads of p and of what is in it. An error is ctx's end,
// and the uploads go on.
func (f *FS) finish(ctx context.Context, p string, own bool) error {
	f.openMu.Lock()
	var uploads []*content
	for c := range f.open {
		c.mu.Lock()
		beside := c.path != p && path.Dir(c.path) == path.Dir(p) && f.ledger.madeFor(c.path, p)
		if c.ending > 0 && (beside || (own && within(c.path, p))) {
			uploads = append(uploads, c)
		}
		c.mu.Unlock()
	}
	f.openMu.Unlock()
	for _, c := range uploads {
		stop := context.AfterFunc(ctx, func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.ended.Broadcast()
		})
		c.mu.Lock()
		for c.ending > 0 && ctx.Err() == nil {
			c.ended.Wait()
		}
		late, at := c.ending > 0, c.path
		c.mu.Unlock()
		stop()
		if late {
			return &Uploading{at}
		}
	}
	return nil
}

// forgetOpen is a delete: the open files keep what they have and are never
// saved again.
func (f *FS) forgetOpen(held []*content) {
	f.openMu.Lock()
	for _, c := range held {
		c.mu.Lock()
		c.gone = true
		if f.current[c.path] == c {
			delete(f.current, c.path)
		}
		c.mu.Unlock()
	}
	f.openMu.Unlock()
	for _, c := range held {
		c.unrecord()
	}
}

// moveOpen is a rename: the open files go on under the new name.
func (f *FS) moveOpen(from, to string) {
	from, to = normalize(from), normalize(to)
	f.moveIDs(from, to)
	var renamed []*content
	defer func() {
		for _, c := range renamed {
			c.moved()
		}
	}()
	f.openMu.Lock()
	defer f.openMu.Unlock()
	for c := range f.open {
		c.mu.Lock()
		if within(c.path, from) && !c.gone {
			was := c.path
			c.path, c.meant = normalize(to+strings.TrimPrefix(was, from)), ""
			renamed = append(renamed, c)
			if f.current[was] == c {
				delete(f.current, was)
				f.current[c.path] = c
			}
		}
		c.mu.Unlock()
	}
}

// moveIDs has the server's records of from and what is under it go by to, or
// forgets them when that is "".
func (f *FS) moveIDs(from, to string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	moved := map[string]int64{}
	for p, id := range f.ids {
		if within(p, from) {
			delete(f.ids, p)
			if to != "" {
				moved[normalize(to+strings.TrimPrefix(p, from))] = id
			}
		}
	}
	for p, id := range moved {
		f.ids[p] = id
	}
}
