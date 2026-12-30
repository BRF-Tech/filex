package mountfs

import (
	"slices"
	"time"
)

// What became of the latest uploads, for a window that shows them. It is kept
// in memory and goes with the mount: what did not reach the server is on the
// disk (recover.go), and what did is in the server's own record of the file.

// TransferState is how an upload ended.
type TransferState string

const (
	TransferUploaded TransferState = "uploaded"
	// TransferConflict: somebody else had saved the file meanwhile, and this
	// version was uploaded beside theirs, as Path.
	TransferConflict TransferState = "conflict"
	// TransferFailed: it is on this computer (Left).
	TransferFailed TransferState = "failed"
)

// Transfer is an upload that is over.
type Transfer struct {
	Path  string        `json:"path"` // in the mount
	State TransferState `json:"state"`
	At    time.Time     `json:"at"`
	Size  int64         `json:"size"`
}

const transfersMax = 100

// transferred records one, unless the file is a step of a program's save.
func (f *FS) transferred(p string, state TransferState, size int64) {
	if passing(p) {
		return
	}
	f.overMu.Lock()
	defer f.overMu.Unlock()
	if len(f.transfers) >= transfersMax {
		f.transfers = slices.Delete(f.transfers, 0, len(f.transfers)-transfersMax+1)
	}
	f.ended++
	f.transfers = append(f.transfers, Transfer{Path: p, State: state, At: time.Now(), Size: size})
}

// Ended is how many uploads were over since the mount began. It only grows.
func (f *FS) Ended() int {
	f.overMu.Lock()
	defer f.overMu.Unlock()
	return f.ended
}

// Transfers are the latest uploads that are over, the newest first.
func (f *FS) Transfers() []Transfer {
	f.overMu.Lock()
	defer f.overMu.Unlock()
	out := append([]Transfer{}, f.transfers...)
	slices.Reverse(out)
	return out
}
