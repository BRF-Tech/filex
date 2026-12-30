package nfssrv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	billy "github.com/go-git/go-billy/v5"
	nfs "github.com/willscott/go-nfs"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/filesum"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/protoperm"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// Opening files.
//
// ⚠⚠ NFS is stateless in a way that decides this design: a client does not
// "open" a file and then stream it, it sends independent READ and WRITE
// requests at arbitrary offsets against a file HANDLE, in any order, from as
// many parallel threads as it likes. There is no close, and no length header on
// a write.
//
// So every handle here is backed by a local spool file, which is the only
// structure that answers random offsets in both directions. Reads fill it once
// from the driver; writes go into it and land on the driver when the library
// closes the handle, at the end of the same request. The cost is disk, bounded
// by MaxSpool; the alternative is answering an offset with the wrong bytes,
// which is corruption nobody would notice.
//
// ⚠⚠ So every WRITE reads the whole file, changes a part and writes it back,
// and two at once lose one of the parts: a client with several connections
// (Linux `nconnect=`) sends them so. Each has the file's turn from before it
// reads until it has written (begin).

func (f *fs) Open(name string) (billy.File, error) {
	return f.OpenFile(name, os.O_RDONLY, 0)
}

func (f *fs) Create(name string) (billy.File, error) {
	return f.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
}

func (f *fs) OpenFile(name string, flag int, _ os.FileMode) (billy.File, error) {
	t, err := f.resolve(name)
	if err != nil {
		return nil, err
	}
	if t.isRoot() || t.Rel == "" {
		return nil, os.ErrInvalid
	}
	write := flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND) != 0

	if write {
		if !t.changeable() {
			// The export's own root is a folder, never a file to write.
			return nil, os.ErrPermission
		}
		need := f.writeNeed(t)
		if !f.canDo(t, need) {
			// A write that cannot happen must say so — unlike a read, where
			// "no such file" is the answer that keeps the tree from leaking.
			return nil, os.ErrPermission
		}
		// A new file's name, asked at the CREATE (internal/leafname).
		if need == perm.FilesCreate {
			if err := refuseName(t.Rel); err != nil {
				return nil, err
			}
		}
	} else if !f.canRead(t) {
		return nil, os.ErrNotExist
	}

	drv, err := f.driverFor(t)
	if err != nil {
		return nil, err
	}
	if write {
		if _, ok := drv.(storage.Writer); !ok {
			return nil, billy.ErrNotSupported
		}
		// Who may encrypt (internal/e2epolicy): the CREATE of an encrypted
		// folder's key file or a `.fxe` — no file there, a folder with the
		// name included (protoperm.EncryptionAllowed). Asked after the storage
		// said it takes writes: under the approval policy the question spends
		// the approval. The WRITEs that follow it find the file there (the
		// CREATE's close committed it) and are not asked. A rule that could
		// not be decided is not a refusal here either, but go-nfs answers
		// every error of a CREATE as NFS3ERR_ACCES: only the log line tells
		// the two apart.
		switch protoperm.EncryptionAllowed(f.ctx, f.srv.cfg.E2EPolicy, drv, t.Storage, t.Rel) {
		case protoperm.EncryptionRefused:
			return nil, os.ErrPermission
		case protoperm.EncryptionUndecided:
			return nil, protoperm.ErrEncryptionUndecided
		}
	}

	spool, err := os.CreateTemp(f.srv.cfg.SpoolDir, "filex-nfs-*")
	if err != nil {
		return nil, err
	}
	// Unlinked at once: the bytes stay reachable through the open handle, and a
	// crash cannot leave the file behind.
	os.Remove(spool.Name())

	h := &file{
		fs:     f,
		target: t,
		drv:    drv,
		spool:  spool,
		name:   path.Base(t.Rel),
		write:  write,
		began:  time.Now(),
		fresh:  flag&os.O_TRUNC != 0,
	}

	// O_TRUNC starts empty; anything else seeds the spool with what is there,
	// so a partial write does not lose the rest of the file (begin) and a read
	// has something to answer from.
	switch {
	case h.fresh:
		h.dirty = true
	case !write:
		if err := h.seed(); err != nil {
			spool.Close()
			return nil, err
		}
	}
	return h, nil
}

// file is one open handle.
type file struct {
	fs     *fs
	target target
	drv    storage.Driver
	spool  *os.File
	name   string
	write  bool
	began  time.Time // when the client opened it (protocolsync.UploadBegan)

	mu     sync.Mutex
	size   int64
	pos    int64
	dirty  bool
	closed bool

	fresh bool   // made, or cut to nothing: what is there is not read
	done  func() // gives the file's turn back; nil until begin
	empty bool   // nothing was there when this request began
	head  bool   // this request, or one before it, brought the first bytes

	old     int64    // how long the file was when this request began
	sealed  bool     // it was an encrypted one
	arrival *arrival // its parts were coming; nil for a file that was there
	have    spans    // the parts of it that came, this request's included
	from    int64    // what this request wrote, [from, to)
	to      int64
	altered bool // over other bytes than were there
}

