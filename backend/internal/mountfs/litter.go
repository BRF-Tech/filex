package mountfs

import (
	"context"
	"os"
	"slices"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/oslitter"
)

// The files an operating system writes for itself on every drive it sees
// (internal/oslitter): .DS_Store, ._*, Thumbs.db, desktop.ini. They are kept
// here, in memory, and never sent: a folder that a Mac has once looked into
// would have a .DS_Store at the server for everybody and for good.
//
// It is here and not in the faces, so that FUSE, WinFsp, SMB and WebDAV all do
// it, and alike. One that is at the server already is a file like any other:
// only a new one is kept here.

// Litter is where the system's own files of this drive are.
func (f *FS) Litter() *oslitter.Store { return f.litter }

func litterStat(i oslitter.Info) *cliclient.Stat {
	return &cliclient.Stat{Name: i.Name(), Size: i.Size(), ModTime: i.ModTime()}
}

// littered is the system's own file at p, nil when it is not one or not here.
func (f *FS) littered(p string) *cliclient.Stat {
	if !oslitter.Is(p) {
		return nil
	}
	if i, ok := f.litter.Stat(p); ok {
		return litterStat(i)
	}
	return nil
}

// withLitter is the listing of dir with the system's own files in it. ⚠ list
// may be the one the mount remembers, and is not changed.
func (f *FS) withLitter(dir string, list []*cliclient.Stat) []*cliclient.Stat {
	own := f.litter.In(dir)
	if len(own) == 0 {
		return list
	}
	out := make([]*cliclient.Stat, 0, len(list)+len(own))
	for _, st := range list {
		if !slices.ContainsFunc(own, func(i oslitter.Info) bool { return i.Name() == st.Name }) {
			out = append(out, st)
		}
	}
	for _, i := range own {
		out = append(out, litterStat(i))
	}
	return out
}

// openLitter opens the system's own file at p, and makes it to write.
func (f *FS) openLitter(p string, flags int) *File {
	write := flags&writeFlags != 0
	h := &File{write: write, append: flags&os.O_APPEND != 0}
	if !write {
		h.own = f.litter.Open(p)
	}
	if h.own == nil {
		h.own = f.litter.Create(p, flags&os.O_TRUNC != 0)
	}
	return h
}

// renameLitter is a rename that has one of the system's names in it. done: it
// is over, with err.
func (f *FS) renameLitter(ctx context.Context, from, to string, may replaces) (done bool, err error) {
	if f.littered(from) == nil {
		if !oslitter.Is(to) || oslitter.Is(from) {
			return false, nil
		}
		// A person's file must not become one that is gone with the drive, nor
		// the system's one that everybody gets.
		st, err := f.Stat(ctx, from)
		if err == nil && !st.IsDir {
			err = os.ErrPermission
		}
		return err != nil, err
	}
	replace := may == replaceAny || (may == replaceShown && f.shows(to)) // as with any rename
	if _, err := f.Stat(ctx, to); err == nil && !replace {
		return true, os.ErrExist
	} else if err != nil && Classify(err) != ErrNotFound {
		return true, err
	}
	if oslitter.Is(to) {
		f.litter.Rename(from, to)
		return true, nil
	}
	return true, f.adopt(ctx, from, to)
}

// adopt: something saved under a system's name and renamed is the person's
// file now.
func (f *FS) adopt(ctx context.Context, from, to string) error {
	b, ok := f.litter.Read(from)
	if !ok {
		return os.ErrNotExist
	}
	h, err := f.OpenFile(ctx, to, os.O_RDWR|os.O_TRUNC)
	if Classify(err) == ErrNotFound {
		h, err = f.CreateFile(ctx, to, os.O_RDWR)
	}
	if err != nil {
		return err
	}
	if len(b) > 0 {
		_, err = h.WriteAt(ctx, b, 0)
	}
	if cerr := h.Close(ctx); err == nil {
		err = cerr
	}
	if err == nil {
		f.litter.Remove(from)
	}
	return err
}

// isAt reports whether h is the file at p, which is st.
func (f *FS) isAt(h *File, p string, st *cliclient.Stat) bool {
	if h.own != nil {
		now := f.litter.Open(p)
		return now != nil && h.own.Same(now)
	}
	return h.c.at() == normalize(p) && h.Is(st)
}
