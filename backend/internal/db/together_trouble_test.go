package db_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
)

func putting(pool *sql.DB, who string) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		_, err := db.Conn(ctx, pool).ExecContext(ctx, `INSERT INTO t (who) VALUES (?)`, who)
		return err
	}
}

func put(t *testing.T, pool *sql.DB, who string) {
	t.Helper()
	if err := putting(pool, who)(db.Together(context.Background())); err != nil {
		t.Fatal(err)
	}
}

// within fails the test, with every goroutine's stack, when fn does not come
// back: a wait for ever is what these tests are about.
func within(t *testing.T, d time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(d):
		panic("it never came back")
	}
}

// A full disk rolls the whole transaction back by itself, in the middle of it.
// Those before it in the same commit are told too, and nothing of any stays.
func TestTogether_AFullDiskIsEverybodys(t *testing.T) {
	pool, other := togetherPools(t)
	var pages int
	if err := pool.QueryRow(`PRAGMA page_count`).Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(fmt.Sprintf(`PRAGMA max_page_count=%d`, pages+4)); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("x", 200_000)
	errs := held(t, pool, putting(pool, "a"), putting(pool, "b"), putting(pool, big), putting(pool, "c"))
	if errs[2] == nil {
		t.Fatal("the disk was not full")
	}
	for i, who := range []string{"a", "b", "", "c"} {
		if who == "" {
			continue
		}
		if n := countOf(t, other, who); (n == 1) != (errs[i] == nil) {
			t.Errorf("%s was told %v, and there are %d rows", who, errs[i], n)
		}
	}
	if countOf(t, other, big) != 0 {
		t.Error("the one that did not fit is there")
	}
	if _, err := pool.Exec(`PRAGMA max_page_count=100000`); err != nil {
		t.Fatal(err)
	}
	put(t, pool, "after")
	if countOf(t, other, "after") != 1 {
		t.Error("nothing is written after a full disk")
	}
}

