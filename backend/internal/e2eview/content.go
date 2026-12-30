package e2eview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/regfile"
)

// What is in a file. Two lengths meet here and nowhere else: a FileVersion that
// leaves this package has the content's as Size and the file's as Stored, one
// that goes to the server has the file's as Size (onServer).

// onServer is the version as the server knows it.
func onServer(v cliclient.FileVersion) cliclient.FileVersion {
	if v.Stored > 0 {
		v.Size, v.Stored = v.Stored, 0
	}
	return v
}

// knownHead is a file's opened header, by the file's path and version.
type knownHead struct {
	folder *Folder
	head   *e2edecrypt.FileHead
	// settled: the version names its content for good, so this is its header.
	// It does not right after a save (FileVersion.Settled).
	settled bool
	// proved: the last chunk has been opened, so the length is the content's.
	proved bool
}

func headKey(at string, ver cliclient.FileVersion) string {
	return at + "\x00" + onServer(ver).String()
}

func (v *View) headOf(at string, ver cliclient.FileVersion) knownHead {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.heads[headKey(at, ver)]
}

func (v *View) keepHead(at string, ver cliclient.FileVersion, k knownHead) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.heads) >= 4096 {
		clear(v.heads)
	}
	v.heads[headKey(at, ver)] = k
}

// forget drops what is known of a folder's files.
func (v *View) forget(f *Folder) {
	if f == nil {
		return
	}
	v.mu.Lock()
	for key, k := range v.heads {
		if k.folder == f {
			delete(v.heads, key)
		}
	}
	v.mu.Unlock()
	v.whole.drop(f)
}

// sizeOf is the content's length of a listed file, as well as a listing can
// say it: by its header when that has been read, else by the format a writer
// picks for the length. false when no encrypted file is that long.
func (v *View) sizeOf(at string, ver cliclient.FileVersion) (int64, bool) {
	if k := v.headOf(at, ver); k.head != nil {
		if n, err := k.head.PlainSize(onServer(ver).Size); err == nil {
			return n, true
		}
	}
	return e2edecrypt.PlainSizeOf(onServer(ver).Size)
}

// readHead reads and opens the header of one version of the file at.
func (v *View) readHead(ctx context.Context, at cliclient.RemotePath, p place, ver cliclient.FileVersion) (*e2edecrypt.FileHead, error) {
	ver = onServer(ver)
	if ver.Size <= 0 {
		return nil, e2edecrypt.ErrNotEncrypted
	}
	b, err := v.srv.ReadRangeOf(ctx, at.String(), 0, min(ver.Size, e2edecrypt.HeaderLen), ver)
	if err != nil {
		return nil, err
	}
	fmk, previous, err := p.folder.key(p.root.String())
	if err != nil {
		return nil, err
	}
	defer clear(fmk)
	defer clear(previous)
	return e2edecrypt.OpenFileHead(b, fmk, previous)
}

// describe is the server's version ver of a file as programs know it. It
// proves the length: a file cut at a chunk's end would otherwise be a shorter,
// good one until somebody reads its end.
func (v *View) describe(ctx context.Context, remote string, at cliclient.RemotePath, p place, ver cliclient.FileVersion) (cliclient.FileVersion, error) {
	stored := onServer(ver)
	k := v.headOf(at.String(), stored)
	if k.head == nil || !k.settled {
		head, err := v.readHead(ctx, at, p, stored)
		if err != nil {
			return ver, v.unopened(ctx, remote, p, err)
		}
		if k.head == nil || k.head.ID() != head.ID() {
			k = knownHead{folder: p.folder, head: head}
		}
		k.settled = stored.Settled()
	}
	size, err := k.head.PlainSize(stored.Size)
	if err != nil {
		return ver, v.unopened(ctx, remote, p, err)
	}
	if !k.proved {
		switch {
		case k.head.Stream():
			_, err = v.readStream(ctx, at, k.head, stored, size, max(size-1, 0), min(size, 1))
		case size == 0:
			// One message with nothing in it: no read would ever look at it.
			_, err = v.readWhole(ctx, at, k.head, stored)
		}
		if err != nil {
			return ver, v.unopened(ctx, remote, p, err)
		}
		k.proved = true
	}
	v.keepHead(at.String(), stored, k)
	out := stored
	out.Size, out.Stored = size, stored.Size
	return out, nil
}

