//go:build windows && (amd64 || arm64)

package cloudfiles

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// Bounded waits (#432). The Cloud Files calls that change a placeholder take
// an OVERLAPPED: with a handle opened for overlapped I/O they return
// ERROR_IO_PENDING at once, and this package waits for the completion with a
// limit, then cancels (CancelIoEx). The few that take none run on a
// goroutine the caller stops waiting for (bounded).
//
// ⚠ Measured in the lab (runs 2-5): a CfDehydratePlaceholder from a process
// other than the provider, on a root registered without auto-dehydration,
// never completed, not in 20 minutes; a synchronous call there hangs its
// caller with it.

// pendingOp is one overlapped call in flight.
type pendingOp struct {
	h  windows.Handle
	ov windows.Overlapped
	// keep is the call's closure: the Go memory it points Windows at (the
	// metadata, the identity) stays alive as long as the call may read it.
	keep any
}

// abandoned keeps the calls Windows would not let go of even after a cancel:
// the OVERLAPPED they write into on completion must outlive the call.
var abandoned struct {
	sync.Mutex
	ops []*pendingOp
}

func (o *pendingOp) close() {
	_ = windows.CloseHandle(o.ov.HEvent)
	_ = windows.CloseHandle(o.h)
}

// result is the call's outcome once its event is set; it frees the call.
func (o *pendingOp) result() error {
	defer o.close()
	var n uint32
	return windows.GetOverlappedResult(o.h, &o.ov, &n, false)
}

// wait waits for the call for up to limit; progress, when set, is asked
// every second and moves the limit on while it answers true.
func (o *pendingOp) wait(limit time.Duration, progress func() bool) error {
	deadline := time.Now().Add(limit)
	for {
		step := time.Until(deadline)
		if step <= 0 {
			break
		}
		if step > time.Second {
			step = time.Second
		}
		ev, err := windows.WaitForSingleObject(o.ov.HEvent, uint32(step/time.Millisecond)+1)
		if err != nil {
			break
		}
		if ev == windows.WAIT_OBJECT_0 {
			return o.result()
		}
		if progress != nil && progress() {
			deadline = time.Now().Add(limit)
		}
	}
	_ = windows.CancelIoEx(o.h, &o.ov)
	if ev, err := windows.WaitForSingleObject(o.ov.HEvent, 5000); err == nil && ev == windows.WAIT_OBJECT_0 {
		if err := o.result(); err == nil {
			return nil // it finished as the cancel arrived
		}
		return fmt.Errorf("%w (%s, cancelled)", ErrTimedOut, limit)
	}
	abandoned.Lock()
	abandoned.ops = append(abandoned.ops, o)
	abandoned.Unlock()
	return fmt.Errorf("%w (%s; Windows did not take the cancel)", ErrTimedOut, limit)
}

// withHandleAsync is withHandle for a call that takes an OVERLAPPED: f gets
// the handle (opened for overlapped I/O) and the OVERLAPPED to pass.
func withHandleAsync(path string, write bool, what string, limit time.Duration, progress func() bool, f func(windows.Handle, *windows.Overlapped) uintptr) (err error) {
	if err := loadAPI(); err != nil {
		return err
	}
	exposed(func() {
		h, oerr := openFlags(path, write, windows.FILE_FLAG_OVERLAPPED)
		if oerr != nil {
			err = oerr
			return
		}
		ev, eerr := windows.CreateEvent(nil, 1, 0, nil)
		if eerr != nil {
			_ = windows.CloseHandle(h)
			err = fmt.Errorf("cloudfiles: %s %s: event: %w", what, path, eerr)
			return
		}
		op := &pendingOp{h: h, ov: windows.Overlapped{HEvent: ev}, keep: f}
		herr := hresult(f(h, &op.ov))
		switch {
		case herr == nil:
			op.close()
			return
		case !errors.Is(herr, windows.ERROR_IO_PENDING):
			op.close()
			err = fmt.Errorf("cloudfiles: %s %s: %w", what, path, herr)
			return
		}
		if werr := op.wait(limit, progress); werr != nil {
			err = fmt.Errorf("cloudfiles: %s %s: %w", what, path, werr)
		}
	})
	return err
}

// bounded runs f, a call that takes no OVERLAPPED, and stops waiting for it
// after limit. The goroutine stays with the call until Windows returns.
func bounded(limit time.Duration, what string, f func() error) error {
	done := make(chan error, 1)
	go func() { done <- f() }()
	t := time.NewTimer(limit)
	defer t.Stop()
	select {
	case err := <-done:
		return err
	case <-t.C:
		return fmt.Errorf("cloudfiles: %s: %w (%s)", what, ErrTimedOut, limit)
	}
}