// begin takes the file's turn and reads what is there. ⚠ At the first change
// and not when the file is opened: go-nfs does not close every handle it opens,
// and one that kept the turn would hold up the file for good.
func (h *file) begin() error {
	if h.done != nil {
		return nil
	}
	done, err := writehook.Turn(context.WithoutCancel(h.fs.ctx), h.target.Storage.ID, h.target.Rel)
	if err != nil {
		return mapErr(err)
	}
	h.done = done
	early := h.fs.srv.takeEarly(h.key())
	switch {
	case h.fresh:
		early.drop()
	case early != nil:
		_ = h.spool.Close()
		h.spool, h.size, h.empty, h.have = early.spool, early.size, true, early.have
		return nil
	default:
		if err := h.seed(); err != nil {
			return err
		}
	}
	h.empty = h.size == 0
	h.old = h.size
	h.arrivalOf()
	return nil
}

// end lets go of the spool and the turn.
func (h *file) end() {
	h.closed = true
	if h.spool != nil {
		_ = h.spool.Close()
	}
	if h.done != nil {
		h.done()
	}
}

func (h *file) key() placeKey { return placeKey{h.target.Storage.ID, h.target.Rel} }

// seed copies the current object into the spool.
func (h *file) seed() error {
	src, err := h.fs.srv.cfg.Body.Resolve(h.fs.ctx, h.drv, h.target.Storage.ID, h.target.Rel, nil)
	if err != nil {
		// Nothing there yet: an open-for-write of a missing file is a create.
		if h.write {
			return nil
		}
		return mapErr(err)
	}
	stat, err := src.Stat(h.fs.ctx)
	if err != nil {
		if h.write {
			return nil
		}
		return mapErr(err)
	}
	if stat.Kind == storage.KindDirectory {
		return os.ErrInvalid
	}
	if stat.Size > h.fs.srv.cfg.MaxSpool {
		return fmt.Errorf("nfs: %s is larger than the %d byte spool limit", h.target.Rel, h.fs.srv.cfg.MaxSpool)
	}
	body, err := src.Open(context.WithoutCancel(h.fs.ctx))
	if err != nil {
		return mapErr(err)
	}
	defer body.Close()
	n, err := io.Copy(h.spool, body)
	if err != nil {
		return err
	}
	h.size = n
	return nil
}

func (h *file) Name() string { return h.name }

func (h *file) Read(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.write && !h.closed {
		if err := h.begin(); err != nil {
			return 0, err
		}
	}
	if h.pos >= h.size {
		return 0, io.EOF
	}
	n, err := h.spool.ReadAt(p, h.pos)
	h.pos += int64(n)
	if err == io.EOF && n > 0 {
		return n, nil
	}
	return n, err
}

func (h *file) ReadAt(p []byte, off int64) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.write && !h.closed {
		if err := h.begin(); err != nil {
			return 0, err
		}
	}
	if off >= h.size {
		if off == 0 && !h.write {
			h.fs.downloaded(h.target, 0)
		}
		return 0, io.EOF
	}
	n, err := h.spool.ReadAt(p, off)
	if off == 0 && n > 0 && !h.write {
		h.fs.downloaded(h.target, h.size)
	}
	return n, err
}

// Write puts p at the position. ⚠ go-nfs does not close the handle after an
// error of it.
func (h *file) Write(p []byte) (n int, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.write || h.closed {
		return 0, os.ErrPermission
	}
	defer func() {
		if err != nil {
			h.end()
		}
	}()
	if err := h.begin(); err != nil {
		return 0, err
	}
	if h.pos+int64(len(p)) > h.fs.srv.cfg.MaxSpool {
		return 0, fmt.Errorf("nfs: write exceeds the %d byte limit", h.fs.srv.cfg.MaxSpool)
	}
	if err := h.compare(p, h.pos); err != nil {
		return 0, err
	}
	n, err = h.spool.WriteAt(p, h.pos)
	h.have.add(h.pos, h.pos+int64(n))
	if h.to == 0 || h.pos < h.from {
		h.from = h.pos
	}
	h.to = max(h.to, h.pos+int64(n))
	h.head = h.head || h.pos == 0 && n > 0
	h.pos += int64(n)
	if h.pos > h.size {
		h.size = h.pos
	}
	if n > 0 {
		h.dirty = true
	}
	return n, err
}

func (h *file) Seek(offset int64, whence int) (int64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = h.pos + offset
	case io.SeekEnd:
		abs = h.size + offset
	default:
		return 0, os.ErrInvalid
	}
	if abs < 0 {
		return 0, os.ErrInvalid
	}
	h.pos = abs
	return abs, nil
}

