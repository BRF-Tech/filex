package mountfs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/localname"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

// Putting a written file back on the server.
//
// ⚠⚠ Nothing is overwritten that this mount has not seen. A save replaces the
// version the file was opened as, and no other: the upload names that version
// as its precondition, and the server refuses it when somebody has saved
// another one since. Then both are kept, the way the sync keeps both: the
// server's file stays under the name, and this one is uploaded beside it as
// `plan (conflict 2026-12-20 15.04).txt`. The program is told its close failed,
// because the file of that name is not what it wrote. A program that saves by
// putting a new file in the document's place is replace.go's.

// compareMax is the largest file that is fetched to see whether a newer
// version is really another one.
const compareMax = 64 << 20

// save uploads the spool when it is newer than the server. The caller holds
// wr, so nobody writes meanwhile. A failure leaves everything as it was, for
// the next close to try again.
func (c *content) save(ctx context.Context) error {
	err := c.trySave(ctx)
	c.mu.Lock()
	c.failed = err
	c.mu.Unlock()
	return err
}

func (c *content) trySave(ctx context.Context) error {
	c.mu.Lock()
	p, size, todo := c.path, c.size, c.dirty && !c.gone
	c.sent = time.Now()
	c.mu.Unlock()
	if !todo {
		return nil
	}
	c.settle()
	f := c.fs
	remote, _ := f.remoteOf(p)
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil {
		return err
	}
	for range 3 {
		now, _, err := f.version(ctx, remote)
		expect := ""
		switch {
		case Classify(err) == ErrNotFound:
			// Renamed on the server meanwhile: it is saved under its new name.
			c.mu.Lock()
			there := c.there
			c.mu.Unlock()
			if there {
				if to := f.movedTo(ctx, p); to != "" && to != p {
					return c.trySave(ctx)
				}
			}
			if err := f.rooted(ctx, there); err != nil {
				return err
			}
			// Made here - or deleted on the server meanwhile, and an edit
			// outlives a delete.
			expect = "none"
		case err != nil:
			return err
		default:
			how, err := c.compare(ctx, remote, now)
			if err != nil {
				return err
			}
			switch how {
			case theirsMoved:
				continue
			case theirsIsOurs:
				c.saved(now)
				return nil
			case theirsIsNew:
				return c.saveBeside(ctx, rp)
			}
			if expect, err = f.expect(ctx, remote, now); err != nil {
				return err
			}
		}
		raw, err := c.send(ctx, rp.Dir(), rp.Base(), expect, size)
		if errors.Is(err, cliclient.ErrPreconditionFailed) {
			continue
		}
		if err != nil {
			return err
		}
		c.saved(f.uploaded(ctx, raw, remote, rp.Base(), size))
		return nil
	}
	// It changes faster than it can be compared.
	return c.saveBeside(ctx, rp)
}

// send uploads the spool, size bytes long, as name in dir.
func (c *content) send(ctx context.Context, dir cliclient.RemotePath, name, expect string, size int64) ([]byte, error) {
	turn := func(on bool) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.sending = on
		c.up.Store(0)
	}
	turn(true)
	defer turn(false)
	ctx = cliclient.WithProgress(ctx, c.up.Store)
	if sp := c.spool; sp.folder != nil {
		return sp.folder.UploadContent(ctx, io.NewSectionReader(sp, 0, size), size, dir, name, expect)
	}
	return c.fs.cfg.Client.UploadTo(ctx, c.spool.name, dir, name, expect)
}

// How the server's file compares with the one that was opened.
type theirs int

const (
	theirsIsBase theirs = iota // the version this one was made from
	theirsIsOurs               // already what is being saved: an upload whose answer was lost
	theirsIsNew                // somebody else's save
	theirsMoved                // changed again while it was being read
)

