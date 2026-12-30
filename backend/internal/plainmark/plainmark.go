// Package plainmark knows which files of an end-to-end encrypted folder are
// not encrypted.
//
// A file written there over a file protocol by an earlier filex, put on the storage
// past filex or brought back from the trash lies there readable, looking like
// the others. The first bytes tell (plaindoor.BelongsInEncrypted): they are read
// once per content, in the background, and the answer is kept with the row
// (Store.SetNodeE2EHead). A listing only reads what is kept.
package plainmark

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
)

// Store is what the checker asks of the database.
type Store interface {
	e2e.NodeByPathLookup
	GetNode(ctx context.Context, id int64) (*model.Node, error)
	NodeE2EHeads(ctx context.Context, ids []int64) (map[int64]db.E2EHead, error)
	SetNodeE2EHead(ctx context.Context, id int64, h db.E2EHead) error
}

const (
	defaultCapacity = 8192
	readTimeout     = 30 * time.Second
	// retryAfter is how long a file that could not be read is left alone: a
	// storage that is down must not be asked for every file of a folder each
	// time somebody opens it.
	retryAfter = 5 * time.Minute
	maxFailed  = 10000
)

// Checker looks at files and remembers what it saw.
//
// ⚠⚠ Marks and OnWritten never wait: one runs inside a listing, the other
// inside a write. The queue is bounded and in memory. What does not fit is
// dropped, and the next listing that shows the file asks again.
type Checker struct {
	store   Store
	resolve func(storageID int64) (storage.Driver, error)
	jobs    chan job
	changed func(n *model.Node)

	mu      sync.Mutex
	queued  map[int64]bool
	failed  map[int64]time.Time
	dropped atomic.Int64
}

type job struct {
	n *model.Node
	// written: a write just ended. Nobody has asked yet whether the file is in
	// an encrypted folder, and what is kept for it counts for nothing.
	written bool
}

// New builds a checker with room for capacity waiting files (0: the default).
func New(store Store, resolve func(storageID int64) (storage.Driver, error), capacity int) *Checker {
	if capacity <= 0 {
		capacity = defaultCapacity
	}
	return &Checker{
		store: store, resolve: resolve, jobs: make(chan job, capacity),
		queued: map[int64]bool{}, failed: map[int64]time.Time{},
	}
}

// OnChange is called when a row's mark appears or goes. The server announces
// the folder from here, so an explorer showing it draws the mark.
func (c *Checker) OnChange(fn func(n *model.Node)) { c.changed = fn }

// Marks returns the ids of the nodes known to be unencrypted, and queues the
// ones nobody looked at. The caller hands it rows of encrypted folders only.
// Nil-safe.
func (c *Checker) Marks(ctx context.Context, nodes []*model.Node) map[int64]bool {
	if c == nil {
		return nil
	}
	ids := make([]int64, 0, len(nodes))
	for _, n := range nodes {
		if judged(n) {
			ids = append(ids, n.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	heads, err := c.store.NodeE2EHeads(ctx, ids)
	if err != nil {
		slog.Warn("unencrypted files: reading the marks", slog.String("err", err.Error()))
		return nil
	}
	plain := map[int64]bool{}
	for _, n := range nodes {
		if !judged(n) {
			continue
		}
		switch h, ok := heads[n.ID]; {
		case !ok || h.Fingerprint != n.ContentFingerprint():
			c.enqueue(n, false)
		case h.Plain:
			plain[n.ID] = true
		}
	}
	return plain
}

// OnWritten looks at a file as soon as it is written (writehook.ObserveWrites).
// Nil-safe.
func (c *Checker) OnWritten(_ context.Context, _ int64, n *model.Node, _ string, _ bool) {
	if c != nil && judged(n) && !syspath.Hidden(n.Path) {
		c.enqueue(n, true)
	}
}

// judged: a file whose first bytes are on the storage and say something. The
// key file and the file of a long name belong in an encrypted folder by name.
func judged(n *model.Node) bool {
	return n != nil && n.ID > 0 && n.Type == model.NodeTypeFile && n.DeletedAt == nil &&
		n.UnavailableReason == "" &&
		(n.TransferState == "" || n.TransferState == model.TransferStateStored) &&
		!syspath.Unlisted(n.Name) && !plaindoor.BelongsInEncrypted(n.Name, nil)
}

func (c *Checker) enqueue(n *model.Node, written bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if written {
		delete(c.failed, n.ID)
	} else if at, ok := c.failed[n.ID]; ok && time.Since(at) < retryAfter {
		return
	}
	// A write takes its turn beside a waiting look: that one may know only the
	// content before it.
	if c.queued[n.ID] && !written {
		return
	}
	cp := *n
	select {
	case c.jobs <- job{n: &cp, written: written}:
		c.queued[n.ID] = true
	default:
		c.dropped.Add(1)
	}
}

// Run looks at queued files with the given number of workers until ctx ends.
func (c *Checker) Run(ctx context.Context, workers int) {
	if c == nil {
		return
	}
	ctx = db.Together(ctx)
	var wg sync.WaitGroup
	for range max(workers, 1) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case j := <-c.jobs:
					c.look(ctx, j)
				}
			}
		}()
	}
	wg.Wait()
	if d := c.dropped.Load(); d > 0 {
		slog.Debug("unencrypted files: not looked at because the queue was full", slog.Int64("dropped", d))
	}
}

func (c *Checker) look(ctx context.Context, j job) {
	id := j.n.ID
	// Before the bytes are read, so a write that lands meanwhile is queued.
	c.mu.Lock()
	delete(c.queued, id)
	c.mu.Unlock()

	cur, err := c.store.GetNode(ctx, id)
	if err != nil || !judged(cur) {
		return
	}
	n := j.n
	if j.written || cur.Path != n.Path || cur.StorageID != n.StorageID {
		n = cur
	}
	if j.written {
		parent := leafname.Folder(n.Path)
		if _, enc := e2e.FindRoot(ctx, c.store, n.StorageID, parent); !enc {
			return
		}
	}
	fp := n.ContentFingerprint()
	heads, err := c.store.NodeE2EHeads(ctx, []int64{id})
	if err != nil {
		return
	}
	was, known := heads[id]
	known = known && was.Fingerprint == fp
	if known && !j.written {
		return
	}
	head, err := c.head(ctx, n)
	if err != nil {
		slog.Debug("unencrypted files: could not look", slog.Int64("node", id), slog.String("err", err.Error()))
		c.fail(id)
		return
	}
	plain := !plaindoor.BelongsInEncrypted(n.Name, head)
	if err := c.store.SetNodeE2EHead(ctx, id, db.E2EHead{Fingerprint: fp, Plain: plain}); err != nil {
		slog.Warn("unencrypted files: keeping a mark", slog.Int64("node", id), slog.String("err", err.Error()))
		c.fail(id)
		return
	}
	if (known && was.Plain) != plain && c.changed != nil {
		c.changed(n)
	}
}

func (c *Checker) fail(id int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.failed) >= maxFailed {
		clear(c.failed)
	}
	c.failed[id] = time.Now()
}

// head reads the first bytes of n, and no more where the storage can stop.
func (c *Checker) head(ctx context.Context, n *model.Node) ([]byte, error) {
	if n.Size == 0 {
		return nil, nil
	}
	drv, err := c.resolve(n.StorageID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	want := int64(len(e2e.MagicPrefix))
	var rc io.ReadCloser
	if rr, ok := drv.(storage.RangeReader); ok {
		rc, err = rr.ReadRange(ctx, n.Path, 0, want)
	} else {
		rc, err = drv.Read(ctx, n.Path)
	}
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, want))
}
