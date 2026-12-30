package mountdav

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/davlock"
	"github.com/brf-tech/filex/backend/internal/filelock"
	"github.com/brf-tech/filex/backend/internal/localname"
	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountvia"
	"github.com/brf-tech/filex/backend/internal/oslitter"
	"github.com/brf-tech/filex/backend/internal/sealedspool"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

const (
	// patience is how long a client waits for an upload before it is told that
	// its file is saved; Windows gives up on an answer after 60 seconds.
	patience = 20 * time.Second
	// reserve is how long a file is kept that nobody has locked: between an
	// empty PUT and its LOCK, and while a LOCK is on its way.
	reserve = 10 * time.Second
	// unsentFor is how long a folder's files keep their names after a new file
	// in it could not be sent (drive.rename).
	unsentFor = time.Minute
	// limitMax is the highest limit Windows can be given.
	limitMax = 0xFFFFFFFF
	// seenMax bounds what is remembered of files that were read.
	seenMax = 20000
)

// drive is a mountfs.FS as WebDAV requests see it.
type drive struct {
	fs       *mountfs.FS
	debug    bool
	lang     string
	say      func(mountvia.Notice)
	spool    string
	limit    int64
	locks    *filelock.Service
	dav      *davlock.Handler
	now      func() time.Time
	born     time.Time
	patience time.Duration

	work sync.WaitGroup // uploads nobody waits for any more

	mu     sync.Mutex
	held   map[string]*held
	seen   map[string]seen
	told   map[string]bool
	unsent map[string]time.Time // by folder
}

// held is a file open in mountfs because a client has it locked, or is about
// to.
type held struct {
	// h is replaced when a save took the document's place (drive.cached).
	h     atomic.Pointer[mountfs.File]
	fresh bool // made here
	// until: kept without a lock till then.
	until time.Time

	// readers have it open for a GET. Counted up under drive.mu, while the
	// file is still in drive.held.
	readers sync.WaitGroup

	read atomic.Bool // its content was asked for since the lock

	// empty: the program emptied it and has sent nothing since. LibreOffice
	// saves so, an empty file and then the content (measured on a Mac): the
	// first is not a version of the document. It is one if it stays so (close).
	empty atomic.Bool

	mu    sync.Mutex // one write, or the close
	wrote bool
	over  bool // closed
}

// stat is the file as its programs have left it.
func (h *held) stat() *cliclient.Stat {
	st := h.h.Load().Stat()
	if h.empty.Load() {
		now := *st
		now.Size = 0
		return &now
	}
	return st
}

// seen is what the system knows of a file.
type seen struct {
	// got is the version whose content it was given last, nil if none.
	got *cliclient.Stat
	// is and shown are the version it was told of last, and the date.
	is    cliclient.Stat
	shown time.Time
}

func sameVersion(a, b *cliclient.Stat) bool {
	return a.Size == b.Size && a.ModTime.Equal(b.ModTime)
}

type askKey struct{}

// ask is one request, and what its answer should be where the library knows
// only "no".
type ask struct {
	method string
	name   string
	body   *body
	quota  bool
	// replace: the library cleared a MOVE's destination.
	replace bool
	// short: what a COPY reads ended before its end.
	short  bool
	status int
	why    string
}

func askOf(ctx context.Context) *ask {
	if a, _ := ctx.Value(askKey{}).(*ask); a != nil {
		return a
	}
	return &ask{}
}

// body is a request's body that knows whether it arrived whole.
type body struct {
	io.ReadCloser
	whole bool
}

func (b *body) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.whole = b.whole || err == io.EOF
	return n, err
}

// answer puts the ask's status in the place of the library's.
type answer struct {
	http.ResponseWriter
	a      *ask
	status int
}

func (w *answer) WriteHeader(status int) {
	if status >= 400 && w.a.status != 0 {
		status = w.a.status
	}
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *answer) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(p)
}

