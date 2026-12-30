package mountfs

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
)

// Telling others that a document is being edited here (GitHub #203).
//
// A program that opens a document for writing gets a lock on it at the server
// first. Somebody else who has it is the reason the open is refused: the
// program then opens the document for reading, as from any network drive, and
// the window `filex mount` runs in says who it is.
//
// ⚠ A lock is a warning and no guard. Keeping two saves apart is done by the
// versions (save.go, replace.go), with or without one: a lock that was lost,
// or could not be asked for, refuses no save, and a server without locks
// changes nothing but that nobody is told.
//
// ⚠ It belongs to the document's NAME, as on the server, and never follows a
// file. Office renames the document away and a new file onto its name at every
// save, and the name is what the next person opens. So nothing here hooks into
// a rename: every second the open files say which names are being edited
// (usage), and what is held is made to agree with that (tick).

// LockMode is which files are locked while they are open for writing.
type LockMode string

const (
	LocksOff LockMode = ""
	// LocksDocuments is the files people edit in a program that holds them
	// open. ⚠ Not every file: FUSE does not say whether a program lets others
	// write meanwhile, so a log two computers append to looks like a document.
	LocksDocuments LockMode = "documents"
	LocksAll       LockMode = "all"
)

// ParseLockMode reads the command's --locks.
func ParseLockMode(s string) (LockMode, error) {
	switch s {
	case "documents", "all":
		return LockMode(s), nil
	case "off":
		return LocksOff, nil
	}
	return LocksOff, fmt.Errorf("--locks is documents, all or off, not %q", s)
}

const (
	// lockLinger is how long a lock outlives the last open file: a program
	// closes a document and opens it again while it saves. The server may say
	// another time (file_locks.release_seconds).
	lockLinger = 30 * time.Second
	// lockLingerMin is the shortest one: shorter, and a save that closes the
	// document lets somebody else in halfway.
	lockLingerMin = 5 * time.Second
	// lockNewAfter is how long a new file is open before it is locked, so that
	// copying a folder in asks for none.
	lockNewAfter = 2 * time.Second
	// lockAsk bounds one request: an open waits for it.
	lockAsk = 10 * time.Second
	// lockAgain is when a lock that could not be asked for is asked for again,
	// and lockRenewAgain a renewal.
	lockAgain      = time.Minute
	lockRenewAgain = 10 * time.Second
	// lockRenew is how often to renew when the server does not say.
	lockRenew = time.Minute
	// lockSaidFor is how long the same thing is not said again.
	lockSaidFor = time.Minute
	// lockOffFor is how long a server that has no locks is not asked again. It
	// may be updated, and one such answer can come from something in between.
	lockOffFor = 12 * time.Minute
)

// errEdited is a file somebody else is editing.
var errEdited = errors.New("mountfs: somebody else is editing the file")

var documentExts = func() map[string]bool {
	m := map[string]bool{}
	for _, e := range strings.Fields(`
		doc docx docm dot dotx dotm rtf
		xls xlsx xlsm xlsb xlt xltx xltm
		ppt pptx pptm pps ppsx ppsm pot potx potm
		odt ods odp odg odf ott ots otp fodt fods fodp
		vsd vsdx vsdm mpp pub hwp hwpx`) {
		m["."+e] = true
	}
	return m
}()

// locks is what this mount holds, or meant to. mu is a leaf like the ledger's:
// no other lock is taken and nothing is asked while it is held.
type locks struct {
	fs *FS

	mu sync.Mutex
	// off: the server has none, and is not asked before then. offSaid: that
	// was said, since it last had them.
	off     time.Time
	offSaid bool
	held    map[string]*lock
	said    map[string]time.Time
	// silent: the server could not be asked, and that has been said.
	silent bool
	// ahead moves the clock, for tests.
	ahead time.Duration
}

// lock is a document being edited here.
type lock struct {
	// token is "" when it is edited without one: refused while it was open
	// already, lost, or not to be had. again is then when to ask once more,
	// the zero time for never.
	token string
	again time.Time
	due   time.Time // of the next renewal
	every time.Duration
	// linger is how long it outlives the last open file, as the server said.
	linger time.Duration
	// told: that others are not told of it, or who has it, has been said.
	told bool
	// idle is since when no program here has it open, zero while one does.
	idle time.Time
	// busy is closed when the request about it is over; nil when there is none.
	busy chan struct{}
}

