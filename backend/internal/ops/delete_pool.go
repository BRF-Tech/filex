package ops

// A delete job's items, several at a time.
//
// Every other job kind still runs its sources one after another, and jobs
// still run one at a time in the order they were queued: claimNext and the
// queue order are untouched. Only the items INSIDE one delete job overlap.
//
// Why deletes: putting a file in the trash on an object store is several round
// trips (the copy into `.filex-trash/`, the delete, the lookups around them),
// and almost all of that time is waiting on the network. One item at a time, a
// delete of tens of thousands of files ran for hours — and because the queue
// has a single worker, every job queued after it (a paste, the transfer of a
// staged upload) waited for all of it.
//
// Why it is safe:
//
//   - each item is its own trash.Put under a fresh trash key and its own row
//     update (DBSync), so two items never write the same key or the same row;
//   - an item nested inside another item of the SAME job would be exactly
//     that collision (the folder's trash move and the file's own), so nested
//     items are dropped before anything starts and counted with the item that
//     takes them along — which also keeps a trashed folder whole in the trash;
//   - the counters are shared, so they are atomic, and the progress row is
//     written under one lock at most about once a second instead of after
//     every item.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// DefaultDeleteWorkers is the pool size when nobody sets one
// (config: FILEX_OPS_DELETE_WORKERS).
const DefaultDeleteWorkers = 4

// SetDeleteWorkers sets how many items of one delete job are trashed at the
// same time. Below 1 means 1. Call before Run.
func (s *Service) SetDeleteWorkers(n int) {
	if n < 1 {
		n = 1
	}
	s.deleteWorkers = n
}

// errPutBackLater: an item of a cancelled delete is still in the trash, because
// its name stayed in use. The row is left `running` with its steps, and the run
// that takes it up puts the rest back; what is back already has nothing left in
// the trash.
//
// Each run waits only putBackWait for a name: it holds up the queue, and is not
// the last one.
var errPutBackLater = errors.New("ops: a cancelled delete is not all put back yet")

const putBackWait = 3 * time.Second

// runDeletes trashes a delete job's items with a bounded pool, updates
// op.Done and op.Failed, and returns the last error seen (the job's error
// message when anything failed).
//
// rest is what a stopping server left of the job, for the next start: the
// items it had not reached and the ones it cut off. An item that is done is
// not in it, so a file somebody puts at its old name meanwhile is not deleted.
func (s *Service) runDeletes(ctx context.Context, drv, dstDrv storage.Driver, op *Op, ch *cancelHandle) (rest []string, last error) {
	base := s.deletedBefore(ctx, op)
	top, nested := topMostSources(op.Sources)
	cancelled, err := s.itemStep(ctx, op, cancelKey)
	if err != nil {
		return nil, err // whether it was cancelled is not known: nothing more is deleted
	}
	if cancelled != "" {
		// The server was killed while a cancelled delete was being put back.
		ch.cancel()
		op.Done, op.Failed = base.Done, base.Failed
		var later error
		for _, src := range top {
			// The item goes back to its name: nobody else changes it, or
			// writes a file there, meanwhile. Not waited for on ctx, which
			// ended with the Cancel above.
			named, err := writehook.Onto(s.lifeCtx(), putBackWait, op.StorageID, src)
			if err != nil {
				slog.Warn("ops: an item of a cancelled delete could not be put back yet",
					slog.Int64("op", op.ID), slog.String("src", src), slog.String("err", err.Error()))
				later = errPutBackLater
				continue
			}
			func() {
				defer named()
				release, _ := s.holdFor(ctx, drv, op, src)
				defer release()
				s.putBackTrashed(ctx, drv, op, src)
			}()
		}
		return nil, later
	}
	workers := s.deleteWorkers
	if workers < 1 {
		workers = 1
	}
	if workers > len(top) {
		workers = len(top)
	}

	var done, failed atomic.Int64
	var errMu sync.Mutex
	var lastErr error
	ended := make([]bool, len(top))
	done.Store(int64(base.Done))
	failed.Store(int64(base.Failed))
	gate := &progressGate{every: time.Second, now: time.Now}
	report := func() {
		gate.maybe(func() {
			s.note(context.WithoutCancel(ctx), op, `done=?, failed=?`+progressed, done.Load(), failed.Load())
		})
	}

	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				// The item plus everything it takes along with it.
				weight := int64(1 + nested[i])
				err := s.runOne(ctx, drv, dstDrv, op, top[i])
				if err != nil && stopping(ctx, ch) {
					continue // cut off, not failed
				}
				ended[i] = true // this worker's alone until wg.Wait
				if err != nil {
					failed.Add(weight)
					errMu.Lock()
					lastErr = err
					errMu.Unlock()
					slog.Warn("ops: step failed",
						slog.Int64("op", op.ID),
						slog.String("kind", op.Kind),
						slog.String("src", top[i]),
						slog.String("err", err.Error()))
				} else {
					done.Add(weight)
				}
				report()
			}
		}()
	}
	for i := range top {
		if ctx.Err() != nil {
			break
		}
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	op.Done, op.Failed = int(done.Load()), int(failed.Load())
	if lastErr != nil && stopping(ctx, ch) {
		s.noteFailure(ctx, op, lastErr)
	}
	if !stopping(ctx, ch) {
		return nil, lastErr
	}
	over := map[string]bool{}
	for i, src := range top {
		if ended[i] {
			over[normOpPath(src)] = true
		}
	}
	for _, src := range op.Sources {
		p, out := normOpPath(src), false
		for q := p; q != "" && !out; q = parentOf(q) {
			out = over[q]
		}
		if !out && !(p == "" && over[p]) {
			rest = append(rest, src)
		}
	}
	return rest, lastErr
}