func (d *drive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a := &ask{method: r.Method, name: clean(strings.TrimPrefix(r.URL.Path, d.dav.Prefix))}
	r = r.Clone(context.WithValue(r.Context(), askKey{}, a))
	out := &answer{ResponseWriter: w, a: a}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if t, _ := (&info{name: path.Base(a.name)}).ContentType(r.Context()); t != "" {
			w.Header().Set("Content-Type", t) // or the library reads the file for it
		}
		// ⚠ A date has whole seconds here, and two saves can share one. So
		// nobody is told "not modified", or given the rest of a file by its
		// date.
		r.Header.Del("If-Modified-Since")
		r.Header.Del("If-None-Match")
		if r.Header.Get("If-Range") != "" {
			r.Header.Del("If-Range")
			r.Header.Del("Range")
		}
	case http.MethodPut:
		a.body = &body{ReadCloser: r.Body, whole: r.Body == http.NoBody || r.ContentLength == 0}
		r.Body = a.body
	case "PROPFIND":
		a.quota = asksQuota(r)
	case "LOCK":
		if status, why := d.beforeLock(r, a.name); status != 0 {
			http.Error(w, why, status)
			d.trace(r, status)
			return
		}
	}
	d.dav.ServeHTTP(out, r)
	d.trace(r, out.status)
	switch r.Method {
	case "PROPFIND":
		if r.Header.Get("Depth") == "0" && out.status < 400 {
			d.tooLarge(r.Context(), a.name)
		}
	case "LOCK":
		if out.status < 400 {
			d.locked(a.name)
		}
	case "UNLOCK", http.MethodDelete, "MOVE":
		d.sweep()
	}
}

// trace is `filex mount --debug`: every request, and what it was answered.
func (d *drive) trace(r *http.Request, status int) {
	if d.debug {
		slog.Info("webdav", slog.String("method", r.Method), slog.String("path", r.URL.Path), slog.Int64("size", r.ContentLength), slog.Int("status", status))
	}
}

func clean(p string) string { return path.Clean("/" + p) }

// ─────────────────────────── locks and open files ─────────────────────────

// beforeLock opens the file a new LOCK is for, or answers why it cannot be
// written: that is the only moment a program can be told (package comment).
func (d *drive) beforeLock(r *http.Request, name string) (status int, why string) {
	ctx := r.Context()
	if r.ContentLength == 0 || d.lockedBySomebody(ctx, name) || d.isLitter(ctx, name) {
		return 0, "" // a renewal; a second lock, which is refused
	}
	if st, err := d.fs.Stat(ctx, name); err == nil && st.IsDir {
		return 0, ""
	}
	if _, err := d.take(ctx, name); err != nil {
		if mountfs.Classify(err) == mountfs.ErrNotFound {
			return http.StatusConflict, "the folder is not there"
		}
		return http.StatusLocked, err.Error()
	}
	return 0, ""
}

func (d *drive) lockedBySomebody(ctx context.Context, name string) bool {
	l, err := d.locks.On(ctx, d.now(), filelock.At(0, name))
	return err == nil && l != nil
}

// locked: from here on the file is kept for as long as its lock is.
func (d *drive) locked(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if h := d.held[name]; h != nil {
		h.until = time.Time{}
	}
}

// take is the file at name, open for writing. One that is not there is made.
func (d *drive) take(ctx context.Context, name string) (*held, error) {
	d.mu.Lock()
	if h := d.held[name]; h != nil {
		h.until = later(h.until, d.now().Add(reserve))
		d.mu.Unlock()
		return h, nil
	}
	d.mu.Unlock()
	f, fresh, err := d.open(ctx, name)
	if err != nil {
		return nil, err
	}
	h := &held{fresh: fresh, until: d.now().Add(reserve)}
	h.h.Store(f)
	d.mu.Lock()
	other := d.held[name]
	if other == nil {
		d.held[name] = h
	}
	d.mu.Unlock()
	if other != nil {
		_ = f.Close(context.WithoutCancel(ctx))
		return other, nil
	}
	return h, nil
}

func later(a, b time.Time) time.Time {
	if a.IsZero() || a.After(b) {
		return a
	}
	return b
}

func (d *drive) open(ctx context.Context, name string) (f *mountfs.File, fresh bool, err error) {
	f, err = d.fs.OpenFile(ctx, name, os.O_RDWR)
	if err == nil || mountfs.Classify(err) != mountfs.ErrNotFound {
		return f, false, err
	}
	if dir := path.Dir(name); dir != "/" {
		st, err := d.fs.Stat(ctx, dir)
		if err != nil {
			return nil, false, err
		}
		if !st.IsDir {
			return nil, false, os.ErrNotExist
		}
	}
	f, err = d.fs.CreateFile(ctx, name, os.O_RDWR)
	return f, true, err
}

func (d *drive) heldAt(name string) *held {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.held[name]
}

