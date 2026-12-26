package ops

import (
	"context"
	"errors"
	"math"
	"sync"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// TransferQuota holds one transfer between two storages to the quota of the
// person it is done for: every file is asked for before its bytes go on, and
// one whose size the source does not know as they come (boundSource). The
// queue's job and the agent API's move share it; a nil one asks nothing.
//
// A move of the person's OWN file adds nothing: the bytes leave their usage
// when the source goes at the end. Those already landed are on their usage
// twice until then (credit), and a file of somebody else's is asked with them
// taken off again. A copy is asked for every byte.
type TransferQuota struct {
	// Check answers whether `add` more bytes fit on the destination. add is
	// below zero when the files of their own that landed outweigh this one:
	// that is still a question (quota.Service.CheckTransferOn).
	Check func(ctx context.Context, add int64) error
	// Own reports whether the transfer moves the person's own file at src.
	// nil for a copy.
	Own func(ctx context.Context, src string) bool

	mu sync.Mutex
	// reserved is the bytes of files being written now, which the quota does
	// not see yet; credit is the bytes of their own files a move has landed.
	reserved, credit int64
}

func (q *TransferQuota) own(ctx context.Context, src string) bool {
	return q.Own != nil && q.Own(ctx, src)
}

// hold asks for the size bytes the file at src is about to add, and returns
// what to call once the write ended and the usage has the file. The person's
// own is not asked for: landedOwn counts it when it lands.
func (q *TransferQuota) hold(ctx context.Context, src string, size int64) (release func(), err error) {
	if q == nil || size == 0 {
		return func() {}, nil
	}
	if size < 0 {
		return nil, errors.New("invalid transfer size")
	}
	if q.own(ctx, src) {
		return func() {}, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if size > math.MaxInt64-q.reserved {
		return nil, errors.New("invalid transfer size")
	}
	if err := q.Check(ctx, q.reserved+size-q.credit); err != nil {
		return nil, err
	}
	q.reserved += size
	return func() {
		q.mu.Lock()
		q.reserved -= size
		q.mu.Unlock()
	}, nil
}

// landedOwn counts a file that landed, by the size it landed with: when it is
// the person's own it is on their usage twice until its source goes at the end.
//
// ⚠ Called before the catalogue is told of the file (carryFile). The other way
// round, a file written beside it is asked with both copies on the usage and
// neither taken off, and is refused for bytes that are about to go.
func (q *TransferQuota) landedOwn(ctx context.Context, src string, size int64) {
	if q == nil || size <= 0 || !q.own(ctx, src) {
		return
	}
	q.mu.Lock()
	q.credit += size
	q.mu.Unlock()
}

// roomFor is boundSource's room for the file at src when its size is not
// known, and what gives the room back once the write ended: the quota is asked
// as the bytes come. Both do nothing for a file of a known size (hold).
func (q *TransferQuota) roomFor(ctx context.Context, src string, st storage.Object) (room func(int64) error, done func()) {
	if q == nil || st.Size != 0 {
		return nil, func() {}
	}
	var (
		mu   sync.Mutex
		held []func()
	)
	room = func(more int64) error {
		give, err := q.hold(ctx, src, more)
		if err != nil {
			return err
		}
		mu.Lock()
		held = append(held, give)
		mu.Unlock()
		return nil
	}
	return room, func() {
		mu.Lock()
		defer mu.Unlock()
		for _, give := range held {
			give()
		}
	}
}
