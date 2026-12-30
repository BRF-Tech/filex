package smbserve

import (
	"bytes"
	"io"
	"log/slog"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hirochachacha/go-smb2"

	"github.com/brf-tech/filex/backend/internal/smbserve/smbtest"
)

const (
	testUserName = "filex-tester"
	testPassword = "a password of this test only"
)

// memShare is a folder in memory that tests can slow down, break and watch.
type memShare struct {
	name     string
	mu       sync.Mutex
	files    map[string]*memFile
	readOnly bool
	calls    []string // Remove, Close and Rename, in order
	touched  []string // Every path that was asked for

	onOpen, onClose func(p string) error // Run without mu
	onReadDir       func()
	readAt          func(off int64)
}

type memFile struct {
	dir  bool
	data []byte
	mod  time.Time
}

func newMemShare() *memShare {
	return &memShare{name: "data", files: map[string]*memFile{"": {dir: true, mod: time.Unix(1700000000, 0)}}}
}

func (m *memShare) put(p, content string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[p] = &memFile{data: []byte(content), mod: time.Now()}
}

func (m *memShare) get(p string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f := m.files[p]
	if f == nil {
		return "", false
	}
	return string(f.data), true
}

func (m *memShare) log(s string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, s)
}

func (m *memShare) logged() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return strings.Join(m.calls, ",")
}

func (m *memShare) Name() string            { return m.name }
func (m *memShare) ReadOnly() bool          { return m.readOnly }
func (m *memShare) Usage() (uint64, uint64) { return 1 << 40, 1 << 39 }

func (f *memFile) info(p string) FileInfo {
	return FileInfo{Name: path.Base(p), Size: int64(len(f.data)), IsDir: f.dir, ModTime: f.mod}
}

func (m *memShare) Stat(p string) (FileInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.touched = append(m.touched, p)
	f := m.files[p]
	if f == nil {
		return FileInfo{}, os.ErrNotExist
	}
	return f.info(p), nil
}

func (m *memShare) ReadDir(p string) ([]FileInfo, error) {
	if m.onReadDir != nil {
		m.onReadDir()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.touched = append(m.touched, p)
	if f := m.files[p]; f == nil || !f.dir {
		return nil, os.ErrNotExist
	}
	out := []FileInfo{}
	for name, f := range m.files {
		if name != "" && dirName(name) == p {
			out = append(out, f.info(name))
		}
	}
	return out, nil
}

type memOpen struct {
	m *memShare
	p string
	f *memFile
}

func (m *memShare) open(p string, create, truncate bool) (File, error) {
	if m.onOpen != nil {
		if err := m.onOpen(p); err != nil {
			return nil, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	f := m.files[p]
	if f == nil {
		if !create {
			return nil, os.ErrNotExist
		}
		f = &memFile{mod: time.Now()}
		m.files[p] = f
	}
	if truncate {
		f.data = nil
	}
	return &memOpen{m, p, f}, nil
}

func (m *memShare) Open(p string, flag int) (File, error) {
	return m.open(p, false, flag&os.O_TRUNC != 0)
}
func (m *memShare) Create(p string) (File, error) { return m.open(p, true, true) }

func (m *memShare) Mkdir(p string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[p] = &memFile{dir: true, mod: time.Now()}
	return nil
}

func (m *memShare) Remove(p string) error {
	m.log("remove " + p)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.files[p] == nil {
		return os.ErrNotExist
	}
	delete(m.files, p)
	return nil
}

func (m *memShare) Rename(from, to string) error {
	m.log("rename " + from + " " + to)
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, f := range m.files {
		if name == from || strings.HasPrefix(name, from+"/") {
			delete(m.files, name)
			m.files[to+name[len(from):]] = f
		}
	}
	return nil
}

func (o *memOpen) ReadAt(b []byte, off int64) (int, error) {
	if o.m.readAt != nil {
		o.m.readAt(off)
	}
	o.m.mu.Lock()
	defer o.m.mu.Unlock()
	if off >= int64(len(o.f.data)) {
		return 0, io.EOF
	}
	n := copy(b, o.f.data[off:])
	if n < len(b) {
		return n, io.EOF
	}
	return n, nil
}

const maxMemFile = 1 << 28

func (o *memOpen) WriteAt(b []byte, off int64) (int, error) {
	o.m.mu.Lock()
	defer o.m.mu.Unlock()
	if off > maxMemFile {
		return 0, ErrTooLarge
	}
	if end := int(off) + len(b); end > len(o.f.data) {
		o.f.data = append(o.f.data, make([]byte, end-len(o.f.data))...)
	}
	o.f.mod = time.Now()
	return copy(o.f.data[off:], b), nil
}

func (o *memOpen) Truncate(size int64) error {
	o.m.mu.Lock()
	defer o.m.mu.Unlock()
	if size > maxMemFile {
		return ErrTooLarge
	}
	data := make([]byte, size)
	copy(data, o.f.data)
	o.f.data = data
	return nil
}

func (o *memOpen) Sync() error { return nil }

func (o *memOpen) Close() error {
	o.m.log("close " + o.p)
	if o.m.onClose != nil {
		return o.m.onClose(o.p)
	}
	return nil
}

func (o *memOpen) Stat() FileInfo {
	o.m.mu.Lock()
	defer o.m.mu.Unlock()
	return o.f.info(o.p)
}

// harness is a running server and its share.
type harness struct {
	srv   *Server
	drive *Served
	share *memShare
	addr  string
	logs  *syncBuffer
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func newHarness(t testing.TB, change ...func(*Config, *memShare)) *harness {
	t.Helper()
	h := &harness{share: newMemShare(), logs: &syncBuffer{}}
	cfg := Config{
		Username: testUserName, Password: testPassword,
		Logger: slog.New(slog.NewTextHandler(h.logs, nil)),
	}
	for _, f := range change {
		f(&cfg, h.share)
	}
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if h.drive, err = srv.Add(h.share); err != nil {
		t.Fatal(err)
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	h.srv = srv
	h.addr = net.JoinHostPort("127.0.0.1", strconv.Itoa(srv.Port()))
	return h
}

// dialSMB logs in with a client this package did not write.
func (h *harness) dialSMB(user, password string) (*smb2.Session, net.Conn, error) {
	nc, err := net.Dial("tcp", h.addr)
	if err != nil {
		return nil, nil, err
	}
	s, err := (&smb2.Dialer{Initiator: &smb2.NTLMInitiator{User: user, Password: password}}).Dial(nc)
	if err != nil {
		_ = nc.Close()
	}
	return s, nc, err
}

func (h *harness) mount(t testing.TB) *smb2.Share {
	t.Helper()
	s, _, err := h.dialSMB(testUserName, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Logoff() })
	fs, err := s.Mount("data")
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

// login is a client with the drive connected.
func login(t *testing.T, h *harness) *smbtest.Client {
	t.Helper()
	return smbtest.Login(t, h.addr, h.share.name, testUserName, testPassword)
}

func eventually(t testing.TB, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatalf("%s: not within 5 s", what)
}
