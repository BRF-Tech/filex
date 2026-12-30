package mountdav

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"strconv"
	"time"

	"golang.org/x/net/webdav"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/sealedspool"
	"github.com/brf-tech/filex/backend/internal/space"
)

// files is the drive as the library's file system.
type files struct{ d *drive }

// refused is err as the library understands it, and the status the client
// should get for it.
func refused(ctx context.Context, op, name string, err error) error {
	if err == nil {
		return nil
	}
	a := askOf(ctx)
	status, as := http.StatusInternalServerError, err
	switch mountfs.Classify(err) {
	case mountfs.ErrNotFound:
		status, as = http.StatusNotFound, fs.ErrNotExist
		if a.method == http.MethodPut || a.method == "MKCOL" {
			status = http.StatusConflict // the folder is not there
		}
	case mountfs.ErrDenied, mountfs.ErrEncrypted, mountfs.ErrReadOnlyFS:
		status, as = http.StatusForbidden, fs.ErrPermission
	case mountfs.ErrExists:
		status, as = http.StatusPreconditionFailed, fs.ErrExist
		if a.method == "MKCOL" {
			status = http.StatusMethodNotAllowed
		}
	case mountfs.ErrNoSpace, mountfs.ErrTooBig:
		status = http.StatusInsufficientStorage
	case mountfs.ErrBadName, mountfs.ErrNameTooLong:
		status = http.StatusForbidden
	case mountfs.ErrStale:
		status = http.StatusConflict
	}
	if errors.Is(err, errUnsent) {
		status = http.StatusLocked
	}
	switch a.method {
	case http.MethodPut, "MKCOL", http.MethodDelete, "MOVE", "COPY":
		a.status = status
	default:
		if status == http.StatusForbidden && (a.method == http.MethodGet || a.method == http.MethodHead) {
			// ⚠ Not "not found", which the library has for it: macOS sees the
			// file in its folder, asks again without end, and then opens nothing
			// on the drive any more ("Too many open files in system").
			a.status = status
		}
		if status == http.StatusInternalServerError {
			// The filex server cannot be reached, or is ill. The library has
			// "not found" and "no such method" for it, which are answers about the
			// file and about this server.
			a.status = http.StatusServiceUnavailable
		}
	}
	if as != err {
		return &fs.PathError{Op: op, Path: name, Err: as}
	}
	return fmt.Errorf("%s %s: %w", op, name, err)
}

func (f files) Mkdir(ctx context.Context, name string, _ fs.FileMode) error {
	name = clean(name)
	if _, err := f.d.fs.Stat(ctx, name); err == nil {
		return refused(ctx, "mkdir", name, fs.ErrExist)
	}
	if dir := path.Dir(name); dir != "/" {
		if _, err := f.d.fs.Stat(ctx, dir); err != nil {
			return refused(ctx, "mkdir", name, err)
		}
	}
	return refused(ctx, "mkdir", name, f.d.fs.Mkdir(ctx, name))
}

func (f files) RemoveAll(ctx context.Context, name string) error {
	a := askOf(ctx)
	if a.method == "MOVE" {
		// ⚠ Left to Rename: a document that is replaced keeps its history, and
		// one that is deleted here is gone when the rename then fails.
		a.replace = true
		return nil
	}
	name = clean(name)
	if a.method == "COPY" {
		src, serr := f.d.fs.Stat(ctx, a.name)
		dst, derr := f.d.fs.Stat(ctx, name)
		if serr == nil && derr == nil && !src.IsDir && !dst.IsDir {
			a.replace = true // by the copy, once all of it is at the server
			return nil
		}
	}
	return refused(ctx, "remove", name, f.d.remove(ctx, name))
}

func (f files) Rename(ctx context.Context, from, to string) error {
	from, to = clean(from), clean(to)
	return refused(ctx, "rename", from, f.d.rename(ctx, from, to, askOf(ctx).replace))
}

func (f files) Stat(ctx context.Context, name string) (fs.FileInfo, error) {
	name = clean(name)
	if h := f.d.heldAt(name); h != nil {
		return f.d.info(name, h.stat()), nil
	}
	st, err := f.d.fs.Stat(ctx, name)
	if err != nil && name == "/" && mountfs.Classify(err) == mountfs.ErrIO {
		// ⚠⚠ Windows asks for the drive's root to see whether there is a drive.
		// Told no while the filex server was away, it answered every program
		// "not found" for a quarter of an hour and longer, without asking
		// again.
		return f.d.info(name, &cliclient.Stat{Name: "/", IsDir: true}), nil
	}
	if err != nil {
		return nil, refused(ctx, "stat", name, err)
	}
	return f.d.info(name, st), nil
}

