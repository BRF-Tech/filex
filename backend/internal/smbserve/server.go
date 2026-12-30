// Package smbserve is a small SMB 3.1.1 file server for this computer alone: it
// shows folders to the system's own SMB client, so that each can be a drive
// without a driver being installed.
//
// ⚠ What it does not do is the point of it. It listens on 127.0.0.1 and ::1 and
// nowhere else; it speaks SMB 3.1.1 only, with no older dialect to be talked
// down to; every request after the login has to be signed; there is one
// account, whose password the caller makes up for each run; there is no guest,
// no anonymous login and no NTLMv1. A client that wants less is refused.
//
// It is a trimmed and changed copy of github.com/tobychui/smbsrv (MIT, see
// LICENSE and README.md beside this file for the commit and what was changed).
//
// Layout: internal/wire reads and writes messages, internal/crypt signs them,
// internal/auth checks the login, internal/rpc answers IPC$, internal/state
// keeps share modes and byte range locks, and this package ties them to
// Shares.
package smbserve

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/smbserve/internal/auth"
	"github.com/brf-tech/filex/backend/internal/smbserve/internal/state"
	"github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"
)

// Limits. Anything on this computer can connect, so what a connection may hold
// before its login is small, and what it may hold afterwards is bounded too.
const (
	maxTransact     = 1 << 20
	maxPreloginSize = 16 << 10
	maxFrameSize    = maxTransact + 64<<10
	maxCredits      = 512
	maxExtraCredits = 32 // Most a single response adds on top of what was spent
	maxInFlight     = 32 // Requests of one connection running at once
	maxSlow         = 64 // Requests of one connection answered with STATUS_PENDING because they take long
	maxPending      = 256
	maxCompound     = 16
	maxOpens        = 4096 // Of the whole server
	maxTrees        = 16
	maxSessions     = 4
	maxLoginTries   = 3
	maxConns        = 32 // That somebody has logged in on
	maxStrangers    = 8  // Connections nobody has logged in on

	defaultLoginTimeout = 10 * time.Second
	defaultPendingAfter = time.Second
	writeTimeout        = 2 * time.Minute

	// serverName is how the server calls itself; clients connect to localhost.
	serverName = "FILEX"
	workgroup  = "WORKGROUP"

	maxShareName = 80
)

// Config describes one server.
type Config struct {
	// Port to listen on, 0 for a free one. A server that comes back after a
	// crash is given the port it had: the drive that is mapped knows no other.
	Port int

	// Username and Password are the one account. ⚠ They are for one run, made
	// by NewCredentials and handed to the system by a call, never on a command
	// line. Neither is logged.
	Username, Password string

	// Logger is told that a login failed or something broke. ⚠ Never a file's
	// name or an account's: a system offers the signed-in user's name to a
	// server unasked, and the names in an encrypted folder are secrets. Nil is
	// slog.Default().
	Logger *slog.Logger

	// LoginTimeout is how long a connection has to log in, PendingAfter how
	// long a request may take before the client is told that it is being worked
	// on. Zero is the default.
	LoginTimeout time.Duration
	PendingAfter time.Duration
}

// Server is a running server.
type Server struct {
	cfg        Config
	ntHash     []byte
	guid       [16]byte
	machineSID wire.SID
	listeners  []net.Listener

	mu      sync.Mutex
	conns   map[*conn]struct{}
	shares  []*Served
	closed  bool
	fileSeq atomic.Uint64
	opens   atomic.Int64
	wg      sync.WaitGroup
}

// NewCredentials makes up an account for one run.
func NewCredentials() (username, password string) {
	return "filex-" + rand.Text()[:10], rand.Text() + rand.Text()
}

// New checks a config and prepares a server. Call Start to listen.
func New(cfg Config) (*Server, error) {
	if cfg.Username == "" || len(cfg.Password) < 16 {
		return nil, errors.New("smbserve: an account with a password made for this run is required")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.LoginTimeout == 0 {
		cfg.LoginTimeout = defaultLoginTimeout
	}
	if cfg.PendingAfter == 0 {
		cfg.PendingAfter = defaultPendingAfter
	}
	s := &Server{
		cfg:    cfg,
		ntHash: auth.NTHash(cfg.Password),
		conns:  map[*conn]struct{}{},
	}
	s.cfg.Password = ""
	if _, err := rand.Read(s.guid[:]); err != nil {
		return nil, err
	}
	s.machineSID = wire.MachineSID(s.guid[:])
	s.fileSeq.Store(1000)
	return s, nil
}

func (s *Server) log(msg string) {
	s.cfg.Logger.Warn(msg, "component", "smbserve")
}

// listenLoopback listens on one port of 127.0.0.1 and ::1.
//
// ⚠ Both, or not at all: the drive is opened as localhost, which is either of
// them, and a program that had the other one would be sent this one's clients.
// Only a computer without IPv6 has one.
func listenLoopback(port int) ([]net.Listener, error) {
	var lc net.ListenConfig
	ctx := context.Background()
	v6 := false
	if probe, err := lc.Listen(ctx, "tcp6", "[::1]:0"); err == nil {
		v6 = true
		_ = probe.Close()
	}
	var last error
	for try := 0; try < 16; try++ {
		four, err := lc.Listen(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			return nil, err
		}
		if !v6 {
			return []net.Listener{four}, nil
		}
		same := four.Addr().(*net.TCPAddr).Port
		six, err := lc.Listen(ctx, "tcp6", net.JoinHostPort("::1", strconv.Itoa(same)))
		if err == nil {
			return []net.Listener{four, six}, nil
		}
		_ = four.Close()
		last = err
		if port != 0 {
			break
		}
	}
	return nil, last
}

// Start listens and begins accepting connections.
func (s *Server) Start() error {
	ls, err := listenLoopback(s.cfg.Port)
	if err != nil {
		return err
	}
	s.listeners = ls
	for _, l := range ls {
		s.wg.Add(1)
		go s.acceptLoop(l)
	}
	return nil
}

// Port is the one it listens on.
func (s *Server) Port() int {
	if len(s.listeners) == 0 {
		return 0
	}
	return s.listeners[0].Addr().(*net.TCPAddr).Port
}

func (s *Server) acceptLoop(l net.Listener) {
	defer s.wg.Done()
	for {
		nc, err := l.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed || errors.Is(err, net.ErrClosed) {
				return
			}
			// Too many open files, say. The server is still there afterwards.
			time.Sleep(50 * time.Millisecond)
			continue
		}
		s.admit(nc)
	}
}