func (h *file) Truncate(size int64) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.write || h.closed {
		return os.ErrPermission
	}
	if err := h.begin(); err != nil {
		h.end()
		return err
	}
	if err := h.spool.Truncate(size); err != nil {
		h.end()
		return err
	}
	h.size = size
	h.dirty = true
	// A client overwrites a file by cutting it to nothing first, and sends what
	// replaces it later: in an encrypted folder that later may be refused. ⚠ An
	// *NFSStatusError itself: go-nfs answers any other error of a SETATTR as an
	// RPC failure, and the client's mount hangs on it.
	ctx := context.WithoutCancel(h.fs.ctx)
	err := h.encryptedOnly(ctx)
	if err == nil {
		err = h.inPart(ctx)
	}
	if err != nil {
		// go-nfs does not close the handle after this.
		h.end()
		status := nfs.NFSStatusIO
		if errors.Is(err, os.ErrPermission) {
			status = nfs.NFSStatusAccess
		}
		return &nfs.NFSStatusError{NFSStatus: status, WrappedErr: err}
	}
	return nil
}

// encryptedOnly refuses what this handle is about to write when it would lie
// readable in an encrypted folder (internal/plaindoor).
//
// NFS makes a file empty and fills it WRITE by WRITE. The empty file is let
// be, the first WRITE is judged, and the empty file a refused one leaves
// behind is taken away again (dropPlaceholder).
func (h *file) encryptedOnly(ctx context.Context) error {
	id, rel := h.target.Storage.ID, h.target.Rel
	door := h.fs.srv.door()
	state, made := h.fs.srv.placeholders.Load(h.key())
	if h.size == 0 {
		_, serr := h.drv.Stat(ctx, rel)
		enc, err := door.Placeholder(ctx, id, rel)
		if err == nil && enc && (made || errors.Is(serr, storage.ErrNotFound)) {
			h.fs.srv.placeholders.Store(h.key(), placeWaiting)
			h.fs.srv.arriving.Delete(h.key())
		}
		return h.fs.encryptedOnly(h.target, err)
	}
	head := make([]byte, min(h.size, int64(len(e2e.MagicPrefix))))
	if _, err := h.spool.ReadAt(head, 0); err != nil {
		return err
	}
	err := door.Upload(ctx, id, rel, head)
	switch {
	case !made:
	case err == nil:
		h.fs.srv.placeholders.Delete(h.key())
	case plaindoor.Refused(err) && state == placeWaiting:
		h.fs.srv.placeholders.Store(h.key(), placeRefused)
		h.fs.srv.dropPlaceholder(ctx, h.target.Storage, h.drv, rel, placeholderStay)
	}
	return h.fs.encryptedOnly(h.target, err)
}

// Lock/Unlock are billy's advisory locks. NFSv3's own locking is a separate
// protocol (NLM) that this server does not implement, so claiming to hold a
// lock here would be a promise nothing keeps.
func (h *file) Lock() error   { return nil }
func (h *file) Unlock() error { return nil }

// Close commits the spool when it changed.
func (h *file) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil
	}
	defer h.end()

	if !h.write || !h.dirty {
		return nil
	}
	if err := h.begin(); err != nil {
		return err
	}

	ctx := context.WithoutCancel(h.fs.ctx)
	if state, _ := h.fs.srv.placeholders.Load(h.key()); state == placeLost && !h.fresh {
		return &os.PathError{Op: "write", Path: h.name, Err: os.ErrPermission}
	}
	if h.empty && !h.head && h.size > 0 {
		if kept, err := h.keepEarly(ctx); kept || err != nil {
			return err
		}
	}
	if err := h.encryptedOnly(ctx); err != nil {
		return err
	}
	if err := h.inPart(ctx); err != nil {
		return err
	}
	if u := auth.UserFrom(ctx); u != nil && h.fs.srv.cfg.Quota != nil {
		if err := h.fs.srv.cfg.Quota.CheckFileOn(ctx, u.ID, h.target.Storage.ID, h.size, h.size); err != nil {
			return mapErr(err)
		}
	}
	if _, err := h.spool.Seek(0, io.SeekStart); err != nil {
		return err
	}
	writer, ok := h.drv.(storage.Writer)
	if !ok {
		return billy.ErrNotSupported
	}
	// What this write replaces is kept first, where the storage says so.
	if err := h.keepReplaced(ctx); err != nil {
		return mapErr(err)
	}
	ctx, err := filesum.Write(ctx, writer, h.target.Rel, io.LimitReader(h.spool, h.size), h.size)
	if err != nil {
		slog.Warn("nfs: commit failed",
			slog.String("path", h.target.Rel), slog.String("err", err.Error()))
		return mapErr(err)
	}
	h.arrived()
	h.fs.srv.saves.wrote(h.saveKey(), time.Now())
	// The shared bookkeeping: node row, parent chain, index, thumbnail, hook.
	h.fs.srv.syncer.Write(protocolsync.UploadBegan(ctx, h.began), h.target.Storage, h.target.Rel, h.size, mimeOf(h.target.Rel))
	return nil
}

// mimeOf guesses a content type from the name — NFS carries none, so the
// extension is all there is. The same guess /dav, SFTP and FTPS make.
func mimeOf(rel string) string {
	if ext := path.Ext(rel); ext != "" {
		if ct := mime.TypeByExtension(strings.ToLower(ext)); ct != "" {
			return ct
		}
	}
	return "application/octet-stream"
}
