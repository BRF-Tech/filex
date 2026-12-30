//go:build windows

package osmount

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	"golang.org/x/sys/windows"
)

// Windows attaches a share on a port of our own from Windows 11 24H2 and
// Server 2025 on, for any user. It is asked through WMI, by the method that is
// behind New-SmbMapping: `net use` takes the password on its command line, and
// how WNetAddConnection4 is given a port is documented nowhere.
//
// What it says no with, measured in filex-windows-lab:
//
//	1937        the policy "block NTLM" is on
//	3227320331  the policy "enable alternative ports" is off, or there is a
//	            connection to localhost on another port already
//	1219        the same, with another user name
//	53          a server of ours was there a moment ago and is gone

var (
	mpr                 = windows.NewLazySystemDLL("mpr.dll")
	procGetConnection   = mpr.NewProc("WNetGetConnectionW")
	procCancelConnected = mpr.NewProc("WNetCancelConnection2W")
)

// otherPort is Windows' answer when it does not connect to a second port of one
// server name (above).
const otherPort = 3227320331

// errOldWindows is a Windows whose SMB client knows port 445 only.
var errOldWindows = errors.New("this Windows can connect network drives on port 445 only; other ports need Windows 11 24H2 or Windows Server 2025")

// MountSMB maps the share to a drive letter, for this login and not for the
// next one.
//
// ⚠⚠ An answer without an error does not mean that the drive is this server:
// with EnableAlternativePorts off Windows can connect to port 445 instead, to
// whatever is there. The caller tries the drive out.
func MountSMB(ctx context.Context, s SMB) (*Mounted, error) {
	drive := s.Mountpoint
	if drive == "" {
		if drive = FreeDriveLetter(); drive == "" {
			return nil, ErrNoLetter
		}
	}
	if !isLetter(drive) {
		return nil, fmt.Errorf("on Windows the mountpoint is a free drive letter, like Z: (not %q)", drive)
	}
	mapped := make(chan error, 1)
	go func() { mapped <- mapSoon(ctx, s, drive) }()
	select {
	case err := <-mapped:
		if err != nil {
			return nil, fmt.Errorf("connecting %s to the drive on this computer: %w", drive, err)
		}
	case <-ctx.Done():
		// It cannot be called off, and must not come through later.
		go func() {
			if <-mapped == nil {
				_ = unmapSMB(drive)
			}
		}()
		return nil, ctx.Err()
	}
	return &Mounted{
		Where:    drive,
		Path:     drive + `\`,
		Left:     Attachment{How: byLetter, At: drive},
		Attached: func() bool { return isMapped(drive) },
		Unmount:  func() error { return unmapSMB(drive) },
	}, nil
}

// mapSoon maps the drive, and goes on trying for a while where Windows still
// has the drive in mind that was there before: when a server of ours is gone
// before its drive, "localhost" stays unreachable for some seconds, whatever is
// there by then (measured in filex-windows-lab after a filex was killed).
func mapSoon(ctx context.Context, s SMB, drive string) error {
	began := time.Now()
	for {
		err := mapSMB(s, drive)
		var no windows.Errno
		if err == nil || !errors.As(err, &no) || time.Since(began) > staysGone(no, s.Alone) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// staysGone is how long an answer of Windows' can be about the server before.
// Measured: 30 seconds and a little more after a filex was killed while a
// program looked at its drive.
func staysGone(no windows.Errno, alone bool) time.Duration {
	const long = 75 * time.Second
	switch no {
	case windows.ERROR_BAD_NETPATH, windows.ERROR_NETNAME_DELETED, windows.ERROR_UNEXP_NET_ERR,
		windows.ERROR_BAD_NET_NAME, windows.ERROR_CONNECTION_REFUSED:
		return long
	case windows.ERROR_SESSION_CREDENTIAL_CONFLICT, otherPort:
		// Also the answer for as long as another filex has a drive this way.
		if alone {
			return long
		}
	}
	return 0
}

func mapSMB(s SMB, drive string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const alreadyInitialised = 1 // S_FALSE
	if err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED); err != nil {
		var o *ole.OleError
		if !errors.As(err, &o) || o.Code() != alreadyInitialised {
			return err
		}
	}
	defer ole.CoUninitialize()

	unknown, err := oleutil.CreateObject("WbemScripting.SWbemLocator")
	if err != nil {
		return err
	}
	defer unknown.Release()
	locator, err := unknown.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return err
	}
	defer locator.Release()

	// The error of a script object is that it raised one; what it was is inside.
	said := func(err error) error {
		var o *ole.OleError
		if !errors.As(err, &o) {
			return err
		}
		if ex, ok := o.SubError().(ole.EXCEPINFO); ok && ex.Error() != "" {
			return fmt.Errorf("%s (error %d)", ex.Error(), o.Code())
		}
		return fmt.Errorf("%w (error %d)", err, o.Code())
	}
	get := func(on *ole.IDispatch, call func(*ole.IDispatch, string, ...any) (*ole.VARIANT, error), name string, args ...any) (*ole.IDispatch, error) {
		v, err := call(on, name, args...)
		if err != nil {
			return nil, said(err)
		}
		d := v.ToIDispatch()
		if d == nil {
			_ = v.Clear()
			return nil, fmt.Errorf("%s: nothing came back", name)
		}
		return d, nil
	}
	service, err := get(locator, oleutil.CallMethod, "ConnectServer", ".", `root\Microsoft\Windows\SMB`)
	if err != nil {
		return err
	}
	defer service.Release()
	security, err := get(service, oleutil.GetProperty, "Security_")
	if err != nil {
		return err
	}
	defer security.Release()
	// The drive is made for whoever calls, not for the service that makes it.
	const impersonate = 3
	if _, err := oleutil.PutProperty(security, "ImpersonationLevel", impersonate); err != nil {
		return said(err)
	}
	class, err := get(service, oleutil.CallMethod, "Get", "MSFT_SmbMapping")
	if err != nil {
		return err
	}
	defer class.Release()
	methods, err := get(class, oleutil.GetProperty, "Methods_")
	if err != nil {
		return err
	}
	defer methods.Release()
	method, err := get(methods, oleutil.CallMethod, "Item", "Create")
	if err != nil {
		return err
	}
	defer method.Release()
	params, err := get(method, oleutil.GetProperty, "InParameters")
	if err != nil {
		return err
	}
	defer params.Release()
	in, err := get(params, oleutil.CallMethod, "SpawnInstance_")
	if err != nil {
		return err
	}
	defer in.Release()
	fields, err := get(in, oleutil.GetProperty, "Properties_")
	if err != nil {
		return err
	}
	defer fields.Release()

	for _, p := range []struct {
		name  string
		value any
	}{
		// ⚠ The port first: a Windows that has no such parameter would go on
		// to connect to 445.
		{"TcpPort", int32(s.Port)}, //nolint:gosec // a port
		{"LocalPath", drive},
		{"RemotePath", `\\` + host + `\` + s.Share},
		{"UserName", s.Username},
		{"Password", s.Password},
		{"Persistent", false},
		{"SaveCredentials", false},
		{"RequireIntegrity", true},
	} {
		field, err := get(fields, oleutil.CallMethod, "Item", p.name)
		if err != nil {
			if p.name == "TcpPort" {
				return fmt.Errorf("%w (%v)", errOldWindows, err)
			}
			return fmt.Errorf("%s: %w", p.name, err)
		}
		_, err = oleutil.PutProperty(field, "Value", p.value)
		field.Release()
		if err != nil {
			return fmt.Errorf("%s: %w", p.name, said(err))
		}
	}
	out, err := get(class, oleutil.CallMethod, "ExecMethod_", "Create", in)
	if err != nil {
		if n := lastSMBError(); n != 0 {
			return refused(n)
		}
		return err
	}
	defer out.Release()
	code, err := oleutil.GetProperty(out, "ReturnValue")
	if err != nil {
		return said(err)
	}
	defer func() { _ = code.Clear() }()
	if n := uint32(code.Val); n != 0 { //nolint:gosec // the 32 bits of a status
		return refused(n)
	}
	return nil
}

func refused(n uint32) error {
	if n == otherPort || windows.Errno(n) == windows.ERROR_SESSION_CREDENTIAL_CONFLICT {
		return busy{n}
	}
	return fmt.Errorf("%w (error %d)", windows.Errno(n), n)
}

// busy is an answer that says less than what it is about.
type busy struct{ n uint32 }

func (e busy) Unwrap() error { return windows.Errno(e.n) }
func (e busy) Error() string {
	return fmt.Sprintf("another filex mount is connected this way already, or a policy forbids other ports than 445 (error %d)", e.n)
}

// lastSMBError is the number of what went wrong in the WMI call just made on
// this thread, 0 when Windows does not say. The call itself says "Generic
// failure" to everything.
func lastSMBError() uint32 {
	unknown, err := oleutil.CreateObject("WbemScripting.SWbemLastError")
	if err != nil {
		return 0
	}
	defer unknown.Release()
	last, err := unknown.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return 0
	}
	defer last.Release()
	code, err := oleutil.GetProperty(last, "error_Code")
	if err != nil {
		return 0
	}
	defer func() { _ = code.Clear() }()
	switch v := code.Value().(type) {
	case int32:
		return uint32(v) //nolint:gosec // the 32 bits of an error
	case uint32:
		return v
	}
	return 0
}

// unmapSMB takes the drive away, whatever is still open on it.
func unmapSMB(drive string) error {
	name, err := windows.UTF16PtrFromString(drive)
	if err != nil {
		return err
	}
	const force = 1
	code, _, _ := procCancelConnected.Call(uintptr(unsafe.Pointer(name)), 0, force)
	switch errno := windows.Errno(code); errno {
	case 0, windows.ERROR_NOT_CONNECTED:
		return nil
	default:
		return fmt.Errorf("disconnecting %s: %w", drive, errno)
	}
}

// isMapped reports whether drive is a network drive, also one that cannot be
// reached just now.
func isMapped(drive string) bool {
	name, err := windows.UTF16PtrFromString(drive)
	if err != nil {
		return false
	}
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	code, _, _ := procGetConnection.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	errno := windows.Errno(code)
	return errno != windows.ERROR_NOT_CONNECTED && errno != windows.ERROR_BAD_DEVICE
}