func fromThisComputer(nc net.Conn) bool {
	tcp, ok := nc.RemoteAddr().(*net.TCPAddr)
	return ok && tcp.IP.IsLoopback()
}

// admit applies the limits that hold before a client has said anything.
func (s *Server) admit(nc net.Conn) {
	if !fromThisComputer(nc) {
		_ = nc.Close()
		return
	}
	s.mu.Lock()
	// ⚠ The one that has waited longest without logging in goes when there are
	// too many, and not the new one: another account's program on this computer
	// could keep the drive's own client out otherwise.
	var oldest *conn
	strangers, known := 0, 0
	for c := range s.conns {
		if c.leaving {
			continue
		}
		if c.known.Load() {
			known++
			continue
		}
		strangers++
		if oldest == nil || c.since.Before(oldest.since) {
			oldest = c
		}
	}
	if s.closed || known >= maxConns {
		s.mu.Unlock()
		_ = nc.Close()
		return
	}
	if strangers < maxStrangers {
		oldest = nil
	}
	if oldest != nil {
		// ⚠ Noted here: it stays in the map until its goroutines have ended, and
		// the next ones to come would pick it again and pile up beside it.
		oldest.leaving = true
	}
	c := newConn(s, nc)
	s.conns[c] = struct{}{}
	s.wg.Add(1)
	s.mu.Unlock()
	if oldest != nil {
		oldest.shutdown()
	}
	go func() {
		defer s.wg.Done()
		c.serve()
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
	}()
}

// Served is a Share a server shows, and what it has to remember about it.
//
// ⚠ There is one server for all the drives of a process, with a share for each:
// Windows has no two ports for one server name (error 3227320331).
type Served struct {
	Share
	srv     *Server
	gone    atomic.Bool
	files   *state.Table
	names   *nameCache
	streams streams
	numbers numbers
	watches watchers
	leases  leases
}

// Add shows a share, under a name no other one has.
func (s *Server) Add(share Share) (*Served, error) {
	name := share.Name()
	if name == "" || strings.EqualFold(name, "IPC$") || strings.ContainsAny(name, "\\/[]:|<>+=;,*?\"") || len([]rune(name)) > maxShareName {
		return nil, ErrBadName
	}
	v := &Served{Share: share, srv: s, files: state.NewTable(), names: newNameCache()}
	v.leases.init()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, other := range s.shares {
		if strings.EqualFold(other.Name(), name) {
			return nil, os.ErrExist
		}
	}
	s.shares = append(s.shares, v)
	return v, nil
}

// served finds a share by its name.
func (s *Server) served(name string) *Served {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.shares {
		if strings.EqualFold(v.Name(), name) {
			return v
		}
	}
	return nil
}

func (s *Server) shareNames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.shares))
	for _, v := range s.shares {
		names = append(names, v.Name())
	}
	return names
}

// Withdraw stops showing the share, and closes the files that were open on it. It
// returns when they are.
func (v *Served) Withdraw() {
	v.gone.Store(true)
	s := v.srv
	s.mu.Lock()
	s.shares = slices.DeleteFunc(s.shares, func(o *Served) bool { return o == v })
	conns := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	list := []*open{}
	for _, c := range conns {
		c.mu.Lock()
		sessions := make([]*session, 0, len(c.sessions))
		for _, sess := range c.sessions {
			sessions = append(sessions, sess)
		}
		c.mu.Unlock()
		for _, sess := range sessions {
			list = append(list, sess.disconnect(func(t *tree) bool { return t.share == v })...)
		}
	}
	s.closeOpens(list)
}

// Changed is told that something at path, or below it, is no longer what it
// was, by a change that did not come through this server. Clients drop what
// they remember of it and list the folder again.
func (v *Served) Changed(path string) {
	v.names.forgetBelow(path)
	v.leases.breakBelow(path)
	v.watches.changedElsewhere(path)
}

// Clients is how many logged-in connections there are.
func (s *Server) Clients() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for c := range s.conns {
		if c.known.Load() {
			n++
		}
	}
	return n
}

// Close stops listening, ends every connection and closes the files that were
// open on it, which uploads what was written to them. It returns when that is
// done.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	list := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		list = append(list, c)
	}
	s.mu.Unlock()

	var err error
	for _, l := range s.listeners {
		err = errors.Join(err, l.Close())
	}
	for _, c := range list {
		c.shutdown()
	}
	s.wg.Wait()
	return err
}
