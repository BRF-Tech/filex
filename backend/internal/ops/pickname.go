package ops

import (
	"context"
	"errors"
	"time"

	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// PickWait is how long PickName waits for a name somebody else has before it
// takes another one.
var PickWait = 10 * time.Second

// RowSync is what a DBSync adds to say whether the catalogue has a live row at
// a path (handlers.Manager does).
//
// ⚠⚠ The storage alone cannot say that a name is free: an upload whose bytes
// are still on their way to it has its row already
// (model.TransferStateStaged). Something moved or copied onto that name made
// the catalogue drop the upload's row, or was written over by the upload.
type RowSync interface {
	LiveRow(ctx context.Context, storageID int64, rel string) bool
}

// rowTaken is the catalogue's half of "is this name taken?" on a storage.
func (s *Service) rowTaken(ctx context.Context, storageID int64) Taken {
	rows, ok := s.dbsync.(RowSync)
	if !ok {
		return nil
	}
	return func(rel string) bool { return rows.LiveRow(ctx, storageID, rel) }
}

// leftTo reports whether dst, which an earlier run of a job had chosen and
// where nothing of it has arrived, has gone to somebody else since: the turn of
// a name does not outlive the process that held it.
func (s *Service) leftTo(ctx context.Context, drv storage.Driver, storageID int64, dst string) bool {
	taken := s.rowTaken(ctx, storageID)
	return taken != nil && taken(dst) && !storage.Exists(ctx, drv, dst)
}

// PickName holds the name that pick answers for something that is about to
// arrive there: pick is asked, the name is taken (writehook.Onto, with src, the
// item that moves there; "" for a copy or a new file), and pick is asked again
// under it. The caller puts the item there, lets the rows follow and then calls
// done.
//
// ⚠⚠ A free name is only free until somebody else finds it free too. Asked
// without the turn, a paste, a rename and an upload that arrived together all
// got the same name, and the last one's bytes were the only ones left.
//
// pick counts the names taken says are held: one that stays held for PickWait
// is passed over like one that is taken. When pick answers src itself, nothing
// moves and nothing is held.
func PickName(ctx context.Context, storageID int64, src string, pick func(taken Taken) (string, error)) (dst string, done func(), err error) {
	none := func() {}
	var held []string
	taken := func(rel string) bool {
		for _, h := range held {
			if h == normOpPath(rel) {
				return true
			}
		}
		return false
	}
	var from []string
	if src != "" {
		from = []string{src}
	}
	for {
		if dst, err = pick(taken); err != nil {
			return "", none, err
		}
		if src != "" && normOpPath(dst) == normOpPath(src) {
			return dst, none, nil
		}
		done, err = writehook.Onto(ctx, PickWait, storageID, dst, from...)
		if errors.Is(err, writehook.ErrBusy) && len(held) < 2 {
			// Twice at most: what is held may be the item itself.
			held = append(held, normOpPath(dst))
			continue
		}
		if err != nil {
			return "", none, err
		}
		again, err := pick(taken)
		if err != nil {
			done()
			return "", none, err
		}
		if again == dst {
			return dst, done, nil
		}
		done()
	}
}
