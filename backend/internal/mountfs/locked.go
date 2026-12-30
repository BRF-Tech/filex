package mountfs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

// End-to-end encrypted folders in the mount.
//
// This package has no keys. Config.Client may be a view of the server that has
// (internal/e2eview), and that says here, in an error, that a folder is not
// unlocked, or that its key was changed elsewhere since it was. A program gets
// "permission denied" for both, at once: a file system call never waits for
// somebody to type a password. What is to be typed the person is told
// (Notice), and whoever asks for it calls UnlockedFolder when it is done.

// locker is an error that says which encrypted folder has to be unlocked, and
// whether it was before its key changed.
type locker interface {
	error
	LockedFolder() (root string, changed bool)
}

func lockedFolder(err error) (locker, bool) {
	var l locker
	return l, errors.As(err, &l)
}

// acrossBoundary: an encrypted folder's boundary is why err refused a move.
func acrossBoundary(err error) bool {
	if code, _ := encryptionRefusal(err); code == refusedBoundary {
		return true
	}
	var b interface{ Boundary() bool }
	return errors.As(err, &b) && b.Boundary()
}

// mayWrite asks a client that knows whether p could be saved at all.
//
// ⚠ Before anything is written, and not at the save: the copy of a file being
// written lies on this computer's disk, and only of a folder with a key is it
// known how to encrypt it.
func (f *FS) mayWrite(ctx context.Context, p string) error {
	c, ok := f.cfg.Client.(interface {
		MayWrite(ctx context.Context, remote string) error
	})
	if !ok || f.isRoot(p) {
		return nil
	}
	remote, _ := f.remoteOf(p)
	return c.MayWrite(ctx, remote)
}

// lockedAgain is how long the person is not told of the same folder again.
const lockedAgain = 10 * time.Minute

// sayLocked tells the person that a locked folder is why err happened.
func (f *FS) sayLocked(err error) {
	l, ok := lockedFolder(err)
	if !ok {
		return
	}
	root, changed := l.LockedFolder()
	kind, key := NoticeLocked, root
	if changed {
		kind, key = NoticeKeyChanged, root+"\x00changed"
	}
	f.mu.Lock()
	said := f.lockedSaid[key]
	again := time.Since(said) > lockedAgain
	if again {
		f.lockedSaid[key] = time.Now()
	}
	f.mu.Unlock()
	if !again {
		return
	}
	at := f.folderAt(root)
	f.tellPerson(Notice{Kind: kind, Path: at, Folder: root, Actions: []NoticeAction{ActionUnlock},
		Text: srvtext.Text(f.cfg.Lang, "server.mount."+string(kind), srvtext.Vars{"path": folderName(at, root)})})
}

// FolderLocked is told of the refusal err of an encrypted folder that nobody
// here has run into yet: its key was changed elsewhere. The person is told, and
// what is shown of the folder is asked for again.
func (f *FS) FolderLocked(err error) {
	l, ok := lockedFolder(err)
	if !ok {
		return
	}
	root, _ := l.LockedFolder()
	f.sayLocked(err)
	f.turned(f.folderAt(root))
}

// FolderAt is where the encrypted folder root, a path on the server, is in the
// mount; "/" when the whole mount lies in it.
func (f *FS) FolderAt(root string) string { return f.folderAt(root) }

// folderAt is where the server's folder remote is in the mount; the whole mount
// when that lies in it.
func (f *FS) folderAt(remote string) string {
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil {
		return "/"
	}
	if f.rootAdapter == "" {
		return normalize(rp.Adapter + "/" + rp.Rel)
	}
	if rp.Adapter == f.rootAdapter && within("/"+rp.Rel, "/"+f.rootRel) {
		return normalize(strings.TrimPrefix("/"+rp.Rel, "/"+f.rootRel))
	}
	return "/"
}

func folderName(at, root string) string {
	if at == "/" {
		return root
	}
	return at
}

// ─────────────────────────── waiting ───────────────────────────

// waits is the end of the last open file of c, whose folder is locked by now:
// it is written down here, encrypted, and saved when the folder is unlocked.
func (f *FS) waits(c *content, why error) {
	c.wr.Lock()
	defer c.wr.Unlock()
	at, err := c.copyHere()
	c.mu.Lock()
	c.dropKept()
	c.kept = at
	if err != nil {
		c.kept = ""
		_ = os.RemoveAll(at)
	}
	it, copied := c.item, c.kept
	c.mu.Unlock()
	if it != nil {
		it.Copied(copied)
	}
	f.sayLocked(why)
	l, _ := lockedFolder(why)
	root, _ := l.LockedFolder()
	vars := srvtext.Vars{"path": c.at(), "folder": folderName(f.folderAt(root), root), "file": at}
	code := "waiting"
	if err != nil {
		code, vars["error"] = "waiting_here", err.Error()
	}
	f.tellPerson(Notice{Kind: NoticeWaiting, Path: c.at(), Folder: root, Actions: []NoticeAction{ActionUnlock},
		Text: srvtext.Text(f.cfg.Lang, "server.mount."+code, vars)})
}

// Waiting are the files that are saved once their folder is unlocked.
func (f *FS) Waiting() []string {
	var out []string
	for _, c := range f.waitingIn("/") {
		out = append(out, c.at())
	}
	slices.Sort(out)
	return out
}

func (f *FS) waitingIn(dir string) []*content {
	return slices.DeleteFunc(f.opened(), func(c *content) bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return !c.waiting || !within(c.path, dir)
	})
}