// drop closes the files keep does not want, and waits for their uploads as
// long as within says (0: until they are done).
func (d *drive) drop(within time.Duration, keep func(name string, h *held) bool) {
	d.mu.Lock()
	var out []*held
	var large []string
	for name, h := range d.held {
		if !keep(name, h) {
			delete(d.held, name)
			out = append(out, h)
			if !h.fresh && !h.read.Load() && d.limit > 0 && h.stat().Size > d.limit {
				large = append(large, name)
			}
		}
	}
	d.mu.Unlock()
	for _, h := range out {
		_, _ = d.wait(within, h.close)
	}
	for _, name := range large {
		d.tooLarge(context.Background(), name)
	}
}

// close saves what is not saved yet. mountfs keeps what cannot be, and says so.
func (h *held) close() error {
	h.readers.Wait()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.over {
		return nil
	}
	h.over = true
	f := h.h.Load()
	if h.empty.Load() {
		if err := f.Truncate(context.Background(), 0); err != nil {
			return errors.Join(err, f.Close(context.Background()))
		}
	}
	return f.Close(context.Background())
}

// sweep closes the files whose lock is over.
func (d *drive) sweep() {
	now := d.now()
	d.drop(d.patience, func(name string, h *held) bool {
		return now.Before(h.until) || d.lockedBySomebody(context.Background(), name)
	})
}

// look sweeps until ctx ends: a lock can run out, and a client can go away.
func (d *drive) look(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
			d.sweep()
		}
	}
}

// close saves what is open and waits for it.
func (d *drive) close() {
	d.drop(0, func(string, *held) bool { return false })
	d.work.Wait()
}

// wait runs do and answers its error, unless it takes longer than within: it
// goes on then, and done is false.
func (d *drive) wait(within time.Duration, do func() error) (err error, done bool) { //nolint:revive // the error is the answer
	ended := make(chan error, 1)
	d.work.Add(1)
	go func() {
		defer d.work.Done()
		ended <- do()
	}()
	if within == 0 {
		return <-ended, true
	}
	t := time.NewTimer(within)
	defer t.Stop()
	select {
	case err = <-ended:
		return err, true
	case <-t.C:
		return nil, false
	}
}

// ─────────────────────────── writing ──────────────────────────────────────

// put is a file that arrived whole.
func (d *drive) put(ctx context.Context, name string, sp *sealedspool.File) error {
	ctx = context.WithoutCancel(ctx)
	locked := d.lockedBySomebody(ctx, name)
	// ⚠⚠ Windows' client writes over a file it knows without a LOCK, after the
	// program has closed it, and tells nobody what the answer was (measured,
	// filex-windows-lab run 52381783111). So what does not get as far as
	// mountfs, which keeps what it cannot send, is kept from here.
	keep := func(err error) {
		if sp.Size() > 0 && !errors.Is(err, errKept) {
			d.fs.Keep(name, io.NewSectionReader(sp, 0, sp.Size()), sp.Size(), err)
		}
	}
	h := d.heldAt(name)
	if h == nil && sp.Size() == 0 && !locked {
		if _, err := d.fs.Stat(ctx, name); mountfs.Classify(err) == mountfs.ErrNotFound {
			// The first of the requests Windows makes a file with.
			sp.Discard()
			_, err = d.take(ctx, name)
			return err
		}
	}
	var err error
	if h == nil {
		if h, err = d.take(ctx, name); err != nil {
			keep(err)
			sp.Discard()
			return err
		}
	}
	waits := sp.Size() == 0
	if waits && !locked {
		d.mu.Lock()
		h.until = later(h.until, d.now().Add(reserve))
		d.mu.Unlock()
	}
	err, done := d.wait(d.patience, func() error {
		defer sp.Discard()
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.over {
			err := errors.New("the file was closed meanwhile")
			if !waits {
				keep(err)
			}
			return err
		}
		if waits {
			h.empty.Store(true)
			return nil
		}
		h.empty.Store(false)
		if err := d.write(ctx, name, h, sp); err != nil {
			keep(err)
			return err
		}
		err := h.h.Load().Save(ctx)
		if err == nil {
			d.gave(name, h.h.Load().Stat())
			d.mu.Lock()
			delete(d.unsent, path.Dir(name))
			d.mu.Unlock()
			return nil
		}
		if h.fresh {
			d.mu.Lock()
			d.unsent[path.Dir(name)] = d.now()
			d.mu.Unlock()
		}
		if !locked {
			return err
		}
		// Closing the file tries again, keeps what cannot be sent on this
		// computer, and says so.
		slog.Warn("filex mount: a save is not at the server yet", slog.String("err", err.Error()))
		return nil
	})
	if done && !locked && !waits {
		// Nobody will say when it is over: it is over now.
		d.mu.Lock()
		if d.held[name] == h {
			delete(d.held, name)
		}
		d.mu.Unlock()
		cerr, _ := d.wait(d.patience, h.close)
		if err == nil {
			err = cerr
		}
	}
	return err
}

