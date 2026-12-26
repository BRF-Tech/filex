// Package nameturn lets one change at a time have a name.
//
// ⚠⚠ The row gate (internal/rowgate) keeps scans out of a change, but any
// number of changes hold it at once, so it does not keep two of them apart.
// Two people saving one document from Word at the same moment (GitHub #203)
// met in both places this package is for:
//
//   - Renames: a rename asks whether its new name is free and then moves the
//     bytes. Two onto one name both found it free, and the second one's bytes
//     replaced the first one's without a word. On an object store, where a move
//     is a copy and a delete, that takes no luck. Every change of names has
//     this turn now, whichever door it comes in by (GitHub #203): renames,
//     moves, copies, deletes and restores, over writehook.Names and Onto.
//   - Rows: the delete that ends a save by replacement gives the document's row
//     its name back (protocolsync), while a rename takes the file away from
//     that very name. The row then stood on a name with nothing behind it, and
//     the name was refused as taken until a scan.
//
// The turns are per process, as the row gate is. Two filex processes over one
// database (a replica beside the main instance) do not see each other's, and
// two changes that reach different ones can still meet.
package nameturn

import (
	"context"
	"strconv"
	"strings"
	"sync"
)

// Renames is held by a change of names from asking whether the name is free
// until its rows have followed. ⚠ Taken through writehook.Names and Onto, which
// keep its place in the order: a file's write turn, then this, then the
// storage's row gate.
var Renames Turns

// Rows is held while a file's row is moved to a name or from it. It is taken
// inside Renames, never around it.
var Rows Turns

// Turns is one set of names in use.
type Turns struct {
	mu   sync.Mutex
	held map[string]chan struct{}
}

// Take waits until none of the names is held, then holds them all until
// release. Taken together, so two that want the same names cannot each hold
// one. Case does not tell names apart: on some disks it does not either.
func (t *Turns) Take(ctx context.Context, storageID int64, rels ...string) (release func(), err error) {
	keys := make([]string, len(rels))
	for i, rel := range rels {
		keys[i] = strconv.FormatInt(storageID, 10) + ":" + strings.ToLower(strings.Trim(rel, "/"))
	}
	for {
		busy, done := t.try(keys)
		if busy == nil {
			return func() {
				t.mu.Lock()
				for _, k := range keys {
					delete(t.held, k)
				}
				t.mu.Unlock()
				close(done)
			}, nil
		}
		select {
		case <-busy:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Wait is Take for a change that is past turning back: it waits however long
// it takes.
func (t *Turns) Wait(storageID int64, rels ...string) (release func()) {
	release, _ = t.Take(context.Background(), storageID, rels...)
	return release
}

// try holds the names if they are all free; otherwise busy is closed when one
// that is not comes free.
func (t *Turns) try(keys []string) (busy, done chan struct{}) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, k := range keys {
		if c := t.held[k]; c != nil {
			return c, nil
		}
	}
	if t.held == nil {
		t.held = map[string]chan struct{}{}
	}
	done = make(chan struct{})
	for _, k := range keys {
		t.held[k] = done
	}
	return nil, done
}
