package nfssrv

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"time"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// Nothing readable is put into an end-to-end encrypted folder
// (internal/plaindoor), and NFS has no words for why: a client is given a
// number, and its user reads "Permission denied" or "Input/output error". The
// reason goes to the log and to the bell of the account the export belongs to.

// door is the rule, the one every protocol asks.
func (s *Server) door() plaindoor.Door {
	return plaindoor.Door{Store: s.cfg.Store, Resolve: s.cfg.Resolver}
}

// tellEvery is how often one account is told of refusals in one folder: a
// large file is refused WRITE by WRITE, a folder file by file.
const tellEvery = 10 * time.Minute

type tellKey struct {
	user, storage int64
	dir           string
}

// encryptedOnly is the door's answer as go-nfs takes it: NFS3ERR_ACCES for a
// refusal (a WRITE has only NFS3ERR_IO), NFS3ERR_IO when nobody could tell.
func (f *fs) encryptedOnly(t target, err error) error {
	switch {
	case err == nil:
		return nil
	case !plaindoor.Refused(err):
		slog.Warn("nfs: encrypted folder lookup failed", slog.Any("err", err))
		return err
	}
	refused := &os.PathError{Op: "write", Path: path.Base(t.Rel), Err: os.ErrPermission}
	k := tellKey{storage: t.Storage.ID, dir: path.Dir(t.Rel)}
	if u := auth.UserFrom(f.ctx); u != nil {
		k.user = u.ID
	}
	now := time.Now()
	if last, ok := f.srv.told.Load(k); ok && now.Sub(last.(time.Time)) < tellEvery {
		return refused
	}
	f.srv.told.Range(func(old, at any) bool {
		if now.Sub(at.(time.Time)) >= tellEvery {
			f.srv.told.Delete(old)
		}
		return true
	})
	f.srv.told.Store(k, now)
	slog.Warn("nfs: refused, not encrypted for its encrypted folder",
		slog.Int64("storage", t.Storage.ID), slog.String("path", t.Rel), slog.Int64("user", k.user))
	if k.user != 0 {
		writehook.OnUploadFailedFor(context.WithoutCancel(f.ctx), t.Storage.ID, []int64{k.user}, t.Rel, path.Base(t.Rel),
			writehook.OriginNFS, "", plaindoor.Say(f.ctx, err))
	}
	return refused
}

type placeKey struct {
	storage int64
	rel     string
}

// What became of an empty file a client made in an encrypted folder.
const (
	placeWaiting = iota + 1 // Its content has not come
	placeRefused            // Its content was refused; it goes (dropPlaceholder)
	placeLost               // Parts of its content were given up; it goes
)

// placeholderStay is how long the empty file of a refused WRITE stays: the
// WRITEs already on their way would otherwise be answered "no such file", and
// that is what the program would show.
var placeholderStay = 15 * time.Second

var errFilled = errors.New("nfs: the file has content now")

// dropPlaceholder removes, after stay, the empty file a client made for a
// content that was refused. A file that has content by then is left.
func (s *Server) dropPlaceholder(ctx context.Context, st *model.Storage, drv storage.Driver, rel string, stay time.Duration) {
	key := placeKey{st.ID, rel}
	del, ok := drv.(storage.Deleter)
	if !ok {
		return
	}
	time.AfterFunc(stay, func() {
		defer func() {
			if state, _ := s.placeholders.Load(key); state != placeWaiting {
				s.placeholders.CompareAndDelete(key, state)
			}
		}()
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		err := s.syncer.Purge(ctx, st, rel, func(ctx context.Context) error {
			o, err := drv.Stat(ctx, rel)
			if err != nil {
				return err
			}
			if _, coming := s.early.Load(key); coming || o.Kind == storage.KindDirectory || o.Size != 0 {
				return errFilled
			}
			return del.Delete(ctx, rel)
		})
		if err != nil && !errors.Is(err, errFilled) && !errors.Is(err, storage.ErrNotFound) {
			slog.Warn("nfs: the empty file of a refused write stays", slog.Int64("storage", st.ID),
				slog.String("path", rel), slog.Any("err", err))
		}
	})
}

// earlyStay is how long the parts of a file wait for its first bytes after the
// last of them came.
var earlyStay = 2 * time.Minute

// earlyParts are the parts of a new file in an encrypted folder that came
// before its first bytes. ⚠ A client sends its WRITEs as it likes: Linux sent
// the second megabyte of a copy before the first in one copy of five, and that
// copy of an encrypted file was refused for having no ciphertext at its start.
// Whether the file is encrypted cannot be told without the start, so nothing
// of it is stored until then: the parts wait in a file of the server that has
// no name.
type earlyParts struct {
	spool *os.File
	size  int64
	have  spans // the parts that are in it
	timer *time.Timer
}

func (e *earlyParts) drop() {
	if e != nil {
		_ = e.spool.Close()
	}
}

// takeEarly is what waits for the first bytes of a file, and no longer does.
// The caller has the file's turn.
func (s *Server) takeEarly(key placeKey) *earlyParts {
	v, ok := s.early.LoadAndDelete(key)
	if !ok {
		return nil
	}
	e := v.(*earlyParts)
	e.timer.Stop()
	s.earlyBytes.Add(-e.size)
	return e
}

// keepEarly keeps what this request brought until the first bytes of the file
// come. kept is false outside encrypted folders, where a file may be written
// from any end. ⚠ The client is told that its bytes are stored: when they are
// given up, the file goes too, and the request that brings its start fails.
func (h *file) keepEarly(ctx context.Context) (kept bool, err error) {
	s, key := h.fs.srv, h.key()
	enc, err := s.door().Placeholder(ctx, key.storage, key.rel)
	if err != nil {
		return false, h.fs.encryptedOnly(h.target, err)
	}
	if !enc {
		return false, nil
	}
	if state, made := s.placeholders.Load(key); made && state != placeWaiting {
		return false, &os.PathError{Op: "write", Path: h.name, Err: os.ErrPermission}
	}
	if s.earlyBytes.Load()+h.size > s.cfg.MaxSpool {
		return false, fmt.Errorf("nfs: %d bytes wait for the start of their files", s.earlyBytes.Load())
	}
	e := &earlyParts{spool: h.spool, size: h.size, have: h.have}
	h.spool = nil // end leaves it alone
	s.earlyBytes.Add(e.size)
	st, drv := h.target.Storage, h.drv
	e.timer = time.AfterFunc(earlyStay, func() {
		if !s.early.CompareAndDelete(key, e) {
			return
		}
		s.earlyBytes.Add(-e.size)
		e.drop()
		slog.Warn("nfs: the start of a file never came", slog.Int64("storage", key.storage), slog.String("path", key.rel))
		s.placeholders.Store(key, placeLost)
		s.dropPlaceholder(ctx, st, drv, key.rel, 0)
	})
	s.early.Store(key, e)
	return true, nil
}