// write puts sp's content into h. h.mu is held.
func (d *drive) write(ctx context.Context, name string, h *held, sp *sealedspool.File) error {
	if !h.fresh && !h.read.Load() && !h.wrote {
		if got := d.lastGiven(name); got != nil && !h.h.Load().Is(got) {
			return d.cached(ctx, name, h, sp)
		}
	}
	h.wrote = true
	return fill(ctx, h.h.Load(), sp)
}

// errKept: what was to be saved is on this computer already.
var errKept = errors.New("kept on this computer")

func fill(ctx context.Context, f *mountfs.File, sp *sealedspool.File) error {
	if err := f.Truncate(ctx, 0); err != nil {
		return err
	}
	buf := make([]byte, 1<<20)
	size := sp.Size()
	for off := int64(0); off < size; {
		n, err := sp.ReadAt(buf[:min(int64(len(buf)), size-off)], off)
		if n == 0 && err != nil {
			return err
		}
		if _, err := f.WriteAt(ctx, buf[:n], off); err != nil {
			return err
		}
		off += int64(n)
	}
	return nil
}

// cached saves a file the program did not read from here.
//
// ⚠⚠ Windows' client keeps files in a cache of its own. Opened for writing, one
// it has is locked and NOT read again (measured, filex-windows-lab run
// 52079799376), so what the program changes may be an older version than the
// one the lock was taken on, and somebody else's save in between would be
// gone. mountfs knows which version was read last, and decides what a save
// over another one means - for a new file that takes the document's place. So
// that is how it is handed over.
func (d *drive) cached(ctx context.Context, name string, h *held, sp *sealedspool.File) error {
	dir, now := path.Dir(name), d.now()
	mark := now.Format("150405.000000")
	fresh, aside := path.Join(dir, "~filex-"+mark+"-new.tmp"), path.Join(dir, "~filex-"+mark+"-old.tmp")
	f, err := d.fs.CreateFile(ctx, fresh, os.O_RDWR)
	if err != nil {
		return err
	}
	err = fill(ctx, f, sp)
	if cerr := f.Close(ctx); err == nil && cerr != nil {
		err = errors.Join(errKept, cerr)
	}
	if err != nil {
		return err
	}
	if err := h.h.Load().Close(ctx); err != nil {
		return err
	}
	err = d.fs.Rename(ctx, name, aside)
	if err == nil {
		if err = d.fs.Rename(ctx, fresh, name); err != nil {
			err = errors.Join(err, d.fs.Rename(ctx, aside, name))
		} else if rerr := d.fs.Remove(ctx, aside); rerr != nil {
			slog.Warn("filex mount: the replaced file is still there", slog.String("err", rerr.Error()))
		}
	}
	if err != nil {
		// Beside the document, under a name that says what it is.
		beside := path.Join(dir, localname.Conflict(path.Base(name), now, 0))
		if rerr := d.fs.Rename(ctx, fresh, beside); rerr != nil {
			return errors.Join(err, rerr)
		}
		slog.Warn("filex mount: a save is beside its file", slog.String("err", err.Error()))
	}
	if f, _, err = d.open(ctx, name); err != nil {
		h.over = true // it is saved, and nothing is open
		return nil
	}
	h.h.Store(f)
	h.wrote = true
	return nil
}

// putOver puts a copy in the place of the file at name as a MOVE does: what was
// there is a version of the document, or in the trash of a server that keeps no
// versions, where writing over it would leave it nowhere.
func (d *drive) putOver(ctx context.Context, name string, sp *sealedspool.File) error {
	ctx = context.WithoutCancel(ctx)
	tmp := path.Join(path.Dir(name), fmt.Sprintf("~%016x.tmp", rand.Uint64()))
	if err := d.put(ctx, tmp, sp); err != nil {
		return err
	}
	err := d.rename(ctx, tmp, name, true)
	if err != nil {
		_ = d.remove(ctx, tmp)
	}
	return err
}

