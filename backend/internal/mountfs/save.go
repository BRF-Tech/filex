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
		raw, err := f.cfg.Client.UploadTo(ctx, c.spool.name, rp.Dir(), rp.Base(), expect)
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
	return cliclient.FileVersion{Size: st.Size, ModTime: st.ModTime}.String(), nil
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
func (c *content) saved(ver cliclient.FileVersion) {
	var sum []byte
	if ver.Size <= compareMax {
		sum, _ = c.spool.sum(sha256.New(), ver.Size)
	}
	c.mu.Lock()
	c.there, c.dirty, c.baseSum = true, false, sum
	c.become(ver)
	c.now.sum = sum
	p, now, sent, by := c.path, c.now, c.sent, slices.Collect(maps.Keys(c.writers))
	c.writers = nil
	c.mu.Unlock()
	c.fs.ledger.uploaded(p, by, now, sent)
	c.fs.Forget(p)
	c.fs.putAttr(p, statOf(p, ver), nil)
}

// saveBeside keeps both versions: the server's under its name, this one next
// to it. The open file is the second one from then on.
func (c *content) saveBeside(ctx context.Context, rp cliclient.RemotePath) error {
	f := c.fs
	at := time.Now()
	for n := 1; n <= 50; n++ {
		name := localname.Conflict(rp.Base(), at, n)
		raw, err := f.cfg.Client.UploadTo(ctx, c.spool.name, rp.Dir(), name, "none")
		if errors.Is(err, cliclient.ErrPreconditionFailed) {
			continue
		}
		if err != nil {
			return err
		}
		c.mu.Lock()
		was, size := c.path, c.size
		c.mu.Unlock()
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
		c.saved(f.uploaded(ctx, raw, rp.Dir().Join(name).String(), name, size))
		f.tellOther(ctx, was, name, false)
		f.notice(fmt.Sprintf("%s changed on the server while it was open here. Both are kept: the version saved here is %s", was, now))
		return errStale
	}
	return errStale
}

// tellOther has the server tell the person whose save this one met. Their
// program saw nothing of it, and nor did the window of their mount.
func (f *FS) tellOther(ctx context.Context, p, name string, theirsIsCopy bool) {
	remote, _ := f.remoteOf(p)
	f.cfg.Client.ConflictKept(ctx, remote, name, theirsIsCopy)
}

// keep writes down what could not be uploaded, when the last program that held
// it is gone.
func (c *content) keep() {
	f := c.fs
	name := time.Now().Format("2006-01-02 15.04.05") + " " + path.Base(c.path)
	dst, err := func() (string, error) {
		if err := os.MkdirAll(f.cfg.UnsavedDir, 0o700); err != nil {
			return "", err
		}
		for n := 1; ; n++ {
			as := name
			if n > 1 {
				as = localname.Numbered(name, n, runtime.GOOS)
			}
			at := filepath.Join(f.cfg.UnsavedDir, localname.Alias(as, runtime.GOOS))
			out, err := os.OpenFile(at, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if errors.Is(err, os.ErrExist) && n < 50 {
				continue
			}
			if err != nil {
				return "", err
			}
			_, err = io.Copy(out, io.NewSectionReader(c.spool, 0, c.size))
			return at, errors.Join(err, out.Close())
		}
	}()
	if err != nil {
		f.notice(fmt.Sprintf("%s could not be saved (%v), and neither could a copy on this computer (%v)", c.path, c.failed, err))
		return
	}
	f.notice(fmt.Sprintf("%s could not be saved (%v). What was written is in %s", c.path, c.failed, dst))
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
func (f *FS) notice(msg string) {
	msg = printable(msg)
	slog.Warn("mount: " + msg)
	if f.cfg.Notice != nil {
		f.cfg.Notice(msg)
	}
}