// Version asks which version of a file the server holds now.
func (v *View) Version(ctx context.Context, remote string) (cliclient.FileVersion, error) {
	at, p, err := v.item(ctx, remote)
	if err != nil {
		return cliclient.FileVersion{}, err
	}
	if err := v.refuseLocked(p); err != nil {
		return cliclient.FileVersion{}, err
	}
	for try := 0; ; try++ {
		ver, err := v.srv.Version(ctx, at.String())
		v.lookAgain(p, err)
		if err != nil || p.folder == nil {
			return ver, err
		}
		ver, err = v.describe(ctx, remote, at, p, ver)
		var changed *cliclient.VersionChangedError
		if errors.As(err, &changed) && try < 3 {
			continue // saved between the two questions
		}
		return ver, err
	}
}

// ReadRangeOf is a part of the content of one version of a file, one that
// Version, a listing or an upload's answer named. Every byte of it has been
// authenticated.
func (v *View) ReadRangeOf(ctx context.Context, remote string, off, length int64, of cliclient.FileVersion) ([]byte, error) {
	at, p, err := v.item(ctx, remote)
	if err != nil {
		return nil, err
	}
	if err := v.refuseLocked(p); err != nil {
		return nil, err
	}
	if p.folder == nil {
		return v.srv.ReadRangeOf(ctx, at.String(), off, length, of)
	}
	if off < 0 || length <= 0 || off+length > of.Size {
		return nil, fmt.Errorf("e2eview: bad range %d+%d of %d", off, length, of.Size)
	}
	if of.Stored <= 0 {
		return nil, &FileError{Remote: remote, Err: e2edecrypt.ErrNotEncrypted}
	}
	b, err := v.read(ctx, at, p, off, length, of)
	if err == nil {
		return b, nil
	}
	var changed *cliclient.VersionChangedError
	switch {
	case errors.As(err, &changed):
		now, derr := v.describe(ctx, remote, at, p, changed.Now)
		if derr != nil {
			return nil, derr
		}
		return nil, &cliclient.VersionChangedError{Remote: remote, Now: now}
	case errors.Is(err, e2edecrypt.ErrContent):
		// Damaged, or a save that left the length and the date as they were:
		// the header it was opened with is then not the file's any more.
		used := v.headOf(at.String(), of)
		head, herr := v.readHead(ctx, at, p, of)
		if herr == nil && used.head != nil && head.ID() != used.head.ID() {
			v.keepHead(at.String(), of, knownHead{folder: p.folder, head: head})
			return nil, &cliclient.VersionChangedError{Remote: remote, Now: of}
		}
	}
	return nil, v.unopened(ctx, remote, p, err)
}

func (v *View) read(ctx context.Context, at cliclient.RemotePath, p place, off, length int64, of cliclient.FileVersion) ([]byte, error) {
	k := v.headOf(at.String(), of)
	if k.head == nil {
		head, err := v.readHead(ctx, at, p, of)
		if err != nil {
			return nil, err
		}
		k = knownHead{folder: p.folder, head: head, settled: of.Settled()}
		v.keepHead(at.String(), of, k)
	}
	size, err := k.head.PlainSize(of.Stored)
	if err != nil {
		return nil, err
	}
	if size != of.Size {
		// A listing's guess (sizeOf), and the header says otherwise.
		return nil, &cliclient.VersionChangedError{Now: onServer(of)}
	}
	if k.head.Stream() {
		return v.readStream(ctx, at, k.head, of, size, off, length)
	}
	fill := func(ctx context.Context) ([]byte, error) { return v.readWhole(ctx, at, k.head, of) }
	if off == 0 && length == size && !v.whole.has(k.head.ID()) {
		return fill(ctx) // all of it, once: nothing to keep
	}
	return v.whole.read(ctx, p.folder, k.head.ID(), size, off, length, fill)
}