func (d *drive) rename(ctx context.Context, from, to string, replace bool) error {
	if oslitter.Is(from) || oslitter.Is(to) {
		return d.fs.Rename(ctx, from, to)
	}
	src, err := d.fs.Stat(ctx, from)
	if err != nil {
		return err
	}
	// ⚠ Office renames the document away and then its new file into its place.
	// It was told that file is saved; when it is not, the document must not
	// leave its name for something that is not there.
	d.mu.Lock()
	at, unsent := d.unsent[path.Dir(from)]
	d.mu.Unlock()
	if unsent && d.now().Sub(at) < unsentFor {
		return errUnsent
	}
	within := func(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }
	d.drop(d.patience, func(name string, _ *held) bool { return !within(name, from) && !within(name, to) })
	err = d.fs.Rename(ctx, from, to)
	if replace && mountfs.Classify(err) == mountfs.ErrExists {
		if err = d.fs.Remove(ctx, to); err == nil {
			err = d.fs.Rename(ctx, from, to)
		}
	}
	if err != nil {
		return err
	}
	if !src.IsDir {
		d.renamed(ctx, from, to)
	}
	return nil
}

var errUnsent = errors.New("a file in this folder has not reached the server")

func (d *drive) remove(ctx context.Context, name string) error {
	err := d.fs.RemoveOnClose(ctx, name)
	if err != nil {
		return err
	}
	d.drop(d.patience, func(n string, _ *held) bool { return n != name && !strings.HasPrefix(n, name+"/") })
	d.mu.Lock()
	delete(d.seen, name)
	d.mu.Unlock()
	return nil
}

// isLitter reports whether name is one of the system's own files that is kept
// here (mountfs.FS.Litter), or would be if it were made now.
func (d *drive) isLitter(ctx context.Context, name string) bool {
	if !oslitter.Is(name) {
		return false
	}
	if _, ok := d.fs.Litter().Stat(name); ok {
		return true
	}
	_, err := d.fs.Stat(ctx, name)
	return mountfs.Classify(err) == mountfs.ErrNotFound
}

// ─────────────────────────── what the system knows ────────────────────────

// gave: the system has this version's content now.
func (d *drive) gave(name string, st *cliclient.Stat) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.seen[name]
	s.got = st
	d.remember(name, s)
}

func (d *drive) lastGiven(name string) *cliclient.Stat {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.seen[name].got
}

// remember keeps s. mu is held.
func (d *drive) remember(name string, s seen) {
	if _, had := d.seen[name]; !had && len(d.seen) >= seenMax {
		for other := range d.seen { // any
			delete(d.seen, other)
			break
		}
	}
	d.seen[name] = s
}

// renamed: what the system has of a file goes with it. The rename may have
// given it another date.
func (d *drive) renamed(ctx context.Context, from, to string) {
	d.mu.Lock()
	s := d.seen[from]
	delete(d.seen, from)
	t := d.seen[to]
	t.got = nil
	d.remember(to, t)
	d.mu.Unlock()
	if s.got == nil {
		return
	}
	if st, err := d.fs.Stat(ctx, to); err == nil && st.Size == s.got.Size {
		d.gave(to, st)
	}
}

// date is the date st is shown with. Another version is never shown with the
// second of the one before it: the clients compare the two to know whether
// what they have is still the file.
func (d *drive) date(name string, st *cliclient.Stat) time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.seen[name]
	switch at := st.ModTime.Truncate(time.Second); {
	case s.shown.IsZero():
		s.shown = at
	case sameVersion(&s.is, st):
		return s.shown
	case at.After(s.shown) || s.shown.Sub(at) > time.Hour:
		s.shown = at
	default:
		s.shown = s.shown.Add(time.Second)
	}
	s.is = *st
	d.remember(name, s)
	return s.shown
}

// tooLarge tells the person, once, that the system will not open this file on
// this drive. All it does itself is ask for the file by name, or lock it and
// let go again (measured), and show an error that names no way out.
func (d *drive) tooLarge(ctx context.Context, name string) {
	if d.limit <= 0 {
		return
	}
	st, err := d.fs.Stat(ctx, name)
	if err != nil || st.IsDir || st.Size <= d.limit {
		return
	}
	d.mu.Lock()
	said := d.told[name]
	d.told[name] = true
	d.mu.Unlock()
	if said {
		return
	}
	text, ways := "server.mount.too_large", []mountfs.NoticeAction{mountvia.ActionOpenInFilex, mountvia.ActionRaiseLimit}
	if d.limit >= limitMax {
		text, ways = "server.mount.too_large_anyhow", ways[:1]
	}
	d.say(mountvia.Notice{
		Kind: mountvia.KindTooLarge,
		Path: name,
		Text: srvtext.Text(d.lang, text, srvtext.Vars{
			"path": name, "limit": srvtext.Bytes(d.lang, d.limit), "system": systemName(),
		}),
		Actions: ways,
	})
}