// saveWaiting saves them. What cannot be saved goes on waiting.
func (f *FS) saveWaiting(ctx context.Context, dir string) error {
	var failed []error
	for _, c := range f.waitingIn(dir) {
		c.wr.Lock()
		err := c.save(ctx)
		c.wr.Unlock()
		c.mu.Lock()
		p, deleted := c.path, c.gone
		c.mu.Unlock()
		if err != nil && Classify(err) != ErrStale { // that one is saved too, beside
			failed = append(failed, fmt.Errorf("%s: %w", p, err))
			continue
		}
		if err == nil && !deleted {
			f.tellPerson(Notice{Kind: NoticeSaved, Path: p,
				Text: srvtext.Text(f.cfg.Lang, "server.mount.saved", srvtext.Vars{"path": p})})
		}
		if f.letGo(c, false) {
			c.discard()
		}
	}
	return errors.Join(failed...)
}

// letGo takes a waiting file out of the open ones; false when a program has
// opened it again, or it has something to save after all.
func (f *FS) letGo(c *content, dirty bool) bool {
	f.openMu.Lock()
	defer f.openMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.waiting || c.refs > 0 || (c.dirty && !c.gone && !dirty) {
		return false
	}
	c.waiting = false
	c.gone = c.gone || c.dirty
	delete(f.open, c)
	if f.current[c.path] == c {
		delete(f.current, c.path)
	}
	return true
}

// Shut is the end of the mount. What still waits stays on this computer, as
// the copy the person was told of.
func (f *FS) Shut() {
	for _, c := range f.waitingIn("/") {
		f.stay(c)
	}
	f.leaveHome()
}

// stay gives up a waiting file but for its copy.
func (f *FS) stay(c *content) {
	if !f.letGo(c, true) {
		return
	}
	if c.kept == "" {
		c.keep() // it could not be written before
	} else {
		c.recordKept(c.kept)
	}
	c.kept = ""
	c.discard()
}

// ─────────────────────────── unlocking and locking ───────────────────────────

// UnlockedFolder is told that the encrypted folder root (its path on the
// server) has just been unlocked: programs see its content from here on, and
// what waited for it is saved. The error is of what could not be.
func (f *FS) UnlockedFolder(ctx context.Context, root string) error {
	f.mu.Lock()
	delete(f.lockedSaid, root)
	delete(f.lockedSaid, root+"\x00changed")
	f.mu.Unlock()
	at := f.folderAt(root)
	f.turned(at)
	return f.saveWaiting(ctx, at)
}

// BusyError: the folder cannot be locked, because these files in it are open
// for writing.
type BusyError struct{ Paths []string }

func (e *BusyError) Error() string {
	return "still open for writing: " + strings.Join(e.Paths, ", ")
}

// OpenForWriting are the files at dir and under it that a program here has open
// for writing. One that is closed and still being uploaded is not among them.
func (f *FS) OpenForWriting(dir string) []string { return f.writers(normalize(dir), false) }

// closesLate is how long a file may still look open after its program has closed
// it: Windows tells a drive of the close a moment later.
const closesLate = 2 * time.Second

// StillWriting is OpenForWriting for who is about to refuse something because of
// it: somebody who saves, closes and detaches at once has nothing open.
func (f *FS) StillWriting(dir string) []string { return f.stillWriting(normalize(dir), false) }

func (f *FS) stillWriting(dir string, ending bool) []string {
	for until := time.Now().Add(closesLate); ; time.Sleep(50 * time.Millisecond) {
		if open := f.writers(dir, ending); len(open) == 0 || time.Now().After(until) {
			return open
		}
	}
}

func (f *FS) writers(dir string, ending bool) []string {
	var open []string
	for _, c := range f.opened() {
		c.mu.Lock()
		if within(c.path, dir) && !c.gone && (c.writing > 0 || (ending && c.ending > 0) || (c.dirty && c.refs > 0)) {
			open = append(open, c.path)
		}
		c.mu.Unlock()
	}
	slices.Sort(open)
	return slices.Compact(open)
}

// LockFolder has lock forget the keys of the encrypted folder root, once what
// was written in it is on the server. A file that is open for writing refuses
// it (*BusyError), and so does one that could not be saved, unless the folder
// needs its new password for that: the copy of it stays on this computer.
func (f *FS) LockFolder(ctx context.Context, root string, lock func()) error {
	at := f.folderAt(root)
	busy := func() error {
		if open := f.stillWriting(at, true); len(open) > 0 {
			return &BusyError{Paths: open}
		}
		return nil
	}
	if err := busy(); err != nil {
		return err
	}
	if err := f.saveWaiting(ctx, at); err != nil {
		if _, locked := lockedFolder(err); !locked {
			return err
		}
	}
	if err := busy(); err != nil {
		return err // while the others were being saved
	}
	for _, c := range f.waitingIn(at) {
		f.stay(c)
	}
	lock()
	remote, _ := f.remoteOf(at)
	f.blocks.dropIf(func(key string) bool {
		return key == remote || strings.HasPrefix(key, strings.TrimSuffix(remote, "/")+"/") || strings.HasPrefix(key, remote+"\x00")
	})
	f.turned(at)
	return nil
}

// turned: everything at dir and under it looks different from now on.
func (f *FS) turned(dir string) {
	f.changedUnder(dir)
	if dir != "/" {
		f.Changed(path.Dir(dir))
	}
}