// compare says what the server's file at remote, now, is to c.
func (c *content) compare(ctx context.Context, remote string, now cliclient.FileVersion) (theirs, error) {
	c.mu.Lock()
	base, there, size, baseSum := c.ver, c.there, c.size, c.baseSum
	c.mu.Unlock()
	// Size and date are the version's whole name, and where the date has whole
	// seconds - the storage keeps no finer one, or a server before 0.72 does not
	// say it - two saves can share it.
	same := there && base.Same(now)
	if (same && base.SameForSure(now)) || (there && base.SameBytes(now)) {
		return theirsIsBase, nil
	}
	if now.Size <= compareMax && (now.Size == size || (baseSum != nil && now.Size == base.Size)) {
		sum, err := c.fs.sumOf(ctx, remote, now)
		var changed *cliclient.VersionChangedError
		if errors.As(err, &changed) || Classify(err) == ErrNotFound {
			return theirsMoved, nil
		}
		if err != nil {
			return theirsIsNew, err
		}
		if baseSum != nil && bytes.Equal(sum, baseSum) {
			return theirsIsBase, nil // dated anew, not changed
		}
		ours, err := c.spool.sum(sha256.New(), size)
		if err != nil {
			return theirsIsNew, err
		}
		if bytes.Equal(sum, ours) {
			return theirsIsOurs, nil
		}
		if baseSum != nil {
			return theirsIsNew, nil
		}
	}
	if same {
		return theirsIsBase, nil
	}
	return theirsIsNew, nil
}

// sumOf is the digest of one version of a remote file.
func (f *FS) sumOf(ctx context.Context, remote string, ver cliclient.FileVersion) ([]byte, error) {
	h := sha256.New()
	for off := int64(0); off < ver.Size; off += f.cfg.BlockSize {
		b, err := f.cfg.Client.ReadRangeOf(ctx, remote, off, min(f.cfg.BlockSize, ver.Size-off), ver)
		if err != nil {
			return nil, err
		}
		h.Write(b)
	}
	return h.Sum(nil), nil
}

// expect is the precondition that names the version now. A server before 0.72
// does not say it with the file, and an upload on its way to its storage has a
// date of its own; the folder's listing has the one the server checks.
func (f *FS) expect(ctx context.Context, remote string, now cliclient.FileVersion) (string, error) {
	if e := now.Expect(); e != "" {
		return e, nil
	}
	st, err := f.cfg.Client.StatPath(ctx, remote)
	if err != nil {
		return "", err
	}
	return st.Version().String(), nil
}

// uploaded is the version an upload made: its answer says it, or the server is
// asked.
func (f *FS) uploaded(ctx context.Context, raw []byte, remote, name string, size int64) cliclient.FileVersion {
	if e := cliclient.ListedIn(raw, name); e != nil && e.Size == size {
		return e.Version()
	}
	if v, _, err := f.version(ctx, remote); err == nil && v.Size == size {
		return v
	}
	return cliclient.FileVersion{Size: size} // unknown: the next save compares
}

// saved records that the server holds what the spool holds, as ver.
func (c *content) saved(ver cliclient.FileVersion) { c.savedAs(ver, TransferUploaded) }

func (c *content) savedAs(ver cliclient.FileVersion, how TransferState) {
	var sum []byte
	if ver.Size <= compareMax {
		sum, _ = c.spool.sum(sha256.New(), ver.Size)
	}
	c.mu.Lock()
	c.there, c.dirty, c.baseSum = true, false, sum
	c.become(ver)
	c.now.sum = sum
	p, now, sent, by := c.path, c.now, c.sent, slices.Collect(maps.Keys(c.writers))
	rev := c.fs.revision()
	c.writers = nil
	c.dropKept()
	c.mu.Unlock()
	c.unrecord()
	c.fs.ledger.uploaded(p, by, now, sent)
	c.fs.wrote(rev, p, statOf(p, ver))
	c.fs.transferred(p, how, ver.Size)
	c.fs.did(Deed{Kind: Modified, Path: p, Version: ver})
}

