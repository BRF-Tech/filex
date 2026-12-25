package nameturn

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestTurns(t *testing.T) {
	var turns Turns
	first := turns.Wait(1, "a.docx", "a.tmp")
	turns.Wait(2, "a.docx")()
	turns.Wait(1, "b.docx")()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := turns.Take(ctx, 1, "c.tmp", "/A.docx"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a name that is held: %v", err)
	}
	turns.Wait(1, "c.tmp")()
	first()

	// The same two names in either order, by many at once.
	var wg sync.WaitGroup
	in := 0
	for i := range 50 {
		names := []string{"a.docx", "a.tmp"}
		if i%2 == 1 {
			names[0], names[1] = names[1], names[0]
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer turns.Wait(1, names...)()
			in++
		}()
	}
	wg.Wait()
	if in != 50 || len(turns.held) != 0 {
		t.Fatalf("%d had their turn, %d names still held", in, len(turns.held))
	}
}