func newLocks(f *FS) *locks {
	return &locks{fs: f, held: map[string]*lock{}, said: map[string]time.Time{}}
}

// now has no monotonic part: that one stands still while a computer sleeps,
// and the lease at the server does not.
func (k *locks) now() time.Time {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.at()
}

func (k *locks) at() time.Time { return time.Now().Round(0).Add(k.ahead) }

// come reports whether the moment at, which was set no more than within ahead,
// is there. ⚠ One that is further away than that is there too: the clock was
// set back since, and would keep it away for as long.
func come(now, at time.Time, within time.Duration) bool {
	return !now.Before(at) || at.Sub(now) > within
}

// isOff reports whether the server is not to be asked now. k.mu is held.
func (k *locks) isOff(now time.Time) bool {
	if !k.off.IsZero() && come(now, k.off, lockOffFor) {
		k.off = time.Time{}
	}
	return !k.off.IsZero()
}

// none: the server answered that it has no locks. What is held is kept, and
// renewed or taken again when it is asked the next time.
func (k *locks) none() {
	k.mu.Lock()
	k.off = k.at().Add(lockOffFor)
	said := k.offSaid
	k.offSaid = true
	k.mu.Unlock()
	if !said {
		k.fs.notice("This server does not keep track of who is editing a file: nobody is told what is open here, and you are not told what others have open")
	}
}

// covers reports whether the file at p is locked at all. The files programs
// keep beside a document (`~$plan.docx`, `.~lock.plan.odt#`) never are.
func (k *locks) covers(p string) bool {
	if k.fs.cfg.ReadOnly || k.fs.isRoot(p) {
		return false
	}
	name := path.Base(p)
	if strings.HasPrefix(name, "~") || strings.HasPrefix(name, ".") {
		return false
	}
	ext := strings.ToLower(path.Ext(name))
	switch k.fs.cfg.Locks {
	case LocksAll:
		return ext != ".tmp"
	case LocksDocuments:
		return documentExts[ext]
	}
	return false
}