// deletedBefore is what the runs before this one counted, when the row holds
// only the items they left (returnStopped). A row with all its items - a new
// one, or one a killed process left - counts from nothing: an item that is
// gone already is done at once.
func (s *Service) deletedBefore(ctx context.Context, op *Op) stopBase {
	if len(op.Sources) >= op.Total {
		return stopBase{}
	}
	var b stopBase
	raw, err := s.itemStep(ctx, op, baseKey)
	if err != nil || json.Unmarshal([]byte(raw), &b) != nil || b.Done+b.Failed != op.Total-len(op.Sources) {
		return stopBase{Done: op.Total - len(op.Sources)}
	}
	return b
}

// topMostSources drops every source that lies inside another source of the
// same list (or repeats one), and says how many were dropped under each one
// kept. The kept sources keep their original spelling and order.
//
// Paths are compared normalised (normOpPath), so "/docs/", "docs" and
// "docs//a.txt" agree. A name that merely starts like a folder ("docs2",
// "docs.txt") is not inside it. The storage root is never treated as a folder
// that takes everything along: it cannot be trashed, and the other items must
// still be tried on their own.
func topMostSources(srcs []string) ([]string, []int) {
	norm := make([]string, len(srcs))
	for i, s := range srcs {
		norm[i] = normOpPath(s)
	}
	// Shallowest first, so a folder is settled before anything inside it.
	order := make([]int, len(srcs))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return strings.Count(norm[order[a]], "/") < strings.Count(norm[order[b]], "/")
	})

	owner := make([]int, len(srcs)) // -1: kept; otherwise the index it is inside
	kept := map[string]int{}
	for _, i := range order {
		owner[i] = -1
		if k, ok := kept[norm[i]]; ok { // the same source again
			owner[i] = k
			continue
		}
		for q := parentOf(norm[i]); q != ""; q = parentOf(q) {
			if k, ok := kept[q]; ok {
				owner[i] = k
				break
			}
		}
		if owner[i] == -1 {
			kept[norm[i]] = i
		}
	}

	var top []string
	var nested []int
	pos := map[int]int{}
	for i, s := range srcs {
		if owner[i] == -1 {
			pos[i] = len(top)
			top = append(top, s)
			nested = append(nested, 0)
		}
	}
	for i := range srcs {
		if owner[i] != -1 {
			nested[pos[owner[i]]]++
		}
	}
	return top, nested
}

// parentOf is "" for a top-level name, so the ancestor walk stops before the
// storage root.
func parentOf(p string) string {
	d := path.Dir(p)
	if d == "." || d == "/" {
		return ""
	}
	return d
}

// progressGate lets a progress write through at most once per `every`. The
// first call writes at once; the write itself runs under the gate's lock, so
// two workers can never land their counts out of order.
type progressGate struct {
	mu    sync.Mutex
	every time.Duration
	now   func() time.Time
	last  time.Time
}

func (g *progressGate) maybe(write func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	t := g.now()
	if !g.last.IsZero() && t.Sub(g.last) < g.every {
		return
	}
	g.last = t
	write()
}
