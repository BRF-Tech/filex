package loginguard_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/loginguard"
	"github.com/brf-tech/filex/backend/internal/model"
)

// Attempts that arrive together are held to the same limit as one after
// another. Nothing here depends on how fast anything runs: each comparison
// lasts until the test ends it.

func newTryGuard(t *testing.T) (*loginguard.Guard, *clock) {
	t.Helper()
	g, _, c := newGuard(t)
	g.MaxWait = 5 * time.Minute // no test waits this long
	return g, c
}

func until(t *testing.T, g *loginguard.Guard, judged, waiting int) {
	t.Helper()
	require.Eventually(t, func() bool {
		j, w := g.InProgress()
		return j == judged && w == waiting
	}, time.Minute, time.Millisecond, "want %d compared and %d waiting", judged, waiting)
}

func idle(t *testing.T, g *loginguard.Guard) {
	t.Helper()
	j, w := g.InProgress()
	require.Zero(t, j, "a place was not given back")
	require.Zero(t, w)
}

// together sends n attempts at once. Each one let in is compared until finish
// is closed, and then answered by answer.
func together(g *loginguard.Guard, n int, who func(i int) loginguard.Attempt, finish <-chan struct{},
	answer func(*loginguard.Try)) (compared *atomic.Int32, verdicts <-chan loginguard.Verdict) {
	compared = &atomic.Int32{}
	out := make(chan loginguard.Verdict, n)
	for i := range n {
		go func() {
			try, v := g.Begin(context.Background(), who(i), nil)
			if !v.Blocked {
				compared.Add(1)
				<-finish
				answer(try)
			}
			out <- v
		}()
	}
	return compared, out
}

func wrong(t *loginguard.Try) { t.Failed(context.Background(), loginguard.ReasonCredentials) }

func TestWrongPasswordsSentTogetherAreHeldToTheAccountLimit(t *testing.T) {
	g, _ := newTryGuard(t)
	finish := make(chan struct{})
	compared, verdicts := together(g, 60, func(i int) loginguard.Attempt {
		return web("ada@example.com", fmt.Sprintf("203.0.113.%d", i))
	}, finish, wrong)
	until(t, g, 5, 55)
	close(finish)
	refused := 0
	for range 60 {
		if v := <-verdicts; v.Blocked {
			refused++
			require.False(t, v.Busy, "the lock is what refuses them")
			require.Equal(t, model.LoginThrottleAccount, v.Scope)
		}
	}
	require.EqualValues(t, 5, compared.Load())
	require.Equal(t, 55, refused)
	require.True(t, g.Check(context.Background(), web("ada@example.com", "198.51.100.1")).Blocked)
	idle(t, g)
}

func TestWrongPasswordsSentTogetherAreHeldToTheAddressLimit(t *testing.T) {
	g, _ := newTryGuard(t)
	finish := make(chan struct{})
	compared, verdicts := together(g, 60, func(i int) loginguard.Attempt {
		return web(fmt.Sprintf("user%d@example.com", i), "203.0.113.1")
	}, finish, wrong)
	until(t, g, 10, 50)
	close(finish)
	for range 60 {
		if v := <-verdicts; v.Blocked {
			require.Equal(t, model.LoginThrottleIP, v.Scope)
		}
	}
	require.EqualValues(t, 10, compared.Load())
	idle(t, g)
}

// What was counted before leaves room for the rest only.
func TestCountedAttemptsLeaveRoomForTheRest(t *testing.T) {
	g, _ := newTryGuard(t)
	a := web("ada@example.com", "203.0.113.1")
	for range 3 {
		fail(g, a)
	}
	finish := make(chan struct{})
	compared, verdicts := together(g, 20, func(int) loginguard.Attempt { return a }, finish, wrong)
	until(t, g, 2, 18)
	close(finish)
	for range 20 {
		<-verdicts
	}
	require.EqualValues(t, 2, compared.Load())
}

// An office behind one address: more people than the address limit, all right.
func TestRightPasswordsSentTogetherAllGetIn(t *testing.T) {
	g, _ := newTryGuard(t)
	finish := make(chan struct{})
	compared, verdicts := together(g, 30, func(i int) loginguard.Attempt {
		return web(fmt.Sprintf("user%d@example.com", i), "203.0.113.1")
	}, finish, func(try *loginguard.Try) {
		if v := try.Succeeded(context.Background()); v.Blocked {
			panic("a right password was refused")
		}
	})
	until(t, g, 10, 20)
	close(finish)
	for range 30 {
		require.False(t, (<-verdicts).Blocked)
	}
	require.EqualValues(t, 30, compared.Load())
	idle(t, g)
}

