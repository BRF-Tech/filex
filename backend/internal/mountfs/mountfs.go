// Package mountfs is the filesystem behind `filex mount` — a remote filex
// server, seen as a folder on the machine that runs the command.
//
// # Why this exists when NFS and SFTP already do
//
// Both of those need something on the other end that filex does not control:
// NFSv3 has no encryption and belongs on a LAN, and an SFTP mount needs sshfs
// or WinFsp installed and configured. `filex mount` is the one that works from
// anywhere over the same HTTPS the web app uses, with the same session token,
// through whatever proxy or tunnel is already between the two — because it is
// just the REST API with a filesystem in front of it.
//
// # What it is not
//
// It is not a sync. Nothing is copied to the machine except a bounded read
// cache; closing the mount leaves nothing behind. `filex sync` is still the
// answer for "keep a folder on my laptop", and this is the answer for "open one
// file out of a hundred thousand without downloading the other 99,999".
//
// # The shape, and the reason for it
//
// Reads are cached in fixed blocks. A mounted filesystem gets asked for 128 KiB
// at arbitrary offsets by whatever program the user opened, and answering each
// one with its own HTTPS request would make a video unplayable; a block cache
// turns a sequential read into a handful of large requests and a random seek
// into one.
//
// Writes are spooled whole and uploaded on close. That is not laziness: the
// REST API takes a complete file, there is no ranged write on the wire, and a
// partial upload committed under the real name would replace a good file with
// a torn one. The cost is that a 4 GB write needs 4 GB of scratch space, which
// is bounded and stated rather than discovered.
//
// Other people work on the same files. Every open asks the server which
// version of the file it has, an open file reads that version and no other,
// and a save replaces that version and no other (content.go, save.go). The two
// bindings (fuse_linux.go, fuse_windows.go) only translate.
package mountfs

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/space"
)

// ErrUnsupported is what Mount returns where there is no FUSE driver.
//
// ⚠ Declared HERE rather than in the platform file so a caller can test for it
// on every OS — a Linux build that cannot see the sentinel would print a raw
// error instead of the sentence that tells somebody what to install.
var ErrUnsupported = errors.New(
	"filex mount needs a filesystem driver, and on this platform there is none " +
		"it can use. Linux needs nothing (FUSE is in the kernel) and Windows " +
		"needs WinFsp, a free separate install - https://winfsp.dev. macOS is " +
		"not supported: it needs macFUSE, whose licence forbids a commercial " +
		"program from installing it and whose Go binding needs a C toolchain " +
		"filex deliberately does not use. There, use `filex sync` for a folder, " +
		"or the desktop app")

// ErrTooLarge is a file bigger than the write spool allows.
var ErrTooLarge = errors.New("mountfs: file is larger than the write spool allows")

// Mount failures, shared so a caller can tell them apart on any platform.
var (
	// ErrMountFailed — the driver refused. Almost always a mountpoint that is
	// in use, or a drive letter that is taken.
	ErrMountFailed = errors.New(
		"the filesystem driver refused to mount (is the drive letter or folder already in use?)")
	// ErrMountTimeout — it neither failed nor came up. On Windows this is
	// usually WinFsp missing: the DLL loads, the mount never registers.
	ErrMountTimeout = errors.New(
		"the mount did not come up (on Windows, check that WinFsp is installed - https://winfsp.dev)")
	// ErrUnmountFailed — the driver would not let go.
	ErrUnmountFailed = errors.New("could not unmount")
)

