package holdoff

import (
	"errors"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	registerClass  = user32.NewProc("RegisterClassExW")
	createWindow   = user32.NewProc("CreateWindowExW")
	destroyWindow  = user32.NewProc("DestroyWindow")
	defWindowProc  = user32.NewProc("DefWindowProcW")
	getMessage     = user32.NewProc("GetMessageW")
	dispatch       = user32.NewProc("DispatchMessageW")
	postMessage    = user32.NewProc("PostMessageW")
	postQuit       = user32.NewProc("PostQuitMessage")
	blockCreate    = user32.NewProc("ShutdownBlockReasonCreate")
	blockDestroy   = user32.NewProc("ShutdownBlockReasonDestroy")
	setParameters  = kernel32.NewProc("SetProcessShutdownParameters")
	windowProc     = syscall.NewCallback(proc)
	windowClass, _ = windows.UTF16PtrFromString("filex-holdoff")
)

const (
	wmDestroy         = 0x0002
	wmClose           = 0x0010
	wmQueryEndSession = 0x0011
	wmEndSession      = 0x0016
	wmReason          = 0x8000 + 1 // WM_APP + 1: the reason is another one now
)

type wndClassEx struct {
	size, style                        uint32
	proc                               uintptr
	clsExtra, wndExtra                 int32
	instance, icon, cursor, background windows.Handle
	menuName, className                *uint16
	iconSm                             windows.Handle
}

type message struct {
	hwnd    windows.Handle
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	x, y    int32
	private uint32
}

// window is a window nobody sees, which is asked before the session ends. Its
// thread alone may say that there is a reason to wait.
//
// ⚠ It has to be a top-level one: a message-only window is never asked.
type window struct {
	hwnd  uintptr
	ended func()
	over  chan struct{}

	mu   sync.Mutex
	why  string
	said chan error
}

// the is the one window of this process: a window procedure has no other way to
// know whose it is.
var (
	theMu sync.Mutex
	the   *window
)

func open(ended func()) system {
	w := &window{ended: ended, over: make(chan struct{}), said: make(chan error, 1)}
	theMu.Lock()
	if the != nil {
		theMu.Unlock()
		return nil
	}
	the = w
	theMu.Unlock()
	made := make(chan error, 1)
	go w.run(made)
	if <-made != nil {
		theMu.Lock()
		the = nil
		theMu.Unlock()
		return nil
	}
	return w
}

func (w *window) run(made chan<- error) {
	defer close(w.over)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	class := wndClassEx{proc: windowProc, className: windowClass}
	class.size = uint32(unsafe.Sizeof(class))
	if atom, _, err := registerClass.Call(uintptr(unsafe.Pointer(&class))); atom == 0 && !errors.Is(err, windows.ERROR_CLASS_ALREADY_EXISTS) {
		made <- err
		return
	}
	hwnd, _, err := createWindow.Call(0, uintptr(unsafe.Pointer(windowClass)), uintptr(unsafe.Pointer(windowClass)), 0,
		0, 0, 0, 0, 0, 0, 0, 0)
	if hwnd == 0 {
		made <- err
		return
	}
	w.hwnd = hwnd
	// Asked before the programs whose files are on the drive are gone is too
	// early, and after them there is nobody left to write: a little later than
	// the default of 0x280.
	_, _, _ = setParameters.Call(0x200, 0)
	made <- nil
	var m message
	for {
		if r, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(r) <= 0 {
			return
		}
		_, _, _ = dispatch.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func proc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	theMu.Lock()
	w := the
	theMu.Unlock()
	if w != nil {
		switch msg {
		case wmReason:
			w.said <- w.reason(hwnd)
			return 0
		case wmQueryEndSession:
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.why != "" {
				return 0 // wait
			}
			return 1
		case wmEndSession:
			if wParam != 0 && w.ended != nil {
				w.ended()
			}
			return 0
		case wmClose:
			_, _, _ = destroyWindow.Call(hwnd)
			return 0
		case wmDestroy:
			_, _, _ = postQuit.Call(0)
			return 0
		}
	}
	r, _, _ := defWindowProc.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func (w *window) reason(hwnd uintptr) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, _, _ = blockDestroy.Call(hwnd)
	if w.why == "" {
		return nil
	}
	text, err := windows.UTF16PtrFromString(w.why)
	if err != nil {
		return err
	}
	if ok, _, err := blockCreate.Call(hwnd, uintptr(unsafe.Pointer(text))); ok == 0 {
		return err
	}
	return nil
}

func (w *window) set(why string) error {
	w.mu.Lock()
	w.why = why
	w.mu.Unlock()
	if ok, _, err := postMessage.Call(w.hwnd, wmReason, 0, 0); ok == 0 {
		return err
	}
	select {
	case err := <-w.said:
		return err
	case <-w.over:
		return errors.New("the window is gone")
	}
}

func (w *window) close() {
	if ok, _, _ := postMessage.Call(w.hwnd, wmClose, 0, 0); ok != 0 {
		<-w.over
	}
	theMu.Lock()
	the = nil
	theMu.Unlock()
}
