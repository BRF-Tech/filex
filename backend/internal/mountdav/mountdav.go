// Package mountdav is the WebDAV face of `filex mount`: a drive the operating
// system connects, with the WebDAV client it comes with, to a server on this
// same computer. Nothing has to be installed.
//
// It translates and decides nothing (internal/mountvia). What it has to add is
// what WebDAV cannot say, and what the systems' clients get wrong:
//
//   - A LOCK is what a program opening a file for writing looks like from here.
//     So a LOCK opens the file in mountfs - which takes the document's lock at
//     the filex server - and the open file is kept until the lock ends. The
//     version it was opened at is the one the save is of.
//   - A file that cannot be written is refused at the LOCK (423), and a save
//     is not refused after it: Windows then deletes the program's file, and
//     Office says "saved" (docs: filex-windows-lab run 52079799376). What the
//     filex server does not take is kept on this computer, and the person is
//     told, by mountfs.
//   - Windows makes a file with an empty PUT, before it locks it. That file is
//     kept back until the LOCK or the content comes, so that nobody else is
//     given an empty one.
//   - A system that has the file in a cache of its own does not read it again
//     (cached, drive.go).
package mountdav

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/davlock"
	"github.com/brf-tech/filex/backend/internal/davlogin"
	"github.com/brf-tech/filex/backend/internal/filelock"
	"github.com/brf-tech/filex/backend/internal/localdav"
	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountvia"
	"github.com/brf-tech/filex/backend/internal/oslitter"
	"github.com/brf-tech/filex/backend/internal/osmount"
)

// Face attaches a drive over WebDAV.
type Face struct {
	// SpoolDir is where a file waits while it arrives, encrypted; "" is the
	// system's temporary folder.
	SpoolDir string
	// NoOS only serves: the person opens the address in a WebDAV client.
	NoOS bool
}

func (Face) Name() string { return mountvia.DAV }

func (f Face) Attach(ctx context.Context, req mountvia.Request) (mountvia.Mount, error) {
	m, err := serve(req, f.SpoolDir, osmount.DAVFileLimit())
	if err != nil {
		return nil, err
	}
	if f.NoOS {
		if err := m.showLogin(); err != nil {
			_ = m.Unmount()
			return nil, err
		}
		return m, nil
	}
	at := osmount.DAV{URL: m.url, Mountpoint: req.Mountpoint, Label: req.Label, Home: osmount.DrivesHome, Login: m.login}
	m.os, err = osmount.MountDAV(ctx, at)
	if err != nil && runtime.GOOS == "linux" && at.Mountpoint != "" {
		// Only davfs2 mounts at a folder, and it wants root. A drive in the file
		// manager is better than none.
		folder := err
		at.Mountpoint = ""
		if m.os, err = osmount.MountDAV(ctx, at); err != nil {
			err = errors.Join(folder, err)
		}
	}
	if err != nil {
		_ = m.Unmount()
		return nil, err
	}
	go m.watch()
	return m, nil
}

// mount is one drive and its server.
type mount struct {
	url   string
	login *davlogin.Login // nil: its server asks for none (osmount.NewLogin)
	// loginDir holds the file with it, for a person who connects a client.
	loginDir, loginFile string

	d    *drive
	srv  *http.Server
	os   *osmount.Mounted
	stop context.CancelFunc

	once sync.Once
	err  error
	gone chan struct{}
}

// serve starts the server of a drive.
func serve(req mountvia.Request, spool string, limit int64) (*mount, error) {
	secret, err := localdav.NewSecret()
	if err != nil {
		return nil, err
	}
	login, err := osmount.NewLogin(runtime.GOOS)
	if err != nil {
		return nil, err
	}
	lns, port, err := localdav.Listen()
	if err != nil {
		return nil, err
	}
	d := newDrive(req, spool, limit)
	d.dav.Prefix = "/" + secret
	ctx, stop := context.WithCancel(context.Background())
	m := &mount{
		login: login, d: d, stop: stop, gone: make(chan struct{}),
		url: fmt.Sprintf("http://localhost:%d/%s/", port, secret),
		srv: &http.Server{ReadHeaderTimeout: 30 * time.Second},
	}
	m.srv.Handler = localdav.Named(func() int { return port }, login.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if localdav.Enter(w, r, secret, port) {
			d.ServeHTTP(w, r)
		}
	})))
	for _, ln := range lns {
		go func() { _ = m.srv.Serve(ln) }()
	}
	go d.look(ctx)
	return m, nil
}

