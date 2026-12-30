// Package mountsmb is the SMB face of a mount: the system's own SMB client
// connects a drive to a server in this process (internal/smbserve). It needs no
// driver, and Windows and macOS have such a client built in.
package mountsmb

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountvia"
	"github.com/brf-tech/filex/backend/internal/oslitter"
	"github.com/brf-tech/filex/backend/internal/osmount"
	"github.com/brf-tech/filex/backend/internal/smbserve"
)

// Face attaches a drive over SMB.
type Face struct{}

func (Face) Name() string { return mountvia.SMB }

// Attach serves req.FS and has the system connect to it.
//
// ⚠ The second `filex mount` of a computer cannot: Windows has no two ports for
// one server name, and says 3227320331. Drives of one process share a server.
func (Face) Attach(ctx context.Context, req mountvia.Request) (mountvia.Mount, error) {
	return attach(ctx, req, osmount.MountSMB)
}

func attach(ctx context.Context, req mountvia.Request, system func(context.Context, osmount.SMB) (*osmount.Mounted, error)) (mountvia.Mount, error) {
	s, err := serve(req.FS, req.Label)
	if err != nil {
		return nil, err
	}
	at, err := system(ctx, osmount.SMB{
		Port: s.srv.Port(), Share: s.share.Name(), Username: s.username, Password: s.password, Mountpoint: req.Mountpoint, Alone: s.alone,
	})
	if err != nil {
		s.stop()
		return nil, err
	}
	m := &mount{at: at, served: s, gone: make(chan struct{})}
	go m.watch()
	return m, nil
}

// The server of this process, shared by its drives.
var process server

type server struct {
	mu                 sync.Mutex
	srv                *smbserve.Server
	username, password string
	drives             int
	alone              bool
	notAlone           func()
	// port is the one the last server had. A drive the system still holds knows
	// no other, and no other login: Windows went on asking with the old one, and
	// a drive attached meanwhile lost saves to it.
	port int
}

// end closes the server. The caller holds mu.
func (p *server) end() {
	_ = p.srv.Close()
	p.notAlone()
	p.srv = nil
}

// served is one drive on the server.
type served struct {
	srv                *smbserve.Server
	share              *smbserve.Served
	drive              *drive
	untold             func()
	username, password string
	alone              bool   // No other filex of this account has drives this way
	unclaim            func() // Gives the share's name back
	once               sync.Once
}

func serve(fs *mountfs.FS, label string) (*served, error) {
	p := &process
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.srv == nil {
		if p.port == 0 {
			p.username, p.password = smbserve.NewCredentials()
		}
		start := func(port int) (*smbserve.Server, error) {
			srv, err := smbserve.New(smbserve.Config{Port: port, Username: p.username, Password: p.password})
			if err == nil {
				err = srv.Start()
			}
			return srv, err
		}
		srv, err := start(p.port)
		if err != nil && p.port != 0 {
			// Somebody else has it by now, and may hear the old login
			p.username, p.password = smbserve.NewCredentials()
			srv, err = start(0)
		}
		if err != nil {
			return nil, fmt.Errorf("the drive's server on this computer: %w", err)
		}
		p.srv, p.port = srv, srv.Port()
		p.notAlone, p.alone = alone()
	}
	s := &served{srv: p.srv, username: p.username, password: p.password, alone: p.alone}
	var err error
	for i, name := 1, shareName(label); ; i++ {
		s.drive = newDrive(fs, name)
		var free bool
		if s.unclaim, free = claim(name); free || i >= maxClaims {
			if s.share, err = s.srv.Add(s.drive); !errors.Is(err, os.ErrExist) {
				break
			}
		}
		s.unclaim()
		name = fmt.Sprintf("%s (%d)", shareName(label), i+1)
	}
	if err != nil {
		s.unclaim()
		if p.drives == 0 {
			p.end()
		}
		return nil, err
	}
	p.drives++
	s.drive.tell = s.share.Changed
	s.untold = fs.OnChange(s.changed)
	return s, nil
}

// changed has the system hear what somebody else did on the server: a file
// manager with the folder open shows it, and what the system remembers of the
// file is asked for again.
func (s *served) changed(c mountfs.Change) {
	for _, p := range []string{c.Path, c.To} {
		if p, ok := s.drive.later.steps().shown(strings.Trim(p, "/")); ok && p != "" {
			s.share.Changed(p)
		}
	}
}

// stop ends the drive, saves what is open on it, and ends the server with the
// last one.
func (s *served) stop() {
	s.once.Do(func() {
		s.untold()
		s.share.Withdraw()
		s.drive.work.Wait()
		s.unclaim()
		p := &process
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.drives--; p.drives == 0 {
			p.end()
		}
	})
}

// maxClaims ends the search for a name nobody on this computer uses.
const maxClaims = 50

// shareName is label as a share's name. Explorer and Finder show it as the name
// of the drive.
func shareName(label string) string {
	name := strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(`\/[]:|<>+=;,*?"%$`, r) {
			return '_'
		}
		return r
	}, strings.TrimSpace(label))
	if r := []rune(name); len(r) > 60 {
		name = strings.TrimSpace(string(r[:60]))
	}
	if strings.Trim(name, "._ ") == "" {
		return "filex"
	}
	return name
}

type mount struct {
	at     *osmount.Mounted
	served *served
	gone   chan struct{}
	once   sync.Once

	mu sync.Mutex // Held while it is detached
}

func (m *mount) Path() string  { return m.at.Path }
func (m *mount) Where() string { return m.at.Where }

// LeavesCopies: none were found on Windows, with a file open and up to 30
// minutes after the drive was gone (filex-windows-lab). The share
// also forbids keeping its files offline.
func (m *mount) LeavesCopies() bool       { return false }
func (m *mount) Litter() *oslitter.Store  { return m.served.drive.fs.Litter() }
func (m *mount) Left() osmount.Attachment { return m.at.Left }
func (m *mount) Wait()                    { <-m.gone }

const lookEvery = 2 * time.Second

// watch finds out that somebody else has detached the drive.
func (m *mount) watch() {
	tick := time.NewTicker(lookEvery)
	defer tick.Stop()
	for {
		select {
		case <-m.gone:
			return
		case <-tick.C:
		}
		m.mu.Lock()
		still := m.at.Attached()
		m.mu.Unlock()
		if !still {
			m.end()
			return
		}
	}
}

func (m *mount) end() {
	m.once.Do(func() {
		m.served.stop()
		close(m.gone)
	})
}

// Unmount detaches the drive first and stops the server then: the other way
// round Windows waits half a minute for a server that is gone.
func (m *mount) Unmount() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	select {
	case <-m.gone:
		return nil
	default:
	}
	if err := m.at.Unmount(); err != nil {
		return err
	}
	m.end()
	return nil
}