// take gets the lock on p for a program that is about to open it for writing.
// An error is that somebody else has it.
func (k *locks) take(ctx context.Context, p string) error {
	if !k.covers(p) {
		return nil
	}
	for {
		k.mu.Lock()
		if k.isOff(k.at()) {
			k.mu.Unlock()
			return nil
		}
		l := k.held[p]
		if l == nil {
			l = &lock{idle: k.at(), busy: make(chan struct{})}
			k.held[p] = l
			k.mu.Unlock()
			who := k.ask(ctx, p, l, false)
			if who == nil {
				return nil
			}
			k.say(p, fmt.Sprintf("%s: %s. It can be opened for reading here, and edited once it is closed there", p, editing(*who)))
			return errEdited
		}
		if l.busy == nil {
			// Edited here already, with a lock or without.
			if !l.idle.IsZero() {
				l.idle = k.at()
			}
			k.mu.Unlock()
			return nil
		}
		busy := l.busy
		k.mu.Unlock()
		select {
		case <-busy:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// ask asks the server for the lock l on p, which is busy, and answers who has
// it instead, unless that was said of l before. open: programs have the file open, and keep it whatever the
// answer is.
func (k *locks) ask(ctx context.Context, p string, l *lock, open bool) *cliclient.FileLockHolder {
	remote, _ := k.fs.remoteOf(p)
	ctx, cancel := context.WithTimeout(ctx, lockAsk)
	defer cancel()
	got, err := k.fs.cfg.Client.TakeFileLock(ctx, remote, k.fs.cfg.Computer, k.fs.cfg.Device)

	k.mu.Lock()
	now := k.at()
	l.token, l.again = "", time.Time{}
	var who *cliclient.FileLockHolder
	var locked *cliclient.FileLockedError
	var refused *cliclient.APIError
	first, told := false, l.told
	switch {
	case err == nil:
		l.every, l.linger = renewEvery(got), time.Duration(got.ReleaseSeconds)*time.Second
		l.token, l.due, l.told = got.Token, now.Add(l.every), false
		k.silent, k.offSaid = false, false
	case errors.As(err, &locked) && k.ours(locked.Holder):
		// Left by a mount that was killed, or by a request whose answer never
		// came. It ends by itself.
		l.again = now.Add(lockAgain)
	case errors.As(err, &locked):
		who = &locked.Holder
		if !open {
			delete(k.held, p)
		}
		// Once it is closed there, the lock is this one's after all.
		l.again, l.told = now.Add(lockAgain), true
	case errors.Is(err, cliclient.ErrNoFileLocks):
		l.again = now.Add(lockAgain) // and not before the server is asked at all
	case errors.As(err, &refused) && refused.Status < 500:
		// Not for this account, or too many of them already (429).
		l.again, l.told = now.Add(lockAgain), true
	default:
		l.again = now.Add(lockAgain)
		first, k.silent = !k.silent, true
	}
	close(l.busy)
	l.busy = nil
	k.mu.Unlock()

	switch {
	case errors.Is(err, cliclient.ErrNoFileLocks):
		k.none()
	case refused != nil && refused.Status == 429 && !told:
		k.say("", fmt.Sprintf("%s is open without a lock, so others are not told: %s", p, refused.Message))
	case first:
		k.fs.notice(fmt.Sprintf("%s is open without a lock, so others are not told: the server could not be asked for one (%v)", p, err))
	}
	if told {
		return nil // said before; asking again is quiet
	}
	return who
}

func renewEvery(l *cliclient.FileLock) time.Duration {
	if l.RenewSeconds > 0 {
		return time.Duration(l.RenewSeconds) * time.Second
	}
	return lockRenew
}

// lingers is how long l is kept once the file is closed.
func (l *lock) lingers() time.Duration {
	if l.linger <= 0 {
		return lockLinger
	}
	return max(l.linger, lockLingerMin)
}

// ours reports whether a lock is this computer's own, from another run. The
// name as well as the id: two computers may share a home folder.
func (k *locks) ours(h cliclient.FileLockHolder) bool {
	return h.Mine && h.Client == "mount" && h.Label != "" && h.Label == k.fs.cfg.Computer && h.Device == k.fs.cfg.Device
}

// guard asks before p is renamed, deleted or replaced through this mount. An
// error is that somebody else is editing it. Unlike an open it takes nothing:
// the file is no longer there afterwards.
func (k *locks) guard(ctx context.Context, p, what string) error {
	if !k.covers(p) {
		return nil
	}
	k.mu.Lock()
	skip := k.isOff(k.at()) || k.held[p] != nil // edited here, and so not there
	k.mu.Unlock()
	if skip {
		return nil
	}
	remote, _ := k.fs.remoteOf(p)
	ctx, cancel := context.WithTimeout(ctx, lockAsk)
	defer cancel()
	who, err := k.fs.cfg.Client.FileLockOn(ctx, remote)
	if errors.Is(err, cliclient.ErrNoFileLocks) {
		k.none()
	}
	if err != nil || who == nil || k.ours(*who) {
		return nil
	}
	k.say(what+p, fmt.Sprintf("%s: %s, so it was not %s", p, editing(*who), what))
	return errEdited
}

// editing is who has a file, and since when.
func editing(h cliclient.FileLockHolder) string {
	who := h.Name + " has been editing it"
	switch {
	case h.Mine && h.Label != "":
		who = "you have it open for editing on " + h.Label
	case h.Mine:
		who = "you have it open for editing somewhere else"
	case h.Name == "":
		who = "somebody has been editing it"
	}
	if h.Since.IsZero() {
		return who
	}
	since, form := h.Since.Local(), "15:04"
	if since.Format(time.DateOnly) != time.Now().Format(time.DateOnly) {
		form = "2006-01-02 15:04"
	}
	return who + " since " + since.Format(form)
}

// say is notice, once a minute for each about: a program that is refused tries
// again at once, and several times.
func (k *locks) say(about, msg string) {
	k.mu.Lock()
	now := k.at()
	last, known := k.said[about]
	if known && !come(now, last.Add(lockSaidFor), lockSaidFor) {
		k.mu.Unlock()
		return
	}
	if len(k.said) >= 256 {
		clear(k.said)
	}
	k.said[about] = now
	k.mu.Unlock()
	k.fs.notice(msg)
}

// usage is what the open files say is being edited.
type usage struct {
	// writing: names with a file open for writing, and when it was made here
	// (zero: it was there before).
	writing map[string]time.Time
	// owners are the `~$` files programs hold beside a document they have
	// loaded and closed, sending the files being uploaded.
	owners, sending []string
}

func (f *FS) usage() usage {
	u := usage{writing: map[string]time.Time{}}
	f.openMu.Lock()
	defer f.openMu.Unlock()
	for c := range f.open {
		c.mu.Lock()
		if !c.gone && (c.writing > 0 || c.dirty) {
			u.writing[c.path] = c.born
			if strings.HasPrefix(path.Base(c.path), "~$") {
				u.owners = append(u.owners, c.path)
			}
		}
		if c.ending > 0 {
			u.sending = append(u.sending, c.path)
		}
		c.mu.Unlock()
	}
	return u
}

// owned reports whether a program holds its owner file of the document p open.
// Word leaves up to two letters of a long name out: `~$port.docx`.
func (u usage) owned(p string) bool {
	for _, o := range u.owners {
		rest := strings.TrimPrefix(path.Base(o), "~$")
		doc := path.Base(p)
		if rest != "" && path.Dir(o) == path.Dir(p) && strings.HasSuffix(doc, rest) && len([]rune(doc))-len([]rune(rest)) <= 2 {
			return true
		}
	}
	return false
}

// away reports whether the document p has left its name for a moment: it is
// being saved. However long the new file takes to upload, it still is.
func (f *FS) away(p string, u usage, now time.Time) bool {
	left, late := f.ledger.away(p, now)
	if !left || !late {
		return left
	}
	for _, s := range u.sending {
		if path.Dir(s) == path.Dir(p) && f.ledger.madeFor(s, p) {
			return true
		}
	}
	return false
}

// tick makes the locks agree with the open files. One at a time (KeepLocks).
func (k *locks) tick(ctx context.Context) {
	f := k.fs
	u, now := f.usage(), k.now()

	// Asked before k.mu is taken: it is a leaf.
	k.mu.Lock()
	off := k.isOff(now)
	names := make([]string, 0, len(k.held))
	for p := range k.held {
		names = append(names, p)
	}
	k.mu.Unlock()
	used := map[string]bool{}
	for _, p := range names {
		_, open := u.writing[p]
		used[p] = open || u.owned(p) || f.away(p, u, now)
	}
	var fresh []string
	for p, born := range u.writing {
		if k.covers(p) && (born.IsZero() || come(now, born.Add(lockNewAfter), lockNewAfter)) && !f.ledger.aside(p, now) {
			fresh = append(fresh, p)
		}
	}

	over := map[string]*lock{}
	renew := map[string]*lock{} // by token
	due := false
	k.mu.Lock()
	for _, p := range names {
		l := k.held[p]
		if l == nil || l.busy != nil {
			continue
		}
		switch {
		case used[p]:
			l.idle = time.Time{}
		case l.idle.IsZero(), l.idle.After(now): // the clock was set back
			l.idle = now
		case now.Sub(l.idle) >= l.lingers():
			if l.token == "" {
				delete(k.held, p)
				continue
			}
			if off {
				continue
			}
			l.busy = make(chan struct{})
			over[p] = l
			continue
		}
		if l.token != "" {
			renew[l.token] = l
			due = due || come(now, l.due, max(l.every, lockRenewAgain))
		}
	}
	k.mu.Unlock()
	if off {
		return
	}

	if len(over) > 0 {
		k.release(ctx, over)
	}
	if due {
		k.renew(ctx, renew)
	}

	// What is open and has no lock yet, and what may ask again.
	ask := map[string]*lock{}
	k.mu.Lock()
	now = k.at()
	if k.isOff(now) { // the renewal found that
		k.mu.Unlock()
		return
	}
	for _, p := range fresh {
		if k.held[p] == nil {
			l := &lock{busy: make(chan struct{})}
			k.held[p], ask[p] = l, l
		}
	}
	for p, l := range k.held {
		if l.busy == nil && l.token == "" && l.idle.IsZero() && !l.again.IsZero() && come(now, l.again, lockAgain) {
			l.busy = make(chan struct{})
			ask[p] = l
		}
	}
	k.mu.Unlock()
	for p, l := range ask {
		k.mu.Lock()
		if k.isOff(k.at()) { // one of the others found that
			l.again = k.at()
			close(l.busy)
			l.busy = nil
			k.mu.Unlock()
			continue
		}
		k.mu.Unlock()
		if who := k.ask(ctx, p, l, true); who != nil {
			k.say(p, fmt.Sprintf("%s: %s. It is open for editing here too: if both of you save, both versions are kept", p, editing(*who)))
		}
	}
}

// release gives the locks of over back, which are busy. One that cannot be
// given back runs out by itself.
func (k *locks) release(ctx context.Context, over map[string]*lock) {
	tokens := make([]string, 0, len(over))
	for _, l := range over {
		tokens = append(tokens, l.token)
	}
	ctx, cancel := context.WithTimeout(ctx, lockAsk)
	defer cancel()
	_ = k.fs.cfg.Client.ReleaseFileLocks(ctx, tokens)
	k.mu.Lock()
	defer k.mu.Unlock()
	for p, l := range over {
		delete(k.held, p)
		close(l.busy)
		l.busy = nil
	}
}

// renew renews all locks at once, and says which are gone.
func (k *locks) renew(ctx context.Context, held map[string]*lock) {
	tokens := make([]string, 0, len(held))
	for t := range held {
		tokens = append(tokens, t)
	}
	ctx, cancel := context.WithTimeout(ctx, lockAsk)
	defer cancel()
	answers, err := k.fs.cfg.Client.RenewFileLocks(ctx, tokens)

	type gone struct{ p, why, by string }
	var lost []gone
	k.mu.Lock()
	now := k.at()
	for _, l := range held {
		l.due = now.Add(lockRenewAgain) // for those without an answer
	}
	names := map[*lock]string{}
	for p, l := range k.held {
		names[l] = p
	}
	for _, a := range answers {
		l := held[a.Token]
		if l == nil {
			continue
		}
		if a.Lost == "" {
			l.due = now.Add(l.every)
			k.offSaid = false // it has locks: when that ends it is news again
			continue
		}
		l.token, l.again = "", time.Time{}
		if a.Lost == "expired" {
			l.again = now // nobody has it: the computer slept, or was offline
			continue
		}
		if a.Lost != "broken" { // somebody meant that
			l.again, l.told = now.Add(lockAgain), true
		}
		if l.idle.IsZero() {
			lost = append(lost, gone{names[l], a.Lost, a.By})
		}
	}
	k.mu.Unlock()
	if errors.Is(err, cliclient.ErrNoFileLocks) {
		k.none()
	}

	for _, g := range lost {
		by := g.by
		if by == "" {
			by = "somebody"
		}
		switch g.why {
		case "taken":
			k.fs.notice(fmt.Sprintf("%s: the connection was lost for a while, and %s is editing it now. If both of you save, both versions are kept", g.p, by))
		case "denied":
			k.fs.notice(g.p + ": you may no longer change this file, so the server may refuse what you save")
		default:
			k.fs.notice(fmt.Sprintf("%s: %s removed your lock on it, so others can edit it now. If both of you save, both versions are kept", g.p, by))
		}
	}
}

// KeepLocks looks after the locks until ctx ends, and gives them back then.
// Without it a lock ends when its lease does.
func (f *FS) KeepLocks(ctx context.Context) {
	k := f.locks
	if f.cfg.ReadOnly || f.cfg.Locks == LocksOff {
		<-ctx.Done()
		return
	}
	every := time.NewTicker(time.Second)
	defer every.Stop()
	for {
		select {
		case <-ctx.Done():
			over := map[string]*lock{}
			k.mu.Lock()
			for p, l := range k.held {
				if l.token != "" && l.busy == nil {
					l.busy = make(chan struct{})
					over[p] = l
				}
			}
			k.mu.Unlock()
			if len(over) > 0 {
				k.release(context.WithoutCancel(ctx), over)
			}
			return
		case <-every.C:
			k.tick(ctx)
		}
	}
}