// Config wires the filesystem to a remote server.
type Config struct {
	// Client talks to the remote filex. Required.
	Client *cliclient.Client
	// Remote is what to mount: "" for every storage the account can see,
	// "docs://" for one storage, "docs://projects/acme" for a subtree.
	Remote string
	// ReadOnly refuses every write. The safe default for a mount somebody
	// pointed at a production server to look at something.
	ReadOnly bool
	// BlockSize is the read granularity. 0 uses defaultBlockSize.
	BlockSize int64
	// CacheBlocks bounds the read cache, in blocks. 0 uses the default.
	CacheBlocks int
	// SpoolDir is where writes are spooled. Empty uses the OS temp dir.
	SpoolDir string
	// MaxSpool caps one write. 0 uses the default.
	MaxSpool int64
	// UnsavedDir is where a written file goes that could not be uploaded.
	// Empty uses ~/.filex/unsaved.
	UnsavedDir string
	// Locks is which files are locked at the server while they are open for
	// writing, so that others are told (lock.go). Computer is this one's name:
	// the account itself is shown it when it opens the same file elsewhere.
	// Device (cliclient.InstallID) tells two computers of one name apart.
	Locks    LockMode
	Computer string
	Device   string
	// Notice is told, in a sentence, what the person at this computer should
	// know and no program will say: a file kept in two versions, a save that
	// failed. nil logs it only.
	Notice func(string)
	// AttrTTL is how long a listing or a stat is trusted. Opening a file never
	// trusts it.
	//
	// ⚠ Not zero. A filesystem call that always goes to the network makes `ls`
	// on a large folder take seconds and a shell tab-completion feel broken;
	// but a long TTL means somebody else's upload is invisible for that long.
	// A few seconds is the honest middle, and it is a knob rather than a
	// constant because the right answer differs between a laptop and a build
	// machine.
	AttrTTL time.Duration
}

const (
	defaultBlockSize  = 4 << 20
	defaultCacheBlock = 64 // 256 MiB at the default block size
	defaultMaxSpool   = 16 << 30
	defaultAttrTTL    = 5 * time.Second
)

// FS is the remote filesystem.
type FS struct {
	cfg Config
	// root is the remote path the mount point maps to. Empty means the storage
	// list itself is the root.
	rootAdapter string
	rootRel     string

	blocks *blockCache

	// moving serialises renames and deletes (hold).
	moving sync.Mutex
	// openMu guards the two maps. It is taken before a content's mu, never
	// the other way round.
	openMu sync.Mutex
	// current is what a new open of a path may share; open is every open
	// content, the ones on an older version of their path included.
	current map[string]*content
	open    map[*content]struct{}
	nonce   atomic.Int64
	// ledger is which version each program here has of a document (replace.go).
	ledger *ledger
	// locks are the documents being edited here (lock.go).
	locks *locks

	mu    sync.Mutex
	attrs map[string]attrEntry
	// spaces is the server's last answer about the drive's size, per remote
	// path (spaceTTL).
	spaces map[string]spaceEntry
}

type spaceEntry struct {
	fig space.Figures
	at  time.Time
}

type attrEntry struct {
	stat *cliclient.Stat
	// dir is the listing when this entry is a directory and it was fetched.
	dir []*cliclient.Stat
	at  time.Time
}

// New builds a filesystem.
func New(cfg Config) (*FS, error) {
	if cfg.Client == nil {
		return nil, errors.New("mountfs: a client is required")
	}
	if cfg.BlockSize <= 0 {
		cfg.BlockSize = defaultBlockSize
	}
	if cfg.CacheBlocks <= 0 {
		cfg.CacheBlocks = defaultCacheBlock
	}
	if cfg.MaxSpool <= 0 {
		cfg.MaxSpool = defaultMaxSpool
	}
	if cfg.AttrTTL <= 0 {
		cfg.AttrTTL = defaultAttrTTL
	}

	if cfg.UnsavedDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			cfg.UnsavedDir = filepath.Join(home, ".filex", "unsaved")
		} else {
			cfg.UnsavedDir = filepath.Join(os.TempDir(), "filex-unsaved")
		}
	}

	f := &FS{
		cfg: cfg, attrs: map[string]attrEntry{}, spaces: map[string]spaceEntry{},
		current: map[string]*content{}, open: map[*content]struct{}{},
		ledger: newLedger(),
	}
	f.blocks = newBlockCache(cfg.CacheBlocks)
	f.locks = newLocks(f)

	if strings.TrimSpace(cfg.Remote) != "" {
		rp, err := cliclient.ParseRemotePath(cfg.Remote)
		if err != nil {
			return nil, err
		}
		f.rootAdapter, f.rootRel = rp.Adapter, rp.Rel
	}
	return f, nil
}

