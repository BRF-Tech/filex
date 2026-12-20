package activity

import (
	"context"
	"sync"
)

// Read is one open file a protocol client reads (an SFTP or FTPS handle, a
// WebDAV GET, an NFS read run): the protocol calls Saw for every piece it
// hands over, in any order and from several goroutines, and Done once when
// the handle closes. Done writes one download row - when the client read the
// file from its first byte; a read that started further in (a resumed
// transfer, a seek into a video) is the rest of a download already recorded,
// or no download at all.
type Read struct {
	ctx       context.Context
	storageID int64
	rel       string
	size      int64

	want int64 // the bytes a complete read hands over: size, unless Expect said

	mu       sync.Mutex
	fromZero bool
	end      int64
	done     bool
}

// NewRead starts tracking a read of rel on storageID, a file of size bytes.
func NewRead(ctx context.Context, storageID int64, rel string, size int64) *Read {
	return &Read{ctx: context.WithoutCancel(ctx), storageID: storageID, rel: rel, size: size, want: size}
}

// Expect says the read is complete at n bytes from the first: a client that
// asked for the first part of a file only.
func (r *Read) Expect(n int64) *Read {
	if r != nil {
		r.want = n
	}
	return r
}

// Saw notes that n bytes at off were handed to the client. A read of an
// empty file sees nothing at 0, and is a download all the same.
func (r *Read) Saw(off int64, n int) {
	if r == nil || n < 0 || (n == 0 && (off != 0 || r.size != 0)) {
		return
	}
	r.mu.Lock()
	if off == 0 {
		r.fromZero = true
	}
	if e := off + int64(n); e > r.end {
		r.end = e
	}
	r.mu.Unlock()
}

// Done writes the download's row, once: "ok" when the client got to the last
// byte, "error" when it stopped short.
func (r *Read) Done() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.done || !r.fromZero {
		r.done = true
		r.mu.Unlock()
		return
	}
	r.done = true
	end := r.end
	r.mu.Unlock()
	e := Entry{
		StorageID: Int64(r.storageID),
		Action:    ActionDownload,
		Path:      r.rel,
		SizeAfter: Int64(r.size),
	}
	if end < r.want {
		e.Result = ResultError
		e.Detail = map[string]any{"bytes_sent": end}
	}
	Record(r.ctx, e)
}
