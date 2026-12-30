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
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/oslitter"
	"github.com/brf-tech/filex/backend/internal/space"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/unsaved"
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
	// ErrNoDriver — WinFsp is not there, or is not one this program can use.
	ErrNoDriver = errors.New("WinFsp is not installed on this computer, or does not work")
	// ErrMountTimeout — it neither failed nor came up. On Windows this is
	// usually WinFsp missing: the DLL loads, the mount never registers.
	ErrMountTimeout = errors.New(
		"the mount did not come up (on Windows, check that WinFsp is installed - https://winfsp.dev)")
	// ErrUnmountFailed — the driver would not let go.
	ErrUnmountFailed = errors.New("could not unmount")
)

// Config wires the filesystem to a remote server.
type Config struct {
	// Client talks to the remote filex, and shows it the way programs are to see
	// it (locked.go). Required.
	Client cliclient.Server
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
	// SpoolDir is where writes are spooled. Empty uses UnsavedDir.
	SpoolDir string
	// Server and Account are whose files these are, for what a crash leaves
	// (recover.go): the server's address and the account's id on it.
	// AccountName is what a person calls the account.
	Server, Account, AccountName string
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
	Notice func(Notice)
	// Lang is the language of the notices that have their sentence in srvtext.
	// Empty is English.
	Lang string
	// Sealed answers the end-to-end encrypted folder the remote path is in, when
	// this process has its key, and nil for every other path. Such a folder's
	// files are never on this computer's disk in the clear (sealed.go).
	//
	// ⚠ Client has to hand such a folder's files out decrypted, and tell their
	// size as the content's.
	Sealed func(remote string) Sealed
	// ReadKept is Sealed.ReadKept with the password, or the recovery key, the
	// folder had when dir was written. nil when there is no such thing here.
	ReadKept func(dir, password, recoveryKey string, w io.Writer) error
	// Did is told what was done on the server through this mount, once it is
	// done. It is called while the program waits, and must return at once. nil
	// for nobody.
	Did func(Deed)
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
	// litter is the files the system writes for itself (litter.go).
	litter *oslitter.Store
	// ledger is which version each program here has of a document (replace.go).
	ledger *ledger
	// locks are the documents being edited here (lock.go).
	locks *locks

	// events is what other people do meanwhile (events.go).
	events *events
	// lockedSaid is when the person was last told that a folder is locked, by
	// its path on the server (locked.go).
	lockedSaid map[string]time.Time
	// homeDir has the spools and what is written down of them (journal.go), nil
	// before the first one.
	homeMu  sync.Mutex
	homeDir *unsaved.Dir
	// owes is Owes's. openMu guards it.
	owes func() []string
	// transfers are the uploads that are over, the oldest first (transfers.go).
	overMu    sync.Mutex
	transfers []Transfer
	ended     int

	mu    sync.Mutex
	attrs map[string]attrEntry
	// attrsFull is when attrs is swept next.
	attrsFull int
	// ids is the server's record of each file and folder that was listed: it
	// keeps it under another name.
	ids map[string]int64
	// rev counts what was said to have changed, marks says where, the newest
	// last: an answer that was asked for before that is an old one.
	rev   uint64
	marks []mark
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
	// stale: something changed there since. It is what the mount last showed,
	// and no answer any more.
	stale bool
	// was is the last listing, of wasAt, when the folder has been answered for
	// without one since: a listing of the folder it is in says nothing of what
	// is in it. It is what a change is held against, and no answer.
	was   []*cliclient.Stat
	wasAt time.Time
}

// listing is what the mount last showed of a folder, nil when it never did.
func (e attrEntry) listing() ([]*cliclient.Stat, time.Time) {
	if e.dir != nil {
		return e.dir, e.at
	}
	return e.was, e.wasAt
}

// mark is a folder that changed when FS.rev became rev.
type mark struct {
	rev uint64
	dir string
	// own: it was this mount that changed dir, which may be a file (Forget).
	own bool
}