// readStream reads the chunks that hold [off, off+length) of a 0x02 file.
func (v *View) readStream(ctx context.Context, at cliclient.RemotePath, head *e2edecrypt.FileHead, of cliclient.FileVersion, size, off, length int64) ([]byte, error) {
	body := head.Body(size)
	from, n := body.Span(off, length)
	ct, err := v.srv.ReadRangeOf(ctx, at.String(), e2edecrypt.HeaderLen+from, n, onServer(of))
	if err != nil {
		return nil, err
	}
	return body.Open(ct, off, length)
}

// readWhole reads and opens a 0x01 file: all of it, at most 200 MB, since
// nothing of one is known to be good before that.
func (v *View) readWhole(ctx context.Context, at cliclient.RemotePath, head *e2edecrypt.FileHead, of cliclient.FileVersion) ([]byte, error) {
	of = onServer(of)
	data, err := v.srv.ReadRangeOf(ctx, at.String(), 0, of.Size, of)
	if err != nil {
		return nil, err
	}
	return head.OpenWhole(data) // fails for another file under the same version, too
}

// ─────────────────────────── writing ───────────────────────────

// UploadTo uploads a file of this computer, encrypted when destDir is in an
// unlocked folder. expect is cliclient's; a FileVersion of this view names it
// (Expect).
func (v *View) UploadTo(ctx context.Context, localPath string, destDir cliclient.RemotePath, name, expect string) ([]byte, error) {
	p, err := v.mayWrite(ctx, destDir, name)
	if err != nil {
		return nil, err
	}
	if p.folder == nil {
		return v.srv.UploadTo(ctx, localPath, destDir, name, expect)
	}
	f, err := regfile.OpenShared(localPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	return v.upload(ctx, p, f, fi.Size(), destDir, name, expect)
}

// UploadContent is UploadTo of size bytes read from r, for a caller whose copy
// on this computer is itself encrypted. Outside an encrypted folder what goes
// up is what r holds, by way of a file in TempDir.
func (v *View) UploadContent(ctx context.Context, r io.Reader, size int64, destDir cliclient.RemotePath, name, expect string) ([]byte, error) {
	p, err := v.mayWrite(ctx, destDir, name)
	if err != nil {
		return nil, err
	}
	return v.upload(ctx, p, r, size, destDir, name, expect)
}

func (v *View) upload(ctx context.Context, p place, r io.Reader, size int64, destDir cliclient.RemotePath, name, expect string) ([]byte, error) {
	if p.folder != nil {
		var err error
		if p, err = v.current(ctx, p); err != nil {
			return nil, err
		}
		ctx = cliclient.EncryptedUnder(ctx, p.folder.id())
	}
	tmp, err := os.CreateTemp(v.cfg.TempDir, "filex-upload-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	from := r
	r = stopping{ctx, r}
	at := destDir.Join(name)
	if p.folder == nil {
		var n int64
		if n, err = io.Copy(tmp, r); err == nil && n != size {
			err = e2edecrypt.ErrSizeMismatch
		}
	} else if err = p.folder.seal(p.root.String(), tmp, r, size); err == nil {
		at, err = p.folder.names.target(ctx, *p.root, at)
	}
	if f, ok := from.(regfile.Shared); ok && err == nil {
		err = regfile.Unchanged(f)
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return nil, err
	}
	raw, err := v.srv.UploadTo(ctx, tmp.Name(), at.Dir(), at.Base(), expect)
	v.lookAgain(p, err)
	if err != nil && p.folder != nil && otherKey(err) {
		p.folder.outdate()
		return nil, &KeyChangedError{Root: p.root.String()}
	}
	if err != nil || p.folder == nil {
		return raw, err
	}
	p.folder.names.changed(at.Dir())
	// ⚠ Changed while it was on its way: this file may be one the change has
	// passed by already. The caller keeps the content and saves it once more.
	var changed *KeyChangedError
	if _, err := v.current(ctx, p); errors.As(err, &changed) {
		return nil, changed
	}
	return v.answered(ctx, destDir, raw), nil
}

// stopping is a reader that ends with its context.
type stopping struct {
	ctx context.Context
	r   io.Reader
}

func (s stopping) Read(b []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	return s.r.Read(b)
}