// saveBeside keeps both versions: the server's under its name, this one next
// to it. The open file is the second one from then on.
func (c *content) saveBeside(ctx context.Context, rp cliclient.RemotePath) error {
	f := c.fs
	c.mu.Lock()
	was, size := c.path, c.size
	c.mu.Unlock()
	name, raw, err := c.sendBeside(ctx, rp, size)
	if err != nil {
		return err
	}
	now := path.Join(path.Dir(was), name)
	f.Forget(was)
	f.openMu.Lock()
	c.mu.Lock()
	if f.current[was] == c {
		delete(f.current, was)
	}
	f.current[now] = c
	c.path = now
	c.mu.Unlock()
	f.openMu.Unlock()
	c.savedAs(f.uploaded(ctx, raw, rp.Dir().Join(name).String(), name, size), TransferConflict)
	f.tellOther(ctx, was, name, false)
	f.notice(fmt.Sprintf("%s changed on the server while it was open here. Both are kept: the version saved here is %s", was, now))
	return errStale
}

// sendBeside uploads the spool next to rp, under the first name nobody has.
func (c *content) sendBeside(ctx context.Context, rp cliclient.RemotePath, size int64) (name string, raw []byte, err error) {
	at := time.Now()
	for n := 1; n <= 50; n++ {
		name = localname.Conflict(rp.Base(), at, n)
		raw, err = c.send(ctx, rp.Dir(), name, "none", size)
		if !errors.Is(err, cliclient.ErrPreconditionFailed) {
			return name, raw, err
		}
	}
	return "", nil, errStale
}

// tellOther has the server tell the person whose save this one met. Their
// program saw nothing of it, and nor did the window of their mount.
func (f *FS) tellOther(ctx context.Context, p, name string, theirsIsCopy bool) {
	remote, _ := f.remoteOf(p)
	f.cfg.Client.ConflictKept(ctx, remote, name, theirsIsCopy)
}

// keep writes down what could not be uploaded, when the last program that held
// it is gone: the file itself, or for one of an encrypted folder a folder with
// the encrypted file and the key file it opens with.
func (c *content) keep() {
	f, sp := c.fs, c.spool
	vars := srvtext.Vars{"path": c.called(), "reason": fmt.Sprint(c.failed)}
	say := func(code string) {
		n := Notice{Kind: NoticeKept, Path: c.called(), Text: srvtext.Text(f.cfg.Lang, "server.mount."+code, vars)}
		switch code {
		case "kept", "kept_encrypted":
			n.Copy, n.Sealed = vars["file"], code == "kept_encrypted"
			n.Actions = []NoticeAction{ActionRecover}
		case "kept_readable":
			n.Kind, n.Actions = NoticeKeptHere, []NoticeAction{ActionRecover}
		case "kept_spool":
			n.Kind = NoticeKeptHere
		}
		f.tellPerson(n)
	}
	at, err := c.copyHere()
	c.mu.Lock()
	size := c.size
	c.mu.Unlock()
	f.transferred(c.called(), TransferFailed, size)
	vars["file"] = at
	if err == nil {
		c.recordKept(at)
	}
	switch code, refusal := encryptionRefusal(c.failed); {
	case err != nil && c.staysHere():
		vars["error"] = err.Error()
		say("kept_spool")
	case err != nil:
		vars["error"] = err.Error()
		say("not_kept")
	case sp.folder != nil:
		say("kept_encrypted")
	case code == refusedPlaintext:
		// ⚠ What was to be encrypted lies here readable, and the person has to
		// know: they put it in that folder so that it would not.
		vars["reason"] = refusal.Message
		say("kept_readable")
	default:
		say("kept")
	}
}

// recordKept has the copy at be what is decided about later (recover.go).
func (c *content) recordKept(at string) {
	c.mu.Lock()
	it := c.item
	c.mu.Unlock()
	if it == nil {
		c.record()
	}
	c.mu.Lock()
	it, size, why := c.item, c.size, c.failed
	c.mu.Unlock()
	if it == nil {
		return
	}
	reason := ""
	if why != nil {
		reason = printable(why.Error())
	}
	if err := it.Keep(at, size, reason); err != nil {
		slog.Warn("mount: a file that could not be saved is not on the list of them", "file", at, "err", err)
		return
	}
	c.mu.Lock()
	c.item = nil // and discard leaves the record
	c.mu.Unlock()
}