// ReadOnly reports whether writes are refused.
func (f *FS) ReadOnly() bool { return f.cfg.ReadOnly }

const (
	// spaceTTL is how long the drive's size is trusted. Explorer and `df` ask
	// on every folder they show, and the server keeps its own answer as long.
	spaceTTL = 30 * time.Second
	// spaceAsk bounds asking: a drive's properties must not hang Explorer.
	spaceAsk = 10 * time.Second
)

// Space is the room at the mount-relative path p as the server measures it
// (internal/space: the storage's disk, or the storages added up at the
// storage list, capped by the account's quota). A server that cannot say, or
// that is older than the question (501), gets the stand-in: a large empty
// drive, never a full one, which would make the file manager refuse to copy.
func (f *FS) Space(ctx context.Context, p string) space.Figures {
	remote, _ := f.remoteOf(p)
	f.mu.Lock()
	if e, ok := f.spaces[remote]; ok && time.Since(e.at) < spaceTTL {
		f.mu.Unlock()
		return e.fig
	}
	f.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, spaceAsk)
	defer cancel()
	var fig space.Figures
	if sp, err := f.cfg.Client.Space(ctx, remote); err == nil {
		fig = space.Figures(*sp)
	}
	fig = fig.OrStandIn()

	f.mu.Lock()
	if len(f.spaces) >= 256 {
		clear(f.spaces)
	}
	f.spaces[remote] = spaceEntry{fig: fig, at: time.Now()}
	f.mu.Unlock()
	return fig
}

// remoteOf maps a mount-relative path onto a remote path.
//
// ⚠ The mount root is NOT always a storage. With no --remote the root is the
// list of storages, so `/docs/report.pdf` names storage `docs`; with one it is
// that folder, and the storage name never appears. Getting this wrong makes
// every path off by one level, which shows up as "no such file" on everything.
func (f *FS) remoteOf(p string) (string, bool) {
	rel := strings.Trim(path.Clean("/"+p), "/")
	if rel == "." {
		rel = ""
	}
	if f.rootAdapter == "" {
		if rel == "" {
			return "", true // the storage list
		}
		adapter, rest, _ := strings.Cut(rel, "/")
		return adapter + "://" + rest, true
	}
	full := rel
	if f.rootRel != "" {
		full = path.Join(f.rootRel, rel)
	}
	return f.rootAdapter + "://" + strings.Trim(full, "/"), true
}

// isRoot reports whether p is the mount point itself in storage-list mode.
func (f *FS) isRoot(p string) bool {
	rel := strings.Trim(path.Clean("/"+p), "/")
	return f.rootAdapter == "" && (rel == "" || rel == ".")
}

// ─────────────────────────── metadata ───────────────────────────

// Stat returns metadata for a mount-relative path.
func (f *FS) Stat(ctx context.Context, p string) (*cliclient.Stat, error) {
	if f.isRoot(p) {
		return &cliclient.Stat{Name: "/", IsDir: true}, nil
	}
	if st := f.unsaved(p); st != nil {
		return st, nil
	}
	if e, ok := f.cachedAttr(p); ok {
		return e.stat, nil
	}
	remote, _ := f.remoteOf(p)

	// A storage root has no parent listing to look in, so it is stat'ed by
	// listing it: a storage that lists is a storage that exists.
	if rp, err := cliclient.ParseRemotePath(remote); err == nil && rp.IsRoot() {
		if _, err := f.cfg.Client.ListStats(ctx, remote); err != nil {
			return nil, err
		}
		st := &cliclient.Stat{Name: rp.Adapter, IsDir: true}
		f.putAttr(p, st, nil)
		return st, nil
	}

	st, err := f.cfg.Client.StatPath(ctx, remote)
	if err != nil {
		return nil, err
	}
	f.putAttr(p, st, nil)
	return st, nil
}