// Another process has the file: nobody is told a write is there that is not.
func TestTogether_ABusyDatabaseIsNoSuccess(t *testing.T) {
	pool, other := togetherPools(t)
	if _, err := pool.Exec(`PRAGMA busy_timeout=20`); err != nil {
		t.Fatal(err)
	}
	theirs, err := other.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := theirs.ExecContext(context.Background(), `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	errs := held(t, pool, putting(pool, "a"), putting(pool, "b"), putting(pool, "c"))
	if _, err := theirs.ExecContext(context.Background(), `COMMIT`); err != nil {
		t.Fatal(err)
	}
	_ = theirs.Close()
	for i, who := range []string{"a", "b", "c"} {
		if errs[i] == nil || countOf(t, other, who) != 0 {
			t.Errorf("%s: %v, %d rows", who, errs[i], countOf(t, other, who))
		}
	}
	put(t, pool, "after")
	if countOf(t, other, "after") != 1 {
		t.Error("nothing is written after it")
	}
}

// A transaction that did not say it is OnlySQL is its caller's alone: nobody
// else runs it, and it ends when its caller does.
func TestTogether_AnotherTransactionIsItsCallersOwn(t *testing.T) {
	pool, other := togetherPools(t)
	ctx, stop := context.WithCancel(db.Together(context.Background()))
	err := db.RunInTx(ctx, pool, func(ctx context.Context) error {
		if err := putting(pool, "cut short")(ctx); err != nil {
			return err
		}
		stop()
		return putting(pool, "cut short")(ctx)
	})
	if !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	put(t, pool, "after")
	if c, a := countOf(t, other, "cut short"), countOf(t, other, "after"); c != 0 || a != 1 {
		t.Fatalf("cut short %d, after %d", c, a)
	}
}

// A panic in a transaction leaves the connection to the others.
func TestRunInTx_APanicLeavesTheConnection(t *testing.T) {
	pool, other := togetherPools(t)
	for _, ctx := range []context.Context{context.Background(), db.Together(context.Background()), db.OnlySQL(db.Together(context.Background()))} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("the panic was kept")
				}
			}()
			_ = db.RunInTx(ctx, pool, func(ctx context.Context) error {
				_ = putting(pool, "broken")(ctx)
				panic("oops")
			})
		}()
		within(t, 10*time.Second, func() { put(t, pool, "after") })
	}
	if b, a := countOf(t, other, "broken"), countOf(t, other, "after"); b != 0 || a != 3 {
		t.Fatalf("broken %d, after %d", b, a)
	}
}

// Everything at once: writes that succeed, that are refused, that fail after
// they wrote, that panic, whose caller leaves. Who is told "written" is there,
// in full; who is not told so is not, not even half.
func TestTogether_WhatIsToldIsWhatIsThere(t *testing.T) {
	pool, other := togetherPools(t)
	no := errors.New("no")
	type told struct {
		who string
		ok  bool
	}
	var mu sync.Mutex
	var all []told
	within(t, 2*time.Minute, func() {
		var wg sync.WaitGroup
		for w := range 32 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range 60 {
					who := fmt.Sprintf("%d-%d", w, i)
					ctx, stop := context.WithCancel(db.OnlySQL(db.Together(context.Background())))
					kind := rand.IntN(6)
					if kind == 4 {
						go func() { time.Sleep(time.Duration(rand.IntN(3000)) * time.Microsecond); stop() }()
					}
					var err error
					func() {
						defer func() {
							if p := recover(); p != nil {
								err = fmt.Errorf("panic: %v", p)
							}
						}()
						if kind == 0 {
							err = putting(pool, who)(ctx)
							if err == nil {
								err = putting(pool, who)(ctx)
							}
							return
						}
						err = db.RunInTx(ctx, pool, func(ctx context.Context) error {
							if err := putting(pool, who)(ctx); err != nil {
								return err
							}
							switch kind {
							case 1:
								return no
							case 2:
								_, err := db.Conn(ctx, pool).ExecContext(ctx, `INSERT INTO t (who) VALUES (NULL)`)
								return err
							case 3:
								panic("oops")
							}
							return putting(pool, who)(ctx)
						})
					}()
					stop()
					mu.Lock()
					all = append(all, told{who, err == nil})
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
	})
	yes := 0
	for _, a := range all {
		want := 0
		if a.ok {
			want, yes = 2, yes+1
		}
		if n := countOf(t, other, a.who); n != want {
			t.Errorf("%s: told ok=%v, %d of 2 rows", a.who, a.ok, n)
		}
	}
	t.Logf("%d of %d written", yes, len(all))
}

// How long somebody else's write waits while many marked ones go on, and behind
// one long transaction. A measurement: FILEX_TOGETHER_MEASURE=1.
func TestTogether_MeasureOthers(t *testing.T) {
	if os.Getenv("FILEX_TOGETHER_MEASURE") == "" {
		t.Skip("a measurement")
	}
	for _, marked := range []bool{false, true} {
		for _, long := range []time.Duration{0, 300 * time.Millisecond} {
			pool, _ := togetherPools(t)
			busy, stop := context.WithCancel(context.Background())
			if marked {
				busy = db.Together(busy)
			}
			var wg sync.WaitGroup
			n := make([]int, 64)
			for w := range n {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for busy.Err() == nil {
						if putting(pool, "x")(busy) == nil {
							n[w]++
						}
					}
				}()
			}
			if long > 0 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for busy.Err() == nil {
						_ = db.RunInTx(busy, pool, func(context.Context) error { time.Sleep(long); return nil })
					}
				}()
			}
			var took []time.Duration
			for began := time.Now(); time.Since(began) < 8*time.Second; {
				at := time.Now()
				if err := putting(pool, "me")(context.Background()); err != nil {
					t.Fatal(err)
				}
				took = append(took, time.Since(at))
				time.Sleep(5 * time.Millisecond)
			}
			stop()
			wg.Wait()
			slices.Sort(took)
			sum := 0
			for _, k := range n {
				sum += k
			}
			t.Logf("marked=%v long=%v: their writes/s %d; mine median %v p95 %v worst %v", marked, long, sum/8,
				took[len(took)/2], took[len(took)*95/100], took[len(took)-1])
		}
	}
}