// staysHere reports whether the spool itself is what is left of the file: it is
// whole on the disk and written down.
func (c *content) staysHere() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.leave = c.item != nil && c.item.IsReady()
	return c.leave
}

// Keep is what becomes of a save this mount could not even open the file for:
// r's size bytes, meant for p, stay on this computer and the person is told, as
// with any content the server does not take. why is the reason.
func (f *FS) Keep(p string, r io.Reader, size int64, why error) {
	c := &content{fs: f, path: normalize(p), size: size, failed: why}
	sp, err := f.newSpool(c.path)
	if _, locked := lockedFolder(why); err == nil && locked && sp.folder == nil {
		// Nothing here can encrypt it, and readable it must not lie about.
		sp.discard()
		err = errors.New("the folder is locked")
	}
	if err == nil {
		defer sp.discard()
		c.spool = sp
		_, err = io.Copy(io.NewOffsetWriter(sp, 0), io.LimitReader(r, size))
	}
	if err != nil {
		f.notice(srvtext.Text(f.cfg.Lang, "server.mount.not_kept", srvtext.Vars{"path": c.path, "reason": fmt.Sprint(why), "error": err.Error()}))
		return
	}
	c.keep()
}

// copyHere writes the content into the folder for what was not saved.
func (c *content) copyHere() (at string, err error) {
	name := path.Base(c.called())
	c.mu.Lock()
	sp, size := c.spool, c.size
	c.mu.Unlock()
	as, r := name, io.NewSectionReader(sp, 0, size)
	if sp.folder != nil && sp.folder.HidesNames() {
		name = "filex" // the name is a secret too: it is in the folder, encrypted
	}
	return c.fs.keepIn(name, func(at string) error {
		if sp.folder == nil {
			return writeNew(at, func(w io.Writer) error { _, err := io.Copy(w, r); return err })
		}
		if err := os.Mkdir(at, 0o700); err != nil {
			return err
		}
		if err := sp.folder.Keep(at, as, r, size); err != nil {
			return fmt.Errorf("%v", err) // not that at is taken, whatever it was
		}
		return nil
	})
}

// keepIn has put write to the first free name in the folder for what was not
// saved: the time, and name.
func (f *FS) keepIn(name string, put func(at string) error) (string, error) {
	if err := os.MkdirAll(f.cfg.UnsavedDir, 0o700); err != nil {
		return "", err
	}
	now := time.Now().Format("2006-01-02 15.04.05")
	for n := 1; ; n++ {
		as := name
		if n > 1 {
			as = localname.Numbered(name, n, runtime.GOOS)
		}
		at := filepath.Join(f.cfg.UnsavedDir, localname.Alias(now+" "+as, runtime.GOOS))
		if err := put(at); !errors.Is(err, os.ErrExist) || n >= 50 {
			return at, err
		}
	}
}

// writeNew makes a file only this account can read.
func writeNew(at string, put func(io.Writer) error) error {
	out, err := os.OpenFile(at, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	return errors.Join(put(out), out.Sync(), out.Close())
}

// printable is msg without what a terminal would act on: names in it are other
// people's (an account's, a file's), and could move the cursor, colour the
// window or turn the text around.
func printable(msg string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, msg)
}

// notice tells the person at this computer something no program will: Windows
// throws the answer to a close away, and most programs do not read it.
func (f *FS) notice(msg string) { f.tellPerson(Notice{Text: msg}) }

func (f *FS) tellPerson(n Notice) {
	n.Text, n.Copy = printable(n.Text), printable(n.Copy)
	if n.Copy != "" {
		slog.Warn("mount: "+n.Text, "copy", n.Copy)
	} else {
		slog.Warn("mount: " + n.Text)
	}
	if f.cfg.Notice != nil {
		f.cfg.Notice(n)
	}
}