// ReadDir lists a directory.
func (f *FS) ReadDir(ctx context.Context, p string) ([]*cliclient.Stat, error) {
	if e, ok := f.cachedAttr(p); ok && e.dir != nil {
		return e.dir, nil
	}

	var (
		out []*cliclient.Stat
		err error
	)
	if f.isRoot(p) {
		// The storage list. `List("")` is the server's "what can I see" view.
		var res *cliclient.ListResult
		res, err = f.cfg.Client.List(ctx, "")
		if err == nil {
			for _, name := range res.Storages {
				out = append(out, &cliclient.Stat{Name: name, IsDir: true})
			}
		}
	} else {
		remote, _ := f.remoteOf(p)
		out, err = f.cfg.Client.ListStats(ctx, remote)
	}
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	self := &cliclient.Stat{Name: path.Base("/" + strings.Trim(p, "/")), IsDir: true}
	f.putAttr(p, self, out)
	// Children come free with the listing: a shell that stats every entry after
	// an `ls` would otherwise make one request per file.
	for _, c := range out {
		f.putAttr(path.Join(p, c.Name), c, nil)
	}
	return out, nil
}

func (f *FS) cachedAttr(p string) (attrEntry, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.attrs[normalize(p)]
	if !ok || time.Since(e.at) > f.cfg.AttrTTL {
		return attrEntry{}, false
	}
	return e, true
}

func (f *FS) putAttr(p string, st *cliclient.Stat, dir []*cliclient.Stat) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.attrs) > 8192 {
		// A crude bound: the entries are small and the working set is whatever
		// the user is looking at, so dropping everything beats tracking an LRU.
		f.attrs = map[string]attrEntry{}
	}
	f.attrs[normalize(p)] = attrEntry{stat: st, dir: dir, at: time.Now()}
}

// Forget drops cached metadata for a path and its parent.
//
// ⚠ The PARENT too, and that is the half people forget: after a create or a
// delete the parent's LISTING is what is wrong, and a stale listing is how a
// file the user just made does not appear in `ls`.
func (f *FS) Forget(p string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.attrs, normalize(p))
	delete(f.attrs, normalize(path.Dir(strings.TrimSuffix(normalize(p), "/"))))
}

func normalize(p string) string {
	c := path.Clean("/" + strings.Trim(p, "/"))
	if c == "/." {
		return "/"
	}
	return c
}

// ─────────────────────────── mutation ───────────────────────────

var errReadOnly = errors.New("mountfs: this mount is read-only")

// Mkdir creates a directory.
func (f *FS) Mkdir(ctx context.Context, p string) error {
	if f.cfg.ReadOnly {
		return errReadOnly
	}
	if f.isRoot(p) {
		return os.ErrPermission
	}
	remote, _ := f.remoteOf(p)
	if _, err := f.cfg.Client.Mkdir(ctx, remote); err != nil {
		return err
	}
	f.Forget(p)
	return nil
}

// Remove deletes a file or directory.
//
// ⚠ It goes to the filex TRASH, like every other surface — the server decides
// that, not this client. Worth knowing when a user "deletes" from a mount and
// expects the space back immediately.
func (f *FS) Remove(ctx context.Context, p string) error {
	if f.cfg.ReadOnly {
		return errReadOnly
	}
	if f.isRoot(p) {
		return os.ErrPermission
	}
	if err := f.locks.guard(ctx, normalize(p), "deleted"); err != nil {
		return err
	}
	f.moving.Lock()
	defer f.moving.Unlock()
	return f.remove(ctx, p)
}