func (f files) OpenFile(ctx context.Context, name string, flag int, _ fs.FileMode) (webdav.File, error) {
	name = clean(name)
	a, d := askOf(ctx), f.d
	writes := flag&(os.O_CREATE|os.O_TRUNC) != 0
	if d.isLitter(ctx, name) {
		if writes {
			if d.fs.ReadOnly() {
				return nil, refused(ctx, "open", name, fs.ErrPermission)
			}
			return d.fs.Litter().Create(name, flag&os.O_TRUNC != 0), nil
		}
		if l := d.fs.Litter().Open(name); l != nil {
			return l, nil
		}
		return nil, refused(ctx, "open", name, fs.ErrNotExist)
	}
	if writes {
		sp, err := sealedspool.New(d.spool)
		if err != nil {
			return nil, refused(ctx, "open", name, err)
		}
		sp.Unname()
		return &incoming{ctx: ctx, d: d, name: name, sp: sp}, nil
	}
	fi, err := f.Stat(ctx, name)
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		dir := &folder{ctx: ctx, d: d, name: name, fi: fi}
		if a.quota {
			return &measured{dir}, nil
		}
		return dir, nil
	}
	o := &outgoing{ctx: ctx, d: d, name: name, fi: fi}
	if a.method == http.MethodGet || a.method == "COPY" {
		// Now, so that the size and the date in front of the content are its own.
		if err := o.open(); err != nil {
			return nil, refused(ctx, "open", name, err)
		}
		st := o.h.Stat()
		if o.held != nil {
			st = o.held.stat()
		}
		o.fi = d.info(name, st)
	}
	return o, nil
}

// info is a file as the system is shown it.
type info struct {
	name string
	size int64
	mod  time.Time
	real time.Time
	dir  bool
}

func (d *drive) info(name string, st *cliclient.Stat) *info {
	i := &info{name: path.Base(name), size: st.Size, mod: st.ModTime, real: st.ModTime, dir: st.IsDir}
	if !st.IsDir {
		i.mod = d.date(name, st)
	} else if i.mod.IsZero() {
		i.mod = d.born // the clients do not take the year 1 for "unknown"
	}
	return i
}

func (i *info) Name() string       { return i.name }
func (i *info) Size() int64        { return i.size }
func (i *info) ModTime() time.Time { return i.mod }
func (i *info) IsDir() bool        { return i.dir }
func (i *info) Sys() any           { return nil }
func (i *info) Mode() fs.FileMode {
	if i.dir {
		return fs.ModeDir | 0o755
	}
	return 0o644
}

// ETag and ContentType keep the library from opening every file of a listing.
func (i *info) ETag(context.Context) (string, error) {
	return fmt.Sprintf(`"%x-%x"`, i.real.UnixNano(), i.size), nil
}

func (i *info) ContentType(context.Context) (string, error) {
	if t := mime.TypeByExtension(path.Ext(i.name)); t != "" {
		return t, nil
	}
	return "application/octet-stream", nil
}

// outgoing is a file being read. It is opened when the first byte is asked
// for, or at once for a GET.
type outgoing struct {
	ctx  context.Context
	d    *drive
	name string
	fi   fs.FileInfo
	h    *mountfs.File
	held *held
	off  int64
}

// open uses the file a lock keeps open, if there is one: its version is what
// the program is editing.
func (o *outgoing) open() error {
	if o.h != nil {
		return nil
	}
	o.d.mu.Lock()
	if h := o.d.held[o.name]; h != nil {
		h.readers.Add(1)
		o.held = h
	}
	o.d.mu.Unlock()
	if o.held != nil {
		o.h = o.held.h.Load()
		if askOf(o.ctx).method == http.MethodGet {
			o.held.read.Store(true)
		}
		return nil
	}
	h, err := o.d.fs.OpenFile(o.ctx, o.name, os.O_RDONLY)
	o.h = h
	return err
}

func (o *outgoing) Read(p []byte) (int, error) {
	if err := o.open(); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	n, err := o.h.ReadAt(o.ctx, p, o.off)
	o.off += int64(n)
	switch a := askOf(o.ctx); {
	case err != nil && err != io.EOF:
		a.short = true
	case n == 0:
		err = io.EOF
	case a.method == http.MethodGet:
		o.d.gave(o.name, o.h.Stat())
		err = nil
	default:
		err = nil
	}
	return n, err
}

func (o *outgoing) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += o.off
	case io.SeekEnd:
		offset += o.fi.Size()
	}
	if offset < 0 {
		return 0, fs.ErrInvalid
	}
	o.off = offset
	return offset, nil
}

func (o *outgoing) Close() error {
	switch {
	case o.held != nil:
		o.held.readers.Done()
		o.held = nil
	case o.h != nil:
		return o.h.Close(context.WithoutCancel(o.ctx))
	}
	return nil
}

