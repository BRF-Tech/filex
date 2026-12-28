package waitline

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// bench is a Line whose keys have room for `room` attempts each.
type bench struct {
	mu   sync.Mutex
	line Line[string]
	room int
	shut bool
}

func (b *bench) enter(ctx context.Context, known func() bool, keys ...string) (*Slot[string], Result) {
	return b.line.Enter(ctx, &b.mu, keys, func(held func(string) int) Decision {
		if b.shut {
			return Refuse
		}
		for _, k := range keys {
			if held(k) >= b.room {
				return Wait
			}
		}
		return Admit
	}, known)
}

func (b *bench) waiting() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.line.Waiting()
}

func (b *bench) untilWaiting(t *testing.T, n int) {
	t.Helper()
	require.Eventually(t, func() bool { return b.waiting() == n }, time.Minute, time.Millisecond)
}

func newBench(room int) *bench {
	b := &bench{room: room}
	b.line.MaxWait = 5 * time.Minute // no test waits this long
	return b
}

type entered struct {
	who  string
	slot *Slot[string]
	res  Result
}

func TestTheNextInLineIsTheFirstThatCame(t *testing.T) {
	b, ctx := newBench(1), context.Background()
	first, res := b.enter(ctx, nil, "a")
	require.Equal(t, Admitted, res)

	got := make(chan entered, 3)
	for i, who := range []string{"second", "third", "fourth"} {
		go func() {
			s, r := b.enter(ctx, nil, "a")
			got <- entered{who, s, r}
		}()
		b.untilWaiting(t, i+1)
	}
	// Somebody else's key is not held up by the line.
	other, res := b.enter(ctx, nil, "b")
	require.Equal(t, Admitted, res)
	other.Release()

	slot := first
	for _, who := range []string{"second", "third", "fourth"} {
		slot.Release()
		slot.Release() // the second time does nothing
		e := <-got
		require.Equal(t, who, e.who)
		require.Equal(t, Admitted, e.res)
		slot = e.slot
	}
	slot.Release()
	require.Zero(t, b.line.Open())
	require.Empty(t, b.line.held)
}

func TestARefusalReachesEverybodyWaiting(t *testing.T) {
	b, ctx := newBench(1), context.Background()
	first, _ := b.enter(ctx, nil, "a")
	got := make(chan entered, 5)
	for range 5 {
		go func() {
			s, r := b.enter(ctx, nil, "a")
			got <- entered{"", s, r}
		}()
	}
	b.untilWaiting(t, 5)
	b.mu.Lock()
	b.shut = true
	first.ReleaseLocked()
	b.mu.Unlock()
	for range 5 {
		e := <-got
		require.Equal(t, Refused, e.res)
		require.Nil(t, e.slot)
	}
}

func TestTheLineIsBounded(t *testing.T) {
	b, ctx := newBench(1), context.Background()
	b.line.PerKey, b.line.Total = 2, 3
	leave, gone := context.WithCancel(ctx)
	defer gone()
	for _, k := range []string{"a", "b", "c"} {
		_, res := b.enter(ctx, nil, k)
		require.Equal(t, Admitted, res)
	}
	var wg sync.WaitGroup
	stand := func(k string, n int) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, res := b.enter(leave, nil, k)
			require.Nil(t, s)
			require.Equal(t, Busy, res)
		}()
		b.untilWaiting(t, n)
	}
	stand("a", 1)
	stand("a", 2)
	_, res := b.enter(ctx, nil, "a")
	require.Equal(t, Busy, res, "the key's line is full")
	stand("b", 3)
	_, res = b.enter(ctx, nil, "c")
	require.Equal(t, Busy, res, "the whole line is full")
	require.Equal(t, 3, b.waiting(), "one turned away stands nowhere")

	// Callers that go away leave the line.
	gone()
	wg.Wait()
	require.Zero(t, b.waiting())
}

func TestAWaitEnds(t *testing.T) {
	b := newBench(1)
	b.line.MaxWait = time.Millisecond
	first, _ := b.enter(context.Background(), nil, "a")
	_, res := b.enter(context.Background(), nil, "a")
	require.Equal(t, Busy, res)
	require.Zero(t, b.waiting())
	first.Release()
	_, res = b.enter(context.Background(), nil, "a")
	require.Equal(t, Admitted, res)
}

func TestAKnownSecretDoesNotWait(t *testing.T) {
	b, ctx := newBench(1), context.Background()
	asked := 0
	yes := func() bool { asked++; return true }
	first, res := b.enter(ctx, yes, "a")
	require.Equal(t, Admitted, res)
	require.Zero(t, asked, "asked only of one that would have to wait")
	s, res := b.enter(ctx, yes, "a")
	require.Equal(t, Admitted, res)
	require.Equal(t, 1, asked)
	require.Equal(t, 1, b.line.Open(), "it holds no slot")
	s.Release()
	require.Equal(t, 1, b.line.Open())
	b.line.PerKey, b.line.Total = 1, 1
	first.Release()
	require.Zero(t, b.line.Open())
}

// A slot nobody ever gives back is not believed for ever.
func TestASlotThatNeverComesBackIsTakenBack(t *testing.T) {
	b, ctx := newBench(1), context.Background()
	lost, _ := b.enter(ctx, nil, "a")
	b.mu.Lock()
	lost.since = time.Now().Add(-maxHold - time.Second)
	b.mu.Unlock()
	s, res := b.enter(ctx, nil, "a")
	require.Equal(t, Admitted, res)
	lost.Release() // late: must not free the new one's
	require.Equal(t, 1, b.line.Open())
	s.Release()
	require.Zero(t, b.line.Open())
}