// remove is Remove for a caller that holds moving.
func (f *FS) remove(ctx context.Context, p string) error {
	held, release := f.hold(p)
	defer release()
	local := false
	for _, c := range held {
		// Made here and never uploaded: the server has nothing to delete.
		local = local || (c.path == normalize(p) && !c.there)
	}
	if !local {
		remote, _ := f.remoteOf(p)
		_, err := f.cfg.Client.Remove(ctx, remote)
		// Deleted there already, and open here: it must not be saved again.
		if err != nil && (len(held) == 0 || Classify(err) != ErrNotFound) {
			return err
		}
	}
	f.ledger.removed(normalize(p))
	f.forgetOpen(held)
	f.Forget(p)
	return nil
}

// Rename moves a path. What is written there and not uploaded yet is uploaded
// first, so that the server has the file it is asked to move. A new file that
// takes a document's name this way is a save of it (replace.go). A file that
// has the new name already is replaced (over), whether or not this mount has
// shown it: that is what rename(2) is, and what the mount last said of a name is
// forgotten after a few seconds. What is replaced goes to the trash.
func (f *FS) Rename(ctx context.Context, oldPath, newPath string) error {
	return f.renamed(ctx, oldPath, newPath, replaceAny)
}

// RenameShown is Rename for a caller that cannot say whether a file may be
// replaced (Windows, whose driver has asked for the name a moment before and
// does not pass on the answer): only one this mount has shown is. One it did
// not know of is somebody else's, made in that moment.
func (f *FS) RenameShown(ctx context.Context, oldPath, newPath string) error {
	return f.renamed(ctx, oldPath, newPath, replaceShown)
}

// RenameNew is Rename to a name nothing may have.
func (f *FS) RenameNew(ctx context.Context, oldPath, newPath string) error {
	return f.renamed(ctx, oldPath, newPath, replaceNone)
}

type replaces uint8

const (
	replaceNone replaces = iota
	replaceShown
	replaceAny
)

func (f *FS) renamed(ctx context.Context, oldPath, newPath string, may replaces) error {
	if f.cfg.ReadOnly {
		return errReadOnly
	}
	if f.isRoot(oldPath) || f.isRoot(newPath) {
		return os.ErrPermission
	}
	// ⚠ Taken first: what follows may wait minutes for an upload, and the
	// document this file is a save of did not leave its name any longer ago for
	// that.
	asked := time.Now()
	from, to := normalize(oldPath), normalize(newPath)
	// ⚠ replaceShown: before anything is asked, while the mount's answer is the
	// one the caller acts on.
	replace := from != to && (may == replaceAny || (may == replaceShown && f.shows(to) && f.shows(from)))
	if err := f.locks.guard(ctx, from, "renamed"); err != nil {
		return err
	}
	if err := f.locks.guard(ctx, to, "replaced"); err != nil {
		return err
	}
	f.finish(from)
	f.moving.Lock()
	defer f.moving.Unlock()
	err := f.rename(ctx, from, to, asked)
	if replace && Classify(err) == ErrExists && f.isFile(ctx, from) && f.isFile(ctx, to) {
		return f.over(ctx, from, to)
	}
	return err
}

// shows reports whether the mount has p as a file, by what it last said of it.
func (f *FS) shows(p string) bool {
	if st := f.unsaved(p); st != nil {
		return true
	}
	e, ok := f.cachedAttr(p)
	return ok && !e.stat.IsDir
}

// isFile asks what p is now. A folder neither replaces nor is replaced.
func (f *FS) isFile(ctx context.Context, p string) bool {
	if f.shows(p) {
		return true
	}
	f.Forget(p)
	st, err := f.Stat(ctx, p)
	return err == nil && !st.IsDir
}