// marksMax bounds FS.marks, idsMax FS.ids.
const (
	marksMax = 256
	idsMax   = 32768
)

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
		cfg.UnsavedDir = UnsavedDir()
	}

	f := &FS{
		cfg: cfg, attrs: map[string]attrEntry{}, spaces: map[string]spaceEntry{},
		current: map[string]*content{}, open: map[*content]struct{}{},
		ledger: newLedger(), litter: oslitter.New(nil), events: newEvents(), ids: map[string]int64{},
		lockedSaid: map[string]time.Time{},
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

// Remote is the mount's path p on the server, "" for the list of storages.
func (f *FS) Remote(p string) string {
	remote, _ := f.remoteOf(p)
	return remote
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
	if st := f.littered(p); st != nil {
		return st, nil
	}
	if st := f.unsaved(p); st != nil {
		return st, nil
	}
	if e, ok := f.cachedAttr(p); ok {
		return e.stat, nil
	}
	remote, _ := f.remoteOf(p)
	rev := f.revision()

	// A storage root has no parent listing to look in, so it is stat'ed by
	// listing it: a storage that lists is a storage that exists.
	if rp, err := cliclient.ParseRemotePath(remote); err == nil && rp.IsRoot() {
		if _, err := f.cfg.Client.ListStats(ctx, remote); err != nil {
			return nil, err
		}
		st := &cliclient.Stat{Name: rp.Adapter, IsDir: true}
		f.putAttr(rev, p, st, nil)
		return st, nil
	}

	// The server has no question for one entry: it lists the folder.
	if at := normalize(p); at != "/" {
		all, err := f.listFor(ctx, at)
		if err != nil {
			return nil, err
		}
		name, one := path.Base(at), norm.NFC.String(path.Base(at))
		alike := false
		for _, st := range all {
			if st.Name == name {
				f.putAttr(rev, p, st, nil)
				return st, nil
			}
			alike = alike || norm.NFC.String(st.Name) == one
		}
		if !alike {
			return nil, &cliclient.APIError{Status: http.StatusNotFound, Message: "no such path"}
		}
		// Whether the two spellings are one file, the folder has to say.
	}
	st, err := f.cfg.Client.StatPath(ctx, remote)
	if err != nil {
		return nil, err
	}
	f.putAttr(rev, p, st, nil)
	return st, nil
}

// large is the number of entries from which on a folder's listing is kept when
// one file in it was asked for. Asked for each file by itself, a folder of 5000
// was listed once for every file a program opened in it. A small one is asked
// each time: that costs little, and is news.
const large = 500

// listFor lists the folder p is in, for p alone.
func (f *FS) listFor(ctx context.Context, p string) ([]*cliclient.Stat, error) {
	dir := path.Dir(p)
	if e, ok := f.cachedAttr(dir); ok && len(e.dir) >= large &&
		slices.ContainsFunc(e.dir, func(st *cliclient.Stat) bool { return st.Name == path.Base(p) }) {
		return e.dir, nil
	}
	was := f.outdatedListing(dir)
	rev := f.revision()
	all, err := f.ask(ctx, dir)
	if err == nil && len(all) >= large {
		f.remember(rev, dir, all, was)
	}
	return all, err
}

// remember keeps the listing of the folder p that was asked for at rev, and
// tells what is new in it since was.
//
// This program has seen what is new before Follow got to it; the others have
// not.
func (f *FS) remember(rev uint64, p string, all []*cliclient.Stat, was *stale) {
	f.keep(rev, p, all)
	if was != nil {
		f.tell(f.differences(normalize(p), was, byName(all))...)
		signal(f.events.wake)
	}
}

// ReadDir lists a directory.
func (f *FS) ReadDir(ctx context.Context, p string) ([]*cliclient.Stat, error) {
	out, err := f.readDir(ctx, p)
	if err != nil {
		return nil, err
	}
	return f.withLitter(p, f.withUnsaved(p, out)), nil
}

func (f *FS) readDir(ctx context.Context, p string) ([]*cliclient.Stat, error) {
	if e, ok := f.cachedAttr(p); ok && e.dir != nil {
		return e.dir, nil
	}
	was := f.outdatedListing(normalize(p))
	rev := f.revision()
	out, err := f.ask(ctx, p)
	if err == nil {
		f.remember(rev, p, out, was)
	}
	if Classify(err) == ErrNotFound {
		// It may be the mounted folder itself that is gone.
		f.events.mu.Lock()
		f.events.rootAsk = true
		f.events.mu.Unlock()
		signal(f.events.wake)
	}
	return out, err
}

// list is ReadDir, asking the server.
func (f *FS) list(ctx context.Context, p string) ([]*cliclient.Stat, error) {
	rev := f.revision()
	out, err := f.ask(ctx, p)
	if err == nil {
		f.keep(rev, p, out)
	}
	return out, err
}

// ask is list, without remembering anything.
func (f *FS) ask(ctx context.Context, p string) ([]*cliclient.Stat, error) {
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
	if out == nil {
		out = []*cliclient.Stat{} // an empty folder is an answer too
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// keep remembers the listing of the folder p that was asked for at rev.
func (f *FS) keep(rev uint64, p string, out []*cliclient.Stat) {
	self := &cliclient.Stat{Name: path.Base("/" + strings.Trim(p, "/")), IsDir: true}
	f.putAttr(rev, p, self, out)
	// Children come free with the listing: a shell that stats every entry after
	// an `ls` would otherwise make one request per file.
	for _, c := range out {
		f.putAttr(rev, path.Join(p, c.Name), c, nil)
	}
}

func (f *FS) cachedAttr(p string) (attrEntry, bool) {
	e, ok := f.lastAttr(p)
	return e, ok && !e.stale
}

// lastAttr is what the mount last said of p, whatever has happened since.
func (f *FS) lastAttr(p string) (attrEntry, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.attrs[normalize(p)]
	if !ok || time.Since(e.at) > f.cfg.AttrTTL {
		return attrEntry{}, false
	}
	return e, true
}

func (f *FS) revision() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rev
}

// outdate marks what covers holds stale: something changed in dirs, or under
// them. The caller holds mu.
func (f *FS) outdate(covers func(string) bool, dirs map[string]*stale) {
	f.rev++
	for d := range dirs {
		f.marks = append(f.marks, mark{rev: f.rev, dir: d})
	}
	f.trimMarks()
	for p, e := range f.attrs {
		if !e.stale && covers(p) {
			e.stale = true
			f.attrs[p] = e
		}
	}
}

func (f *FS) trimMarks() {
	if n := len(f.marks) - marksMax; n > 0 {
		f.marks = append([]mark{}, f.marks[n:]...)
	}
}

// ownSince reports whether this mount has itself changed p, or something right
// in the folder p, since rev. The caller holds mu.
func (f *FS) ownSince(rev uint64, p string) (self, inside bool) {
	for _, m := range f.marks {
		if m.own && m.rev > rev {
			self = self || within(p, m.dir)
			inside = inside || path.Dir(m.dir) == p
		}
	}
	return self, inside
}

// outdated reports whether p may have changed since rev. The caller holds mu.
func (f *FS) outdated(rev uint64, p string) bool {
	if len(f.marks) > 0 && f.marks[0].rev > rev+1 {
		return true // more has changed than is remembered
	}
	return slices.ContainsFunc(f.marks, func(m mark) bool { return m.rev > rev && within(p, m.dir) })
}

// putAttr remembers an answer of the server that was asked for at rev.
//
// ⚠ What this mount did to p meanwhile is known better than the answer knows
// it. A file that was renamed away here and is said to be there once more has
// the kernel open it where a program wants to make a new one: ENOENT. So rev is
// taken before the server is asked, never when its answer is there.
func (f *FS) putAttr(rev uint64, p string, st *cliclient.Stat, dir []*cliclient.Stat) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keepAttr(rev, p, st, dir)
}

// keepAttr is putAttr. The caller holds mu.
func (f *FS) keepAttr(rev uint64, p string, st *cliclient.Stat, dir []*cliclient.Stat) {
	if len(f.attrs) >= max(f.attrsFull, 8192) {
		// What is not trusted any more goes. What stays is what was listed in the
		// last seconds, however large the folder is.
		for q, e := range f.attrs {
			if time.Since(e.at) > f.cfg.AttrTTL && !e.stat.IsDir {
				delete(f.attrs, q)
			}
		}
		f.attrsFull = 2 * len(f.attrs)
	}
	p = normalize(p)
	self, inside := f.ownSince(rev, p)
	if self {
		return
	}
	e := attrEntry{stat: st, dir: dir, at: time.Now(), stale: f.outdated(rev, p)}
	if inside && dir != nil {
		dir, e.dir, e.stale = nil, nil, true
	}
	if dir == nil && st.IsDir {
		e.was, e.wasAt = f.attrs[p].listing()
	}
	f.attrs[p] = e
	if st.ID != 0 {
		if len(f.ids) >= idsMax {
			clear(f.ids)
		}
		f.ids[p] = st.ID
	}
}

// Forget drops cached metadata for a path and stops trusting its parent's.
//
// ⚠ The PARENT too, and that is the half people forget: after a create or a
// delete the parent's LISTING is what is wrong, and a stale listing is how a
// file the user just made does not appear in `ls`.
func (f *FS) Forget(p string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forget(p)
}

// wrote is Forget for a file that was uploaded as st, which had the name p at
// rev. It may have been renamed or deleted since.
func (f *FS) wrote(rev uint64, p string, st *cliclient.Stat) {
	f.mu.Lock()
	defer f.mu.Unlock()
	gone, _ := f.ownSince(rev, normalize(p))
	f.forget(p)
	if !gone {
		f.keepAttr(f.rev, p, st, nil)
	}
}

// forget is Forget. The caller holds mu.
func (f *FS) forget(p string) {
	delete(f.attrs, normalize(p))
	f.rev++
	f.marks = append(f.marks, mark{rev: f.rev, dir: normalize(p), own: true})
	f.trimMarks()
	parent, name := path.Dir(normalize(p)), path.Base(normalize(p))
	if e, ok := f.attrs[parent]; ok {
		e.stale = true
		// What is done here is no news here (Changed).
		for _, all := range []*[]*cliclient.Stat{&e.dir, &e.was} {
			if i := slices.IndexFunc(*all, func(st *cliclient.Stat) bool { return st.Name == name }); i >= 0 {
				*all = slices.Delete(slices.Clone(*all), i, i+1)
			}
		}
		f.attrs[parent] = e
	}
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
func (f *FS) Mkdir(ctx context.Context, p string) (err error) {
	defer func() { f.sayLocked(err) }()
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
func (f *FS) Remove(ctx context.Context, p string) (err error) {
	defer func() { f.sayLocked(err) }()
	if f.cfg.ReadOnly {
		return errReadOnly
	}
	if f.isRoot(p) {
		return os.ErrPermission
	}
	if f.littered(p) != nil {
		f.litter.Remove(p)
		return nil
	}
	if err := f.locks.guard(ctx, normalize(p), "deleted"); err != nil {
		return err
	}
	f.moving.Lock()
	defer f.moving.Unlock()
	if err := f.remove(ctx, p); err != nil {
		return err
	}
	f.litter.Remove(p) // what was in the folder
	return nil
}

// RemoveOnClose is Remove for a system that deletes a file when it is closed.
// ⚠ The program has been told by then that the file is gone, and nothing takes
// that back (a server that went away: 20 of 20 deletions on Windows looked done,
// filex-windows-lab run 52388701113). So the person is told.
func (f *FS) RemoveOnClose(ctx context.Context, p string) error {
	err := f.Remove(ctx, p)
	if _, locked := lockedFolder(err); locked { // Remove has said so
		return err
	}
	switch Classify(err) {
	case ErrNone, ErrNotFound:
		return err
	}
	// A folder may go with everything in it, one file at a time
	const key = "\x00deleted"
	f.mu.Lock()
	again := time.Since(f.lockedSaid[key]) > notDeletedAgain
	if again {
		f.lockedSaid[key] = time.Now()
	}
	f.mu.Unlock()
	if again {
		f.notice(srvtext.Text(f.cfg.Lang, "server.mount.not_deleted", srvtext.Vars{"path": normalize(p), "error": err.Error()}))
	}
	return err
}

// notDeletedAgain is how long the person is not told of another file.
const notDeletedAgain = 30 * time.Second

// remove is Remove for a caller that holds moving.
func (f *FS) remove(ctx context.Context, p string) error {
	held, release := f.hold(p)
	defer release()
	local := false
	for _, c := range held {
		// Made here and never uploaded: the server has nothing to delete.
		local = local || (c.path == normalize(p) && !c.there)
	}
	id := int64(0)
	if !local {
		remote, _ := f.remoteOf(p)
		if f.ledger.madeBeside(normalize(p)) {
			if st, err := f.cfg.Client.StatPath(ctx, remote); err == nil && !st.IsDir {
				id = st.ID
			}
		}
		_, err := f.cfg.Client.Remove(ctx, remote)
		// Deleted there already, and open here: it must not be saved again.
		if err != nil && (len(held) == 0 || Classify(err) != ErrNotFound) {
			return err
		}
	}
	f.ledger.removed(normalize(p))
	if id != 0 {
		f.ledger.bins(normalize(p), id)
	}
	f.moveIDs(normalize(p), "")
	f.forgetOpen(held)
	f.Forget(p)
	if !local {
		f.did(Deed{Kind: Removed, Path: normalize(p)})
	}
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
	if done, err := f.renameLitter(ctx, from, to, may); done {
		return err
	}
	// ⚠ replaceShown: before anything is asked, while the mount's answer is the
	// one the caller acts on.
	replace := from != to && (may == replaceAny || (may == replaceShown && f.shows(to) && f.shows(from)))
	if err := f.locks.guard(ctx, from, "renamed"); err != nil {
		return err
	}
	if err := f.locks.guard(ctx, to, "replaced"); err != nil {
		return err
	}
	_ = f.finish(context.WithoutCancel(ctx), from, false)
	f.moving.Lock()
	defer f.moving.Unlock()
	var err error
	if f.unbin(ctx, from, to, asked) {
		err = f.over(ctx, from, to)
	} else {
		err = f.rename(ctx, from, to, asked)
	}
	if replace && Classify(err) == ErrExists && f.isFile(ctx, from) && f.isFile(ctx, to) {
		err = f.over(ctx, from, to)
	}
	f.sayLocked(err)
	if acrossBoundary(err) {
		f.notice(srvtext.Text(f.cfg.Lang, "server.mount.not_moved", srvtext.Vars{"path": from, "to": to}))
	}
	if err == nil && from != to {
		if f.littered(to) != nil {
			f.litter.Remove(to)
		}
		f.litter.Rename(from, to) // what is in the folder
	}
	return err
}

// shows reports whether the mount has p as a file, by what it last said of it.
func (f *FS) shows(p string) bool {
	if f.littered(p) != nil {
		return true
	}
	if st := f.unsaved(p); st != nil {
		return true
	}
	e, ok := f.lastAttr(p)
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
	f.did(Deed{Kind: Renamed, Path: from, To: to})
	if fresh == nil || back {
		return nil
	}
	if arrives {
		f.ledger.arrived(from, to)
	}
	now := f.landed(ctx, dst, mine, was)
	if now != nil {
		f.ledger.saved(to, fresh.by, now)
	}
	// Programs save this way: what has the name now is a new version of it.
	d := Deed{Kind: Modified, Path: to}
	if now != nil {
		d.Version = now.ver
	}
	if passing(from) {
		f.transferred(to, TransferUploaded, max(d.Version.Size, 0))
	}
	f.did(d)
	return nil
}

// unbin puts the document to back that was deleted a moment ago to make room for
// from, so that from replaces it (over). Where it cannot be put back, from only
// takes the name.
func (f *FS) unbin(ctx context.Context, from, to string, asked time.Time) bool {
	id := f.ledger.replacedInTwo(from, to, asked)
	if id == 0 {
		return false
	}
	if _, err := f.cfg.Client.RestoreTrash(ctx, id); err != nil {
		return false
	}
	f.Forget(to)
	// ⚠ Not when what was deleted was the document's own backup, made by renaming
	// it: the server has given the record back to the document, which is from.
	remote, _ := f.remoteOf(to)
	st, err := f.cfg.Client.StatPath(ctx, remote)
	return err == nil && st.ID == id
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

// UnsavedDir is where what could not be uploaded is kept on this computer.
func UnsavedDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "filex-unsaved")
	}
	return filepath.Join(home, ".filex", "unsaved")
}
