package ops

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A place goes to whoever waited longest among those whose lane is empty, and
// one that was given up is given on.
func TestImportLane(t *testing.T) {
	var l importLane
	ctx := context.Background()
	a := l.take(ctx, "a")
	require.NotNil(t, a)
	type given struct {
		name string
		turn *importTurn
	}
	got := make(chan given, 8)
	wait := func(ctx context.Context, lane, name string) {
		before := len(l.waitingNow())
		go func() {
			if turn := l.take(ctx, lane); turn != nil {
				got <- given{name, turn}
			}
		}()
		assert.Eventually(t, func() bool { return len(l.waitingNow()) > before }, time.Second, time.Millisecond)
	}
	gone, cancel := context.WithCancel(ctx)
	wait(gone, "a", "gave up")
	wait(ctx, "a", "a2")
	b := l.take(ctx, "b")
	require.NotNil(t, b, "the other lane does not wait behind a's")
	wait(ctx, "c", "c")
	cancel()
	assert.Eventually(t, func() bool { return len(l.waitingNow()) == 2 }, time.Second, time.Millisecond)
	l.leave(b)
	l.leave(b) // twice is once
	c := <-got
	assert.Equal(t, "c", c.name)
	l.leave(a)
	a2 := <-got
	assert.Equal(t, "a2", a2.name)
	l.leave(a2.turn)
	l.leave(c.turn)
	assert.Empty(t, l.placed)
	assert.Empty(t, l.running)

	// No lane: only the number of places counts.
	require.NotNil(t, l.take(ctx, ""))
	require.NotNil(t, l.take(ctx, ""))
	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	assert.Nil(t, l.take(short, ""))
}

// A turn that is over ends only for somebody who waits, and then for the one
// that is in their way: their own lane's, or the one that had it longest.
func TestImportLane_ATurnEndsWhenSomebodyWaits(t *testing.T) {
	old := ImportTurn
	ImportTurn = 150 * time.Millisecond
	t.Cleanup(func() { ImportTurn = old })
	var l importLane
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a := l.take(ctx, "a")
	time.Sleep(20 * time.Millisecond)
	b := l.take(ctx, "b")
	time.Sleep(200 * time.Millisecond)
	assert.True(t, l.has(a) && l.has(b), "nobody waits: nobody's turn ends")

	b2 := l.take(ctx, "b")
	require.NotNil(t, b2)
	assert.True(t, l.has(a), "another tenant's place is not what b's second one needs")
	assert.False(t, l.has(b))

	c := l.take(ctx, "c")
	require.NotNil(t, c)
	assert.False(t, l.has(a), "the one that had it longest")
	assert.True(t, l.has(b2))

	// Both places are new: the next one waits until a turn is over.
	at := time.Now()
	d := l.take(ctx, "d")
	require.NotNil(t, d)
	assert.Greater(t, time.Since(at), 50*time.Millisecond)
	assert.False(t, l.has(b2))
	assert.True(t, l.has(c))
	l.leave(b2) // it has none any more: nobody else's is freed
	assert.Len(t, l.placed, 2)
}

func (l *importLane) waitingNow() []*importTurn {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]*importTurn(nil), l.waiting...)
}
