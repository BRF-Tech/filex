package trash

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"path"
	"strings"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// Stray is what a failed delete left in the trash: it was at From and is at
// Key.
type Stray struct {
	From, Key string
	// Gone: nothing is at From any more, so the row there is this file's and
	// follows it. ⚠ Without it a file is there, or nobody could say: its row
	// stays, or a file that is in its folder leaves every list. What is at Key
	// gets an entry of its own (protocolsync.Syncer.Left).
	Gone bool
	// Dir is a folder whose content the storage did not list: one entry for
	// all of it.
	Dir  bool
	Size int64
}

// undoTries is how many files in a row may fail to go back before the rest is
// left where it is: a storage that answers nothing would be asked for each.
const undoTries = 3

// Undo puts back what a delete of rel that did not end had moved to key, and
// answers what it could not. An object store moves a folder one object at a
// time, so a delete that fails or is cancelled in the middle leaves part of it
// in the trash, where no row names it: it was in no folder and in no list.
//
// Nothing is written over: a file that is at the old place keeps it, and what is
// in the trash is answered. ⚠⚠ A whole copy of that same file is too, and is
// never deleted: a delete that timed out can still reach the storage after it,
// and the copy is then the only one there is. A copy that stopped in the middle
// goes. A folder the storage does not list is answered whole. A storage that
// does not even say whether something is at key is logged with it: most often
// nothing had moved yet.
func Undo(ctx context.Context, drv storage.Driver, rel, key string) []Stray {
	rel = strings.Trim(rel, "/") // as a listing spells it
	u := &undo{drv: drv}
	ctx = storage.WithTally(ctx, nil)
	top, err := drv.Stat(ctx, key)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		return nil
	case err != nil:
		u.unread(key, err)
		return nil
	case top.Kind == storage.KindDirectory:
		u.folder(ctx, key, rel, 0)
	default:
		u.file(ctx, key, rel, top.Size)
	}
	if u.back > 0 || len(u.left) > 0 {
		slog.Info("trash: a delete that did not end was put back", slog.String("path", rel),
			slog.Int("back", u.back), slog.Int("left_in_trash", len(u.left)))
	}
	return u.left
}

type undo struct {
	drv    storage.Driver
	left   []Stray
	back   int
	failed int // moves and deletes in a row
	silent int // questions in a row
}

func (u *undo) unread(p string, err error) {
	slog.Warn("trash: what a failed delete left there could not be read",
		slog.String("key", p), slog.String("err", err.Error()))
}

func (u *undo) folder(ctx context.Context, from, to string, depth int) {
	if depth > maxWalkDepth {
		u.unread(from, errors.New("directory tree too deep"))
		u.left = append(u.left, Stray{From: to, Key: from, Dir: true})
		return
	}
	objs, err := u.drv.List(ctx, from)
	if err != nil {
		if !errors.Is(err, storage.ErrNotFound) {
			u.unread(from, err)
			u.left = append(u.left, Stray{From: to, Key: from, Dir: true})
		}
		return
	}
	for _, o := range objs {
		f, t := path.Join(from, o.Name), path.Join(to, o.Name)
		if o.Kind == storage.KindDirectory && o.Metadata[storage.MetaLinkTarget] == "" {
			u.folder(ctx, f, t, depth+1)
			continue
		}
		u.file(ctx, f, t, o.Size)
	}
	if !storage.ObjectByObject(u.drv) || u.failed > 0 {
		return
	}
	// The hidden marker that keeps an empty folder is in no listing.
	marker := path.Join(from, storage.EmptyMarker)
	if o, err := u.drv.Stat(ctx, marker); err == nil && o.Kind == storage.KindFile {
		back := path.Join(to, storage.EmptyMarker)
		free, err := u.free(ctx, back)
		if err == nil && free {
			err = relocate(ctx, u.drv, marker, back)
		} else if del, ok := u.drv.(storage.Deleter); err == nil && ok {
			err = del.Delete(ctx, marker) // it has no content to lose
		}
		if err != nil {
			u.unread(marker, err)
		}
	}
}

func (u *undo) file(ctx context.Context, from, to string, size int64) {
	free, err := u.free(ctx, to)
	if err == nil && u.failed >= undoTries {
		err = errGaveUp
	}
	if err == nil {
		if free {
			err = relocate(ctx, u.drv, from, to)
		} else {
			err = u.drop(ctx, from, to)
		}
		if err == nil || storage.Gone(err) {
			u.failed = 0
			u.back++
			return
		}
		if errors.Is(err, errOccupied) {
			u.failed = 0
		} else {
			u.failed++
		}
		if free {
			// A move that failed may have made its copy.
			if now, serr := u.free(ctx, to); serr != nil || !now {
				free = false
			}
		}
	}
	slog.Warn("trash: a file a failed delete had moved or copied stays in the trash",
		slog.String("path", to), slog.String("key", from), slog.Bool("in_place", !free),
		slog.String("err", err.Error()))
	u.left = append(u.left, Stray{From: to, Key: from, Gone: free, Size: size})
}

var (
	errOccupied = errors.New("a file is at its old place")
	errGaveUp   = errors.New("not tried: the storage refused the ones before it")
	errSilent   = errors.New("not asked: the storage did not answer about the ones before it")
)

// free says that the storage has nothing at p. An error is "nobody knows",
// never yes.
func (u *undo) free(ctx context.Context, p string) (bool, error) {
	if u.silent >= undoTries {
		return false, errSilent
	}
	_, err := u.drv.Stat(ctx, p)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		u.silent++
		return false, err
	}
	u.silent = 0
	return err != nil, nil
}

// drop deletes the copy at from of a file that is still at to when it stopped in
// the middle: a file is only removed once its copy is whole. errOccupied is
// everything else. An object store has no half copies.
func (u *undo) drop(ctx context.Context, from, to string) error {
	if storage.ObjectByObject(u.drv) {
		return errOccupied
	}
	begins, whole, err := BeginsAs(ctx, u.drv, to, from)
	if err != nil {
		return err
	}
	if whole || !begins {
		return errOccupied
	}
	del, ok := u.drv.(storage.Deleter)
	if !ok {
		return storage.ErrUnsupported
	}
	return del.Delete(ctx, from)
}

// BeginsAs reports how much of src the file at dst is: begins when its bytes
// are src's first ones (a write that stopped, or all of them), whole when they
// are all of them. One file is read after the other: a driver may serve one
// download at a time.
func BeginsAs(ctx context.Context, drv storage.Driver, src, dst string) (begins, whole bool, err error) {
	digest := func(p string, limit int64) (sum string, n int64, more bool, err error) {
		r, err := drv.Read(ctx, p)
		if err != nil {
			return "", 0, false, err
		}
		defer r.Close()
		h := sha256.New()
		var from io.Reader = r
		if limit >= 0 {
			from = io.LimitReader(r, limit)
		}
		if n, err = io.Copy(h, from); err != nil {
			return "", 0, false, err
		}
		if limit >= 0 {
			var one [1]byte
			m, rerr := io.ReadFull(r, one[:])
			if rerr != nil && !errors.Is(rerr, io.EOF) {
				return "", 0, false, rerr
			}
			more = m > 0
		}
		return string(h.Sum(nil)), n, more, nil
	}
	is, n, _, err := digest(dst, -1)
	if err != nil {
		return false, false, err
	}
	want, m, more, err := digest(src, n)
	if err != nil {
		return false, false, err
	}
	begins = n == m && is == want
	return begins, begins && !more, nil
}
