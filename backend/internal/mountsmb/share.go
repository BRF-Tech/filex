package mountsmb

import (
	"context"
	"io"
	"os"
	"path"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/smbserve"
)

// drive is a mountfs.FS as smbserve shows it. It translates and decides nothing,
// but for how a name is spelled (spelled).
type drive struct {
	fs       *mountfs.FS
	name     string
	since    time.Time
	patience time.Duration
	defers   bool // defers
	spelled  spelled
	later    later
	tell     func(p string) // has the system look at p again

	work sync.WaitGroup // Saves, also those nobody waits for any more
}

// patience is how long a client waits for an upload before it is told that its
// file is saved. ⚠ macOS gives up on any answer after 120 seconds, and
// STATUS_PENDING does not make it wait longer (measured, filex-windows-lab); a
// file that was complete at the server was an error in `cp`.
//
// The upload goes on. When it fails, mountfs keeps what was written on this
// computer and says so (Config.Notice).
const patience = 60 * time.Second

func newDrive(fs *mountfs.FS, name string) *drive {
	d := &drive{fs: fs, name: name, since: time.Now(), patience: patience, defers: defers(), tell: func(string) {}}
	fs.Owes(func() (docs []string) {
		for _, s := range d.later.steps() {
			if s.to != "" {
				docs = append(docs, "/"+s.to)
			}
		}
		return docs
	})
	return d
}

func (d *drive) Name() string   { return d.name }
func (d *drive) ReadOnly() bool { return d.fs.ReadOnly() }

func (d *drive) Usage() (total, free uint64) {
	const block = 4096
	t, f, _ := d.fs.Space(context.Background(), "/").Blocks(block)
	return t * block, f * block
}

// failure is err as smbserve tells it to a client. What each error means is
// mountfs's judgement (errkind.go); only the words are here.
func failure(err error) error {
	switch mountfs.Classify(err) {
	case mountfs.ErrNone:
		return nil
	case mountfs.ErrNotFound:
		return os.ErrNotExist
	case mountfs.ErrDenied, mountfs.ErrEncrypted:
		return os.ErrPermission
	case mountfs.ErrExists:
		return os.ErrExist
	case mountfs.ErrReadOnlyFS:
		return smbserve.ErrReadOnly
	case mountfs.ErrNoSpace:
		return smbserve.ErrNoSpace
	case mountfs.ErrTooBig:
		return smbserve.ErrTooLarge
	case mountfs.ErrBadName, mountfs.ErrNameTooLong:
		return smbserve.ErrBadName
	case mountfs.ErrStale:
		return smbserve.ErrStale
	}
	return err
}

func (d *drive) info(name string, st *cliclient.Stat) smbserve.FileInfo {
	when := st.ModTime
	if when.IsZero() {
		// A storage has no date. One that does not move, or every folder would
		// have changed at every look.
		when = d.since
	}
	return smbserve.FileInfo{Name: name, Size: st.Size, IsDir: st.IsDir, ModTime: when}
}

func (d *drive) Stat(p string) (smbserve.FileInfo, error) {
	var out smbserve.FileInfo
	err := d.at(p, func(real string) error {
		st, err := d.fs.Stat(context.Background(), real)
		if err == nil {
			out = d.info(path.Base(p), st)
		}
		return err
	})
	return out, err
}

func (d *drive) ReadDir(p string) ([]smbserve.FileInfo, error) {
	list, err := d.list(p)
	if err != nil {
		return nil, err
	}
	out := make([]smbserve.FileInfo, 0, len(list))
	for _, st := range list {
		name := d.spelled.as("/"+p, path.Base(st.Name), list)
		out = append(out, d.info(name, st))
	}
	return out, nil
}

// spelled are the names programs gave with letters and marks apart (NFD), which
// an encrypted folder keeps in one piece (NFC).
//
// ⚠ Windows does not ask for a name that a listing of the last ten seconds did
// not have, and the two forms are two names to it: a program that saved a file
// and opened it again was told that it is not there. So a name is listed the
// way it was given here, for as long as the drive lives.
type spelled struct {
	mu    sync.Mutex
	names map[string]string // by the path in one piece
}