func (o *outgoing) Write([]byte) (int, error)          { return 0, fs.ErrPermission }
func (o *outgoing) Readdir(int) ([]fs.FileInfo, error) { return nil, fs.ErrInvalid }
func (o *outgoing) Stat() (fs.FileInfo, error)         { return o.fi, nil }

// incoming is a file being written: it waits here, encrypted, until all of it
// has come. ⚠ Half of a file is never put in the place of a whole one.
type incoming struct {
	ctx  context.Context
	d    *drive
	name string
	sp   *sealedspool.File
	off  int64
	bad  bool
}

func (i *incoming) Write(p []byte) (int, error) {
	n, err := i.sp.WriteAt(p, i.off)
	i.off += int64(n)
	i.bad = i.bad || err != nil
	return n, err
}

func (i *incoming) Close() error {
	a := askOf(i.ctx)
	if i.bad || a.short || (a.body != nil && !a.body.whole) {
		i.sp.Discard()
		return refused(i.ctx, "write", i.name, io.ErrUnexpectedEOF)
	}
	if a.method == "COPY" && a.replace {
		return refused(i.ctx, "write", i.name, i.d.putOver(i.ctx, i.name, i.sp))
	}
	return refused(i.ctx, "write", i.name, i.d.put(i.ctx, i.name, i.sp))
}

func (i *incoming) Read([]byte) (int, error)           { return 0, fs.ErrPermission }
func (i *incoming) Seek(int64, int) (int64, error)     { return 0, fs.ErrInvalid }
func (i *incoming) Readdir(int) ([]fs.FileInfo, error) { return nil, fs.ErrInvalid }
func (i *incoming) Stat() (fs.FileInfo, error) {
	return &info{name: path.Base(i.name), size: i.off, mod: i.d.now(), real: i.d.now()}, nil
}

// folder is a folder being listed.
type folder struct {
	ctx  context.Context
	d    *drive
	name string
	fi   fs.FileInfo
}

func (f *folder) Readdir(int) ([]fs.FileInfo, error) {
	list, err := f.d.fs.ReadDir(f.ctx, f.name)
	if err != nil {
		return nil, refused(f.ctx, "list", f.name, err)
	}
	var out []fs.FileInfo
	there := map[string]bool{}
	for _, st := range list {
		p := path.Join(f.name, st.Name)
		there[st.Name] = true
		if h := f.d.heldAt(p); h != nil {
			st = h.stat()
		}
		out = append(out, f.d.info(p, st))
	}
	// Made here, and not at the server yet.
	f.d.mu.Lock()
	made := map[string]*held{}
	for p, h := range f.d.held {
		if path.Dir(p) == f.name && !there[path.Base(p)] {
			made[p] = h
		}
	}
	f.d.mu.Unlock()
	for p, h := range made {
		there[path.Base(p)] = true
		out = append(out, f.d.info(p, h.stat()))
	}
	return out, nil
}

func (f *folder) Read([]byte) (int, error)       { return 0, fs.ErrInvalid }
func (f *folder) Write([]byte) (int, error)      { return 0, fs.ErrPermission }
func (f *folder) Seek(int64, int) (int64, error) { return 0, fs.ErrInvalid }
func (f *folder) Close() error                   { return nil }
func (f *folder) Stat() (fs.FileInfo, error)     { return f.fi, nil }

// The room on the drive is asked for by name (RFC 4331), and internal/dav says
// why only then.
var (
	quotaAvailable = xml.Name{Space: "DAV:", Local: "quota-available-bytes"}
	quotaUsed      = xml.Name{Space: "DAV:", Local: "quota-used-bytes"}
)

func asksQuota(r *http.Request) bool {
	head, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), r.Body), r.Body}
	return bytes.Contains(head, []byte(quotaAvailable.Local)) || bytes.Contains(head, []byte(quotaUsed.Local))
}

// measured is a folder that answers the two.
type measured struct{ *folder }

func (m *measured) DeadProps() (map[xml.Name]webdav.Property, error) {
	var room space.Figures = m.d.fs.Space(m.ctx, m.name).OrStandIn()
	return map[xml.Name]webdav.Property{
		quotaAvailable: {XMLName: quotaAvailable, InnerXML: []byte(strconv.FormatUint(room.Free, 10))},
		quotaUsed:      {XMLName: quotaUsed, InnerXML: []byte(strconv.FormatUint(room.Used, 10))},
	}, nil
}

func (m *measured) Patch(patches []webdav.Proppatch) ([]webdav.Propstat, error) {
	no := webdav.Propstat{Status: http.StatusForbidden}
	for _, p := range patches {
		for _, prop := range p.Props {
			no.Props = append(no.Props, webdav.Property{XMLName: prop.XMLName})
		}
	}
	return []webdav.Propstat{no}, nil
}