// showLogin writes the login where only this account can read it.
func (m *mount) showLogin() (err error) {
	if m.login == nil {
		return nil
	}
	if m.loginDir, err = os.MkdirTemp("", "filex-mount-"); err != nil {
		return err
	}
	m.loginFile, err = m.login.File(m.loginDir)
	return err
}

// LoginFile holds the user name and the password a client has to give, a line
// each. "" when there is nothing to tell. It is gone when the mount ends.
func (m *mount) LoginFile() string { return m.loginFile }

func (m *mount) Path() string {
	if m.os == nil {
		return ""
	}
	return m.os.Path
}

func (m *mount) Where() string {
	if m.os == nil {
		return m.url
	}
	return m.os.Where
}

func (m *mount) LeavesCopies() bool      { return m.os != nil && osmount.DAVLeavesCopies }
func (m *mount) Litter() *oslitter.Store { return m.d.fs.Litter() }
func (m *mount) Wait()                   { <-m.gone }

func (m *mount) Left() osmount.Attachment {
	if m.os == nil {
		return osmount.Attachment{}
	}
	return m.os.Left
}

// watch ends the mount when somebody detaches the drive.
func (m *mount) watch() {
	missing := 0
	for {
		select {
		case <-m.gone:
			return
		case <-time.After(5 * time.Second):
		}
		if m.os.Attached() {
			missing = 0
		} else if missing++; missing == 3 {
			_ = m.end(false)
			return
		}
	}
}

func (m *mount) Unmount() error { return m.end(true) }

// end detaches the drive first, so that no program writes to a server that is
// going, and waits for what is still being saved.
func (m *mount) end(detach bool) error {
	m.once.Do(func() {
		if detach && m.os != nil {
			m.err = m.os.Unmount()
		}
		m.stop()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if m.srv.Shutdown(ctx) != nil {
			_ = m.srv.Close()
		}
		m.d.close()
		if m.loginDir != "" {
			_ = os.Remove(m.loginFile)
			_ = os.Remove(m.loginDir)
		}
		close(m.gone)
	})
	<-m.gone
	return m.err
}

// newDrive is the server without its door (serve, and the tests).
func newDrive(req mountvia.Request, spool string, limit int64) *drive {
	table := filelock.NewMemory()
	d := &drive{
		fs: req.FS, debug: req.Debug, lang: req.Lang, say: req.Say, spool: spool, limit: limit,
		locks: table, now: time.Now, patience: patience, born: time.Now(),
		held: map[string]*held{}, seen: map[string]seen{}, told: map[string]bool{}, unsent: map[string]time.Time{},
	}
	if d.say == nil {
		d.say = func(mountvia.Notice) {}
	}
	d.dav = &davlock.Handler{
		FileSystem: files{d},
		Locks:      davlock.New(table),
		OwnDates:   true, // drive.date
		Logger: func(r *http.Request, err error) {
			switch {
			case req.Debug && err != nil:
				slog.Info("webdav", slog.String("method", r.Method), slog.String("path", r.URL.Path), slog.Any("err", err))
			case err != nil && mountfs.Classify(err) == mountfs.ErrIO && !errors.Is(err, context.Canceled):
				slog.Debug("webdav", slog.String("method", r.Method), slog.Any("err", err))
			}
		},
	}
	return d
}

// systemName is the system in a notice.
func systemName() string {
	switch runtime.GOOS {
	case "windows":
		return "Windows"
	case "darwin":
		return "macOS"
	}
	return "Linux"
}