func TestEveryWayOutGivesThePlaceBack(t *testing.T) {
	g, _ := newTryGuard(t)
	set := func(name string, out func(*loginguard.Try)) {
		t.Run(name, func(t *testing.T) {
			// More than the limit, one after another: a place kept would stop them.
			for i := range 12 {
				func() {
					defer func() { _ = recover() }()
					try, v := g.Begin(context.Background(), web(name, fmt.Sprintf("203.0.113.%d", i)), nil)
					require.False(t, v.Blocked)
					defer try.Release()
					out(try)
				}()
				idle(t, g)
			}
		})
	}
	set("released", func(*loginguard.Try) {})
	set("released twice", func(try *loginguard.Try) { try.Release() })
	set("right", func(try *loginguard.Try) { try.Succeeded(context.Background()) })
	set("panic", func(*loginguard.Try) { panic("driver") })
	set("wrong, then right", func(try *loginguard.Try) {
		wrong(try)
		g.Succeeded(context.Background(), web("wrong, then right", "203.0.113.200"))
	})

	var none *loginguard.Try
	none.Release()
	require.False(t, none.Locked(context.Background()).Blocked)
}

func TestACallerThatLeavesStopsWaiting(t *testing.T) {
	g, _ := newTryGuard(t)
	a := web("ada@example.com", "203.0.113.1")
	var held []*loginguard.Try
	for range 5 {
		try, v := g.Begin(context.Background(), a, nil)
		require.False(t, v.Blocked)
		held = append(held, try)
	}
	ctx, leave := context.WithCancel(context.Background())
	got := make(chan loginguard.Verdict, 1)
	go func() {
		_, v := g.Begin(ctx, a, nil)
		got <- v
	}()
	until(t, g, 5, 1)
	leave()
	v := <-got
	require.True(t, v.Blocked)
	require.True(t, v.Busy)
	for _, try := range held {
		try.Release()
	}
	idle(t, g)
	require.Empty(t, g.List(context.Background(), "", nil, 0), "nobody was counted")
}

func TestATurnThatDoesNotComeSaysToTryAgain(t *testing.T) {
	g, _ := newTryGuard(t)
	g.MaxWait = time.Millisecond
	a := web("ada@example.com", "203.0.113.1")
	for range 5 {
		_, v := g.Begin(context.Background(), a, nil)
		require.False(t, v.Blocked)
	}
	try, v := g.Begin(context.Background(), a, nil)
	require.Nil(t, try)
	require.True(t, v.Blocked)
	require.True(t, v.Busy)
	require.Equal(t, 3*time.Second, v.RetryAfter)
	require.Equal(t, "Too many sign-ins at this moment. Try again in a few seconds.", v.Message("en"))
	require.Empty(t, g.List(context.Background(), "", nil, 0), "it is not counted")
}

// A lock that falls while a password is compared refuses the right one too,
// and the right one does not lift it.
func TestALockThatFallsMeanwhileRefusesTheRightPassword(t *testing.T) {
	g, _ := newTryGuard(t)
	a := web("ada@example.com", "203.0.113.1")
	try, v := g.Begin(context.Background(), a, nil)
	require.False(t, v.Blocked)
	require.False(t, try.Locked(context.Background()).Blocked)
	for i := range 5 {
		fail(g, web("ada@example.com", fmt.Sprintf("198.51.100.%d", i)))
	}
	require.True(t, try.Locked(context.Background()).Blocked)
	v = try.Succeeded(context.Background())
	require.True(t, v.Blocked)
	require.Equal(t, model.LoginThrottleAccount, v.Scope)
	require.True(t, g.Check(context.Background(), a).Blocked, "the lock stands")
	idle(t, g)
}

func TestNobodyWaitsWhereNothingIsCounted(t *testing.T) {
	ctx := context.Background()
	many := func(t *testing.T, g *loginguard.Guard, a loginguard.Attempt, n int) {
		for range n {
			try, v := g.Begin(ctx, a, nil)
			require.False(t, v.Blocked)
			require.NotNil(t, try)
		}
		idle(t, g)
	}
	t.Run("an allow-listed address", func(t *testing.T) {
		g, store, _ := newGuard(t)
		set(t, store, g, map[string]string{loginguard.KeyIPAllowlist: "192.0.2.5"})
		many(t, g, web("ada@example.com", "192.0.2.5"), 50)
	})
	t.Run("the guard switched off", func(t *testing.T) {
		g, store, _ := newGuard(t)
		set(t, store, g, map[string]string{loginguard.KeyEnabled: "false"})
		many(t, g, web("ada@example.com", "203.0.113.1"), 50)
	})
	t.Run("the demo's account, held to its address alone", func(t *testing.T) {
		g, _ := newTryGuard(t)
		g.ExemptAccounts(func(context.Context) ([]string, error) { return []string{"demo@demo.com"}, nil })
		for i := range 30 {
			_, v := g.Begin(ctx, web("demo@demo.com", fmt.Sprintf("203.0.113.%d", i)), nil)
			require.False(t, v.Blocked)
		}
	})
}

// A limit lowered under what is counted already does not shut anybody out.
func TestALoweredLimitStillLetsOneInAtATime(t *testing.T) {
	g, store, _ := newGuard(t)
	a := web("ada@example.com", "203.0.113.1")
	for range 4 {
		fail(g, a)
	}
	set(t, store, g, map[string]string{loginguard.KeyAccountMax: "2"})
	try, v := g.Begin(context.Background(), a, nil)
	require.False(t, v.Blocked)
	require.True(t, try.Failed(context.Background(), loginguard.ReasonCredentials).Locked)
}
