package mountfs

import (
	"context"
	"testing"
)

func (c *blockCache) has(version string, idx int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.blocks[blockKey(version, idx)]
	return ok
}

func TestBlockCache_KeepsTheNewestAndDropsAVersion(t *testing.T) {
	c := newBlockCache(4)
	fetch := func(b string) func() ([]byte, error) {
		return func() ([]byte, error) { return []byte(b), nil }
	}
	for i := range int64(5) {
		if _, err := c.load(bg, "v1", i, fetch("one")); err != nil {
			t.Fatal(err)
		}
	}
	if c.has("v1", 0) || !c.has("v1", 1) || !c.has("v1", 4) {
		t.Error("the oldest block goes first, and only it")
	}
	// The same block of another version is another block.
	if b, _ := c.load(bg, "v2", 4, fetch("two")); string(b) != "two" {
		t.Errorf("block 4 of v2 = %q", b)
	}
	c.drop("v1")
	if c.has("v1", 4) || !c.has("v2", 4) || len(c.order) != len(c.blocks) {
		t.Errorf("after the drop: %d blocks, %d in order", len(c.blocks), len(c.order))
	}
}

// A caller that gives up takes nobody else with it.
func TestBlockCache_AnotherReaderGoesOnWhenTheFirstGivesUp(t *testing.T) {
	c := newBlockCache(4)
	fetching, giveUp := make(chan struct{}), make(chan struct{})
	first := make(chan error, 1)
	go func() {
		_, err := c.load(bg, "v", 0, func() ([]byte, error) {
			close(fetching)
			<-giveUp
			return nil, context.Canceled
		})
		first <- err
	}()
	<-fetching
	second := make(chan string, 1)
	go func() {
		b, err := c.load(bg, "v", 0, func() ([]byte, error) { return []byte("block"), nil })
		if err != nil {
			second <- err.Error()
			return
		}
		second <- string(b)
	}()
	close(giveUp)
	if err := <-first; err != context.Canceled {
		t.Errorf("the first: %v", err)
	}
	if got := <-second; got != "block" {
		t.Errorf("the second: %s", got)
	}
}