// rename is one rename to a free name. The caller holds moving.
func (f *FS) rename(ctx context.Context, from, to string, asked time.Time) error {
	held, release := f.hold(from)
	defer release()
	for _, c := range held {
		if err := c.save(ctx); err != nil {
			return err
		}
	}
	fresh, read, gone := f.ledger.about(from, to, asked)
	back := gone != nil && gone.to == from // the document itself, put back
	arrives := gone != nil && !back && fresh != nil
	if arrives {
		if err := f.replacing(ctx, to, gone, fresh.by, fresh.begun, fresh.of); err != nil {
			return err
		}
	}
	src, _ := f.remoteOf(from)
	dst, _ := f.remoteOf(to)
	var mine *reading
	switch {
	case back:
		mine = gone.stood()
	case fresh != nil:
		mine = fresh.of
	}
	was, err := f.move(ctx, src, dst, mine, read && !arrives)
	if err != nil {
		return err
	}
	f.moveOpen(from, to)
	f.Forget(from)
	f.Forget(to)

	f.ledger.settled(to)
	f.ledger.moved(from, to)
	if read && !back && !arrives {
		was.to = to
		f.ledger.leaves(from, was)
	}
	if back {
		f.ledger.cameBack(to, gone, was)
	}
	if fresh == nil || back {
		return nil
	}
	if arrives {
		f.ledger.arrived(from, to)
	}
	if now := f.landed(ctx, dst, mine, was); now != nil {
		f.ledger.saved(to, fresh.by, now)
	}
	return nil
}

// over renames from onto the file at to, which ReplaceFile and most editors do
// in one step. The server renames onto no taken name, so these are the steps of
// an Office save (replace.go): the file leaves its name, the new one takes it,
// the old one is deleted. The document keeps its record that way, and somebody
// else's save is kept beside it. The caller holds moving.
//
// ⚠ When the new file does not get the name, the old one gets it back.
func (f *FS) over(ctx context.Context, from, to string) error {
	aside := path.Join(path.Dir(to), fmt.Sprintf("~%016x.tmp", rand.Uint64()))
	if err := f.rename(ctx, to, aside, time.Now()); err != nil {
		return err
	}
	if err := f.rename(ctx, from, to, time.Now()); err != nil {
		// replacing puts it back itself when it could not keep the other version.
		if _, serr := f.Stat(ctx, aside); Classify(serr) == ErrNotFound {
			return err
		}
		if perr := f.rename(ctx, aside, to, time.Now()); perr != nil {
			f.notice(fmt.Sprintf("%s was not saved (%v), and what was there is now %s (%v)", to, err, aside, perr))
		}
		return err
	}
	// The save is done; what it replaced may stay a while longer.
	if err := f.remove(ctx, aside); err != nil {
		f.notice(fmt.Sprintf("%s is saved, and what it replaced could not be deleted: %s (%v)", to, aside, err))
	}
	return nil
}

// ─────────────────────────── reading ───────────────────────────

// blockOf is one version of a remote file, to read blocks of.
type blockOf struct {
	key    string // its blocks in the cache
	remote string
	of     cliclient.FileVersion
}

// block returns one block of one version of a file.
func (f *FS) block(ctx context.Context, at blockOf, idx int64) ([]byte, error) {
	return f.blocks.load(ctx, at.key, idx, func() ([]byte, error) {
		off := idx * f.cfg.BlockSize
		return f.cfg.Client.ReadRangeOf(ctx, at.remote, off, min(f.cfg.BlockSize, at.of.Size-off), at.of)
	})
}

// Describe is what the command prints when the mount comes up.
func (f *FS) Describe() string {
	target := "every storage you can see"
	if f.rootAdapter != "" {
		target = f.rootAdapter + "://" + f.rootRel
	}
	mode := "read/write"
	if f.cfg.ReadOnly {
		mode = "read-only"
	}
	return fmt.Sprintf("%s (%s)", target, mode)
}
