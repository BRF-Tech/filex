package protocolsync

import (
	"context"
	"log/slog"
	"sync/atomic"
)

// MoveObserver hears of every file and folder filex itself moved or renamed,
// whichever door it came through: the bytes are at the new name, the
// catalogue's rows still at the old one. Paths are NormalizePath's form.
type MoveObserver func(ctx context.Context, fromStorage int64, from string, toStorage int64, to string)

var moveObserver atomic.Pointer[MoveObserver]

// ObserveMoves installs f in place of the one before (nil: none). One is all
// there is: the editing sessions, which are found by their file's path
// (handlers.CoEdit.FileMoved).
func ObserveMoves(f MoveObserver) {
	if f == nil {
		moveObserver.Store(nil)
		return
	}
	moveObserver.Store(&f)
}

func (s *Syncer) tellMoved(ctx context.Context, fromStorage int64, from string, toStorage int64, to string) {
	f := moveObserver.Load()
	if f == nil {
		return
	}
	defer func() {
		if rec := recover(); rec != nil {
			s.warn("telling a move: panic", slog.String("path", from), slog.Any("recover", rec))
		}
	}()
	(*f)(ctx, fromStorage, from, toStorage, to)
}