const maxSpelled = 10000

func (s *spelled) given(p string) {
	one := norm.NFC.String(p)
	if one == p {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.names == nil || len(s.names) >= maxSpelled {
		s.names = map[string]string{}
	}
	s.names[one] = path.Base(p)
}

// as is what name, listed in dir with the others, is called there.
func (s *spelled) as(dir, name string, others []*cliclient.Stat) string {
	s.mu.Lock()
	given := s.names[norm.NFC.String(path.Join(dir, name))]
	s.mu.Unlock()
	if given == "" || given == name || norm.NFC.String(name) != name {
		return name
	}
	for _, st := range others {
		if path.Base(st.Name) == given {
			return name // The server keeps both
		}
	}
	return given
}

func (d *drive) Open(p string, flag int) (smbserve.File, error) {
	var f *mountfs.File
	err := d.at(p, func(real string) (err error) {
		f, err = d.fs.OpenFile(context.Background(), real, flag)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &file{d: d, f: f, name: path.Base(p)}, nil
}

func (d *drive) Create(p string) (smbserve.File, error) {
	var f *mountfs.File
	err := d.anew(p, func(real string) (err error) {
		f, err = d.fs.CreateFile(context.Background(), real, os.O_RDWR)
		return err
	})
	if err != nil {
		return nil, err
	}
	d.spelled.given("/" + p)
	return &file{d: d, f: f, name: path.Base(p)}, nil
}

func (d *drive) Mkdir(p string) error {
	err := d.anew(p, func(real string) error { return d.fs.Mkdir(context.Background(), real) })
	if err == nil {
		d.spelled.given("/" + p)
	}
	return err
}

func (d *drive) Remove(p string) error {
	return d.change(step{from: p}, func() error { return d.fs.RemoveOnClose(context.Background(), "/"+p) })
}

func (d *drive) Rename(from, to string) error {
	err := d.change(step{from, to}, func() error { return d.fs.Rename(context.Background(), "/"+from, "/"+to) })
	if err == nil {
		d.spelled.given("/" + to)
	}
	return err
}

// file is a mountfs.File.
type file struct {
	d    *drive
	f    *mountfs.File
	name string
	late atomic.Bool // what it holds takes longer than patience to upload
}

// save runs do and answers its error, or nil when it takes longer than
// patience. What is written would outlive this process by then.
func (f *file) save(do func() error) error {
	d, wait := f.d, f.d.patience
	if f.late.Load() {
		wait = d.little() // the flush before this close has waited for it
	}
	ended := make(chan error, 1)
	d.work.Go(func() { ended <- do() })
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case err := <-ended:
		return failure(err)
	case <-t.C:
	}
	f.late.Store(true)
	safe := make(chan struct{})
	d.work.Go(func() { defer close(safe); f.f.KeepMeanwhile() })
	t.Reset(d.patience / 2)
	select {
	case err := <-ended:
		return failure(err)
	case <-safe:
	case <-t.C:
	}
	return nil
}

// little is how long the next step of a save waits for an upload that is known
// to take long.
func (d *drive) little() time.Duration { return d.patience / 12 }

func (f *file) ReadAt(b []byte, off int64) (int, error) {
	n, err := f.f.ReadAt(context.Background(), b, off)
	if err != nil && err != io.EOF {
		return n, failure(err)
	}
	if n < len(b) {
		return n, io.EOF
	}
	return n, nil
}

func (f *file) WriteAt(b []byte, off int64) (int, error) {
	f.late.Store(false)
	n, err := f.f.WriteAt(context.Background(), b, off)
	return n, failure(err)
}

func (f *file) Truncate(size int64) error { return failure(f.f.Truncate(context.Background(), size)) }
func (f *file) Sync() error               { return f.save(func() error { return f.f.Save(context.Background()) }) }
func (f *file) Close() error {
	return f.save(func() error { return f.f.Close(context.Background()) })
}
func (f *file) Stat() smbserve.FileInfo { return f.d.info(f.name, f.f.Stat()) }
