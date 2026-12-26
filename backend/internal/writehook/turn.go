package writehook

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/keylock"
	"github.com/brf-tech/filex/backend/internal/nameturn"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

// ⚠⚠ One order everywhere: a file's write turn, the turn of the names
// (Names, Onto), the storage's row gate (internal/rowgate), nameturn.Rows. A
// caller that has a later one never asks for an earlier one.

// Who has a file, by storage and path. In memory: a second filex server on the
// same database is not held up by it.
//
// keeping is held from the version of a file's content to the moment the new
// content is in its place, on the storage or, for a staged upload, in the
// catalogue. landing is held while bytes are written over the file. A write
// that does both at once holds both, keeping first; a staged upload holds the
// first while it is accepted and the second while it is transferred, so that
// the next upload of a file is accepted while a large one is still landing.
var keeping, landing keylock.Map

// TurnWait is how long a write waits for the one before it on the same file.
// Some surfaces stream the client's body to the storage as it arrives, so a
// client that stalls would hold up every other writer of that file for as
// long as its connection lives.
var TurnWait = 2 * time.Minute

// ErrBusy is a write that waited TurnWait for its file.
var ErrBusy = errors.New("writehook: another write to this file is still running")

// Overwrite is the start of every write of a file's content: it waits for the
// file's turn and runs the pre-write guard (BeforeOverwrite) in it. The caller
// writes the bytes, records them, and then calls done.
//
// ⚠⚠ The turn is what makes "keep what is there, then replace it" one step. A
// second write that came between the two put its content under a version
// already taken, and the first write then replaced it: content that no version
// held and nobody could get back.
//
// still are the caller's conditions for writing at all ("only over the version
// I saw"), asked in the turn and before the guard: asked earlier, a write this
// one waited for could change the answer. The first error is Overwrite's.
//
// An error means that the file must not be written; done is then a no-op, so
// it can always be deferred. ⚠ Not for a caller that already holds the turn of
// the same file: it would wait for itself. And always before the storage's row
// gate (internal/rowgate), never inside it: a writer records its bytes under
// the gate while it holds the turn.
func Overwrite(ctx context.Context, storageID int64, rel string, still ...Still) (done func(), err error) {
	return guarded(ctx, storageID, rel, still, &keeping, &landing)
}

// Still is a condition of a write (Overwrite, Accept): nil while it holds.
type Still func(ctx context.Context) error

// Turn is Overwrite without the guard: for a surface that keeps no version of
// what it replaces (SFTP, FTPS, NFS), and for one that runs the guard itself.
func Turn(ctx context.Context, storageID int64, rel string) (done func(), err error) {
	return take(ctx, storageID, rel, &keeping, &landing)
}

// Accept is Overwrite for bytes that are taken on now and written later (a
// staged upload): call done once the catalogue says that the file is the new
// one. The transfer takes Land.
func Accept(ctx context.Context, storageID int64, rel string, still ...Still) (done func(), err error) {
	return guarded(ctx, storageID, rel, still, &keeping)
}

// Land is the turn of a write whose version was taken when it was accepted
// (Accept).
func Land(ctx context.Context, storageID int64, rel string) (done func(), err error) {
	return take(ctx, storageID, rel, &landing)
}

// NameWait is how long a change of names in somebody's request waits for its
// turn: they are looking at the answer. A job of the queue has TurnWait.
var NameWait = 30 * time.Second

// Names is the turn of a change of names (nameturn.Renames) for up to wait: no
// other rename, move, copy, delete or restore has any of rels until done. It
// ends in ErrBusy like a write's turn, and like one it is taken before the
// storage's row gate and never twice by one caller.
func Names(ctx context.Context, wait time.Duration, storageID int64, rels ...string) (done func(), err error) {
	within, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	done, err = nameturn.Renames.Take(within, storageID, rels...)
	if err != nil {
		if ctx.Err() != nil {
			return func() {}, fmt.Errorf("waiting for another change of this name: %w", ctx.Err())
		}
		return func() {}, ErrBusy
	}
	return sync.OnceFunc(done), nil
}

// Onto is Names for a change that puts something at dst, taken from the names
// in from: it has dst's write turn as well, so that a file being written there
// is not found free and then replaced, or found free and then written over.
// The caller asks whether dst is free once it has it.
func Onto(ctx context.Context, wait time.Duration, storageID int64, dst string, from ...string) (done func(), err error) {
	within, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	written, err := Turn(within, storageID, dst)
	if err != nil {
		if ctx.Err() == nil {
			err = ErrBusy
		}
		return func() {}, err
	}
	named, err := Names(within, wait, storageID, append([]string{dst}, from...)...)
	if err != nil {
		written()
		if ctx.Err() == nil {
			err = ErrBusy
		}
		return func() {}, err
	}
	return func() { named(); written() }, nil
}

func guarded(ctx context.Context, storageID int64, rel string, still []Still, locks ...*keylock.Map) (done func(), err error) {
	done, err = take(ctx, storageID, rel, locks...)
	if err != nil {
		return done, err
	}
	for _, ask := range still {
		if err := ask(ctx); err != nil {
			done()
			return func() {}, err
		}
	}
	if err := BeforeOverwrite(ctx, storageID, rel); err != nil {
		done()
		return func() {}, err
	}
	return done, nil
}

// take holds locks in the order given, within TurnWait for all of them.
func take(ctx context.Context, storageID int64, rel string, locks ...*keylock.Map) (done func(), err error) {
	wait, cancel := context.WithTimeout(ctx, TurnWait)
	defer cancel()
	key := strconv.FormatInt(storageID, 10) + ":" + pathkey.Hash(storageID, rel)
	var held []func()
	done = func() {
		for i := len(held) - 1; i >= 0; i-- {
			held[i]()
		}
	}
	for _, l := range locks {
		unlock, err := l.LockCtx(wait, key)
		if err != nil {
			done()
			if ctx.Err() != nil {
				return func() {}, fmt.Errorf("waiting for another write to this file: %w", ctx.Err())
			}
			return func() {}, ErrBusy
		}
		held = append(held, unlock)
	}
	return done, nil
}
