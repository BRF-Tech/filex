package mountctl

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A named pipe that only this user may open, and whose name nobody can have
// taken before.
//
// ⚠ Any user can list the pipes of the computer, and make one with a name like
// these: whoever dials looks whose it is first (ours), because a password goes
// through it.

const pipeBuf = 64 << 10

func pipePrefix(user *windows.SID) string { return `\\.\pipe\filex-mount-` + user.String() + "-" }

func me() (*windows.SID, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return u.User.Sid, nil
}

func listen() (net.Listener, string, error) {
	user, err := me()
	if err != nil {
		return nil, "", err
	}
	id := make([]byte, 6)
	if _, err := rand.Read(id); err != nil {
		return nil, "", err
	}
	// ⚠ The owner is named: for an elevated program Windows takes the
	// Administrators, and then no client would take it for this user's.
	sd, err := windows.SecurityDescriptorFromString("O:" + user.String() + "D:P(A;;GA;;;" + user.String() + ")")
	if err != nil {
		return nil, "", err
	}
	l := &pipes{addr: pipePrefix(user) + hex.EncodeToString(id), sd: sd}
	if l.over, err = windows.CreateEvent(nil, 1, 0, nil); err != nil {
		return nil, "", err
	}
	if l.next, err = l.instance(true); err != nil {
		_ = windows.CloseHandle(l.over)
		return nil, "", fmt.Errorf("the control channel: %w", err)
	}
	return l, l.addr, nil
}

// pipes is the pipe's listening end: always one instance nobody has opened.
type pipes struct {
	addr string
	sd   *windows.SECURITY_DESCRIPTOR
	over windows.Handle // an event: Close

	mu     sync.Mutex // Accept against Close
	next   windows.Handle
	closed sync.Once
}

func (l *pipes) instance(first bool) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(l.addr)
	if err != nil {
		return 0, err
	}
	flags := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED)
	if first {
		flags |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: l.sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	return windows.CreateNamedPipe(name, flags,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		windows.PIPE_UNLIMITED_INSTANCES, pipeBuf, pipeBuf, 0, sa)
}

func (l *pipes) Accept() (net.Conn, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.isOver() {
		return nil, net.ErrClosed
	}
	if l.next == 0 {
		h, err := l.instance(false)
		if err != nil {
			return nil, err
		}
		l.next = h
	}
	if err := l.connect(l.next); err != nil {
		_ = windows.CloseHandle(l.next)
		l.next = 0
		return nil, err
	}
	h := l.next
	l.next, _ = l.instance(false) // the one after it; else at the next Accept
	return wrap(h, l.addr), nil
}

func (l *pipes) isOver() bool {
	ev, _ := windows.WaitForSingleObject(l.over, 0)
	return ev == windows.WAIT_OBJECT_0
}

// connect waits until somebody has opened h, or for Close.
func (l *pipes) connect(h windows.Handle) error {
	done, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(done) }()
	ov := &windows.Overlapped{HEvent: done}
	switch err := windows.ConnectNamedPipe(h, ov); {
	case err == nil || errors.Is(err, windows.ERROR_PIPE_CONNECTED):
		return nil
	case !errors.Is(err, windows.ERROR_IO_PENDING):
		return err
	}
	ev, err := windows.WaitForMultipleObjects([]windows.Handle{done, l.over}, false, windows.INFINITE)
	var n uint32
	if err == nil && ev == windows.WAIT_OBJECT_0 {
		return windows.GetOverlappedResult(h, ov, &n, false)
	}
	// ⚠ ov belongs to the system until the call has ended.
	_ = windows.CancelIoEx(h, ov)
	_ = windows.GetOverlappedResult(h, ov, &n, true)
	if err != nil {
		return err
	}
	return net.ErrClosed
}

func (l *pipes) Close() error {
	l.closed.Do(func() {
		_ = windows.SetEvent(l.over)
		l.mu.Lock() // Accept has let go of next
		defer l.mu.Unlock()
		if l.next != 0 {
			_ = windows.CloseHandle(l.next)
			l.next = 0
		}
	})
	return nil
}

func (l *pipes) Addr() net.Addr { return pipeAddr(l.addr) }

type pipeAddr string

func (pipeAddr) Network() string  { return "pipe" }
func (a pipeAddr) String() string { return string(a) }

// pipe is one open pipe: os.File does overlapped reads, writes and deadlines on
// a handle that was opened for them.
type pipe struct {
	*os.File
	addr string
}

func wrap(h windows.Handle, addr string) net.Conn { return &pipe{os.NewFile(uintptr(h), addr), addr} }

func (p *pipe) LocalAddr() net.Addr  { return pipeAddr(p.addr) }
func (p *pipe) RemoteAddr() net.Addr { return pipeAddr(p.addr) }

var errOther = errors.New("the other end of this channel is not this user")

// self is this user (tests are somebody else).
var self = me

func ours(h windows.Handle) error {
	sd, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	user, err := self()
	if err != nil {
		return err
	}
	if owner == nil || !owner.Equals(user) {
		return errOther
	}
	return nil
}

func dial(ctx context.Context, addr string) (net.Conn, error) {
	name, err := windows.UTF16PtrFromString(addr)
	if err != nil {
		return nil, err
	}
	for {
		// The server learns nothing of this process but that it is there.
		h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_ANONYMOUS, 0)
		if err == nil {
			if err := ours(h); err != nil {
				_ = windows.CloseHandle(h)
				return nil, err
			}
			return wrap(h, addr), nil
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func addresses() ([]string, error) {
	user, err := me()
	if err != nil {
		return nil, err
	}
	all, err := windows.UTF16PtrFromString(`\\.\pipe\*`)
	if err != nil {
		return nil, err
	}
	var d windows.Win32finddata
	h, err := windows.FindFirstFile(all, &d)
	if err != nil {
		return nil, fmt.Errorf("the pipes of this computer: %w", err)
	}
	defer func() { _ = windows.FindClose(h) }()
	var out []string
	for err == nil {
		if addr := `\\.\pipe\` + windows.UTF16ToString(d.FileName[:]); strings.HasPrefix(addr, pipePrefix(user)) {
			out = append(out, addr)
		}
		err = windows.FindNextFile(h, &d)
	}
	return out, nil
}
