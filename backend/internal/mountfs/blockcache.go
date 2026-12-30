package mountfs

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
)

// The read cache.
//
// ⚠ It is the difference between a usable mount and an unusable one. A program
// reading a video asks for tens of kilobytes at a time; without a cache that is
// one HTTPS request per read, and over a link with 40 ms of latency the file
// plays at a few hundred kilobytes a second. Blocks turn a sequential read into
// a handful of large requests and a seek into exactly one.
//
// ⚠⚠ It is keyed by (file, VERSION, block): a block belongs to the version of
// the file it was read from, and is only ever handed to an open file of that
// version (content.go). Somebody else's save therefore needs no invalidation
// here - the next open asks the server for the version, gets another key, and
// the old version's blocks are found by nobody and fall out with age. Before
// 0.73 the key was (file, block), and a block stayed until sixty-four others
// had pushed it out: a file changed on another computer kept its old bytes on
// this one for as long as the mount lived, and an edit made over them went
// back to the server (issue #195).
//
// A version is told by its size and date. Right after a save that is not
// proof yet (cliclient.FileVersion.Settled), and the blocks read then are keyed
// for that one open file and are gone when it closes.

type blockCache struct {
	mu     sync.Mutex
	max    int
	blocks map[string][]byte
	// order is the insertion order, for eviction. A slice rather than a proper
	// LRU because the access pattern is overwhelmingly sequential: the block
	// that has been in the cache longest is nearly always the right one to drop.
	order []string
	// loads are the blocks being fetched: the kernel reads ahead with several
	// requests at once, and they are for one block far more often than not.
	loads map[string]*load
}

type load struct {
	done chan struct{}
	data []byte
	err  error
}

func newBlockCache(max int) *blockCache {
	if max < 4 {
		max = 4
	}
	return &blockCache{max: max, blocks: map[string][]byte{}, loads: map[string]*load{}}
}

func blockKey(version string, idx int64) string {
	return version + "\x00#" + strconv.FormatInt(idx, 10)
}

// load returns a block of a version, from the cache or from fetch. Callers
// that ask for a block while it is being fetched share the one fetch.
func (c *blockCache) load(ctx context.Context, version string, idx int64, fetch func() ([]byte, error)) ([]byte, error) {
	k := blockKey(version, idx)
	for {
		c.mu.Lock()
		if b, ok := c.blocks[k]; ok {
			c.mu.Unlock()
			return b, nil
		}
		l, busy := c.loads[k]
		if !busy {
			l = &load{done: make(chan struct{})}
			c.loads[k] = l
		}
		c.mu.Unlock()
		if busy {
			select {
			case <-l.done:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			if errors.Is(l.err, context.Canceled) {
				continue // the other caller gave up, this one has not
			}
			return l.data, l.err
		}

		l.data, l.err = fetch()
		c.mu.Lock()
		delete(c.loads, k)
		if l.err == nil {
			c.put(k, l.data)
		}
		c.mu.Unlock()
		close(l.done)
		return l.data, l.err
	}
}

// put keeps a block, pushing the oldest out. The caller holds mu.
func (c *blockCache) put(k string, data []byte) {
	if _, exists := c.blocks[k]; exists {
		return
	}
	c.blocks[k] = data
	c.order = append(c.order, k)
	for len(c.order) > c.max {
		delete(c.blocks, c.order[0])
		c.order = c.order[1:]
	}
}

// drop forgets every block of one version: one that no later open can ask for.
func (c *blockCache) drop(version string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forget(func(k string) bool { return strings.HasPrefix(k, version+"\x00#") })
}

// dropIf forgets the blocks whose key is one of those.
func (c *blockCache) dropIf(which func(key string) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forget(which)
}

// forget is dropIf for a caller that holds mu.
func (c *blockCache) forget(which func(key string) bool) {
	kept := c.order[:0]
	for _, k := range c.order {
		if which(k) {
			delete(c.blocks, k)
			continue
		}
		kept = append(kept, k)
	}
	c.order = kept
}
