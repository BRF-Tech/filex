package db_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/brf-tech/filex/backend/internal/db"
)

// Writes that share a commit (db.Together).

func togetherPools(t *testing.T) (pool, other *sql.DB) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "t.sqlite") + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	open := func() *sql.DB {
		p, err := sql.Open("sqlite", dsn)
		if err != nil {
			t.Fatal(err)
		}
		p.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = p.Close() })
		return p
	}
	pool, other = open(), open()
	if _, err := pool.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, who TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	db.ShareCommits(pool)
	return pool, other
}

func countOf(t *testing.T, p *sql.DB, who string) (n int) {
	t.Helper()
	if err := p.QueryRow(`SELECT COUNT(*) FROM t WHERE who = ?`, who).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTogether_AReturnedWriteIsCommitted(t *testing.T) {
	pool, other := togetherPools(t)
	ctx := db.Together(context.Background())
	var wg sync.WaitGroup
	for w := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 40 {
				who := fmt.Sprintf("%d-%d", w, i)
				var err error
				if i%2 == 0 {
					_, err = db.Conn(ctx, pool).ExecContext(ctx, `INSERT INTO t (who) VALUES (?)`, who)
				} else {
					err = db.RunInTx(db.OnlySQL(ctx), pool, func(ctx context.Context) error {
						_, err := db.Conn(ctx, pool).ExecContext(ctx, `INSERT INTO t (who) VALUES (?)`, who)
						return err
					})
				}
				if err != nil {
					t.Error(err)
				}
				// Another connection sees only what is committed.
				var n int
				if err := other.QueryRow(`SELECT COUNT(*) FROM t WHERE who = ?`, who).Scan(&n); err != nil || n != 1 {
					t.Errorf("%s returned but is not committed: %d %v", who, n, err)
				}
			}
		}()
	}
	wg.Wait()
	var n int
	if err := other.QueryRow(`SELECT COUNT(*) FROM t`).Scan(&n); err != nil || n != 640 {
		t.Fatalf("rows %d, %v", n, err)
	}
}

// held keeps the shared transaction open until enough others wait behind it,
// so that they are all in one commit.
func held(t *testing.T, pool *sql.DB, writes ...func(ctx context.Context) error) []error {
	t.Helper()
	ctx := db.OnlySQL(db.Together(context.Background()))
	in, out := make(chan struct{}), make(chan struct{})
	first := make(chan error, 1)
	go func() {
		first <- db.RunInTx(ctx, pool, func(context.Context) error {
			close(in)
			<-out
			return nil
		})
	}()
	<-in
	errs := make([]error, len(writes))
	var wg sync.WaitGroup
	for i, w := range writes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = db.RunInTx(ctx, pool, w)
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(out)
	wg.Wait()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	return errs
}

func TestTogether_AFailedWriteTakesOnlyItself(t *testing.T) {
	pool, other := togetherPools(t)
	no := errors.New("no")
	put := func(who string, err error) func(ctx context.Context) error {
		return func(ctx context.Context) error {
			if _, err := db.Conn(ctx, pool).ExecContext(ctx, `INSERT INTO t (who) VALUES (?)`, who); err != nil {
				return err
			}
			return err
		}
	}
	bad := func(ctx context.Context) error {
		_, err := db.Conn(ctx, pool).ExecContext(ctx, `INSERT INTO t (who) VALUES (NULL)`)
		return err
	}
	errs := held(t, pool, put("a", nil), put("b", no), bad, put("c", nil))
	if errs[0] != nil || errs[3] != nil {
		t.Fatalf("the good ones failed: %v", errs)
	}
	if !errors.Is(errs[1], no) || errs[2] == nil {
		t.Fatalf("the failed ones: %v", errs)
	}
	if a, b, c := countOf(t, other, "a"), countOf(t, other, "b"), countOf(t, other, "c"); a != 1 || b != 0 || c != 1 {
		t.Fatalf("a %d, b %d, c %d", a, b, c)
	}
}

func TestTogether_AnEndedCallerLeavesTheRestAlone(t *testing.T) {
	pool, other := togetherPools(t)
	mine, stop := context.WithCancel(db.Together(context.Background()))
	in, out := make(chan struct{}), make(chan struct{})
	go func() {
		_ = db.RunInTx(db.OnlySQL(db.Together(context.Background())), pool, func(context.Context) error { close(in); <-out; return nil })
	}()
	<-in
	gone, kept := make(chan error, 1), make(chan error, 1)
	write := func(ctx context.Context, who string, c chan error) {
		_, err := db.Conn(ctx, pool).ExecContext(ctx, `INSERT INTO t (who) VALUES (?)`, who)
		c <- err
	}
	go write(mine, "gone", gone)
	go write(db.Together(context.Background()), "kept", kept)
	time.Sleep(50 * time.Millisecond)
	stop()
	if err := <-gone; !errors.Is(err, context.Canceled) {
		t.Fatalf("the ended caller got %v", err)
	}
	close(out)
	if err := <-kept; err != nil {
		t.Fatal(err)
	}
	if g, k := countOf(t, other, "gone"), countOf(t, other, "kept"); g != 0 || k != 1 {
		t.Fatalf("gone %d, kept %d", g, k)
	}
}

func TestTogether_APanicIsItsOwnCallers(t *testing.T) {
	pool, other := togetherPools(t)
	var got any
	errs := held(t, pool,
		func(ctx context.Context) error {
			_, err := db.Conn(ctx, pool).ExecContext(ctx, `INSERT INTO t (who) VALUES ('ok')`)
			return err
		})
	func() {
		defer func() { got = recover() }()
		_ = db.RunInTx(db.OnlySQL(db.Together(context.Background())), pool, func(ctx context.Context) error {
			_, _ = db.Conn(ctx, pool).ExecContext(ctx, `INSERT INTO t (who) VALUES ('broken')`)
			panic("oops")
		})
	}()
	if errs[0] != nil || got != "oops" {
		t.Fatalf("%v, %v", errs, got)
	}
	if countOf(t, other, "ok") != 1 || countOf(t, other, "broken") != 0 {
		t.Fatal("the panic's write stayed, or the other's went")
	}
	// And the line goes on.
	if _, err := db.Conn(db.Together(context.Background()), pool).ExecContext(context.Background(), `INSERT INTO t (who) VALUES ('after')`); err != nil {
		t.Fatal(err)
	}
}

func TestTogether_AFailedCommitIsEverybodys(t *testing.T) {
	pool, other := togetherPools(t)
	if _, err := pool.Exec(`PRAGMA foreign_keys=1; CREATE TABLE c (t INTEGER REFERENCES t(id) DEFERRABLE INITIALLY DEFERRED)`); err != nil {
		t.Fatal(err)
	}
	errs := held(t, pool,
		func(ctx context.Context) error {
			_, err := db.Conn(ctx, pool).ExecContext(ctx, `INSERT INTO t (who) VALUES ('a')`)
			return err
		},
		func(ctx context.Context) error {
			_, err := db.Conn(ctx, pool).ExecContext(ctx, `INSERT INTO c (t) VALUES (999)`)
			return err
		})
	if errs[0] == nil || errs[1] == nil {
		t.Fatalf("told it is written: %v", errs)
	}
	// Nor does the next commit bring it.
	put(t, pool, "next")
	if a, n := countOf(t, other, "a"), countOf(t, other, "next"); a != 0 || n != 1 {
		t.Fatalf("a %d, next %d", a, n)
	}
}

// The same statement again and again, with a changed table in between, and
// rows of it open while it runs once more inside a transaction.
func TestTogether_KeptStatements(t *testing.T) {
	pool, _ := togetherPools(t)
	ctx := db.Together(context.Background())
	put := func(who string) {
		t.Helper()
		if _, err := db.Conn(ctx, pool).ExecContext(ctx, `INSERT INTO t (who) VALUES (?)`, who); err != nil {
			t.Fatal(err)
		}
	}
	names := func(ctx context.Context, each func(string)) {
		t.Helper()
		rows, err := db.Conn(ctx, pool).QueryContext(ctx, `SELECT who FROM t ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var who string
			if err := rows.Scan(&who); err != nil {
				t.Fatal(err)
			}
			each(who)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 5 {
		put(fmt.Sprint(i))
		n := 0
		names(ctx, func(string) { n++ })
		if n != i+1 {
			t.Fatalf("%d names after %d", n, i+1)
		}
		if i == 2 {
			if _, err := pool.Exec(`ALTER TABLE t ADD COLUMN more TEXT`); err != nil {
				t.Fatal(err)
			}
		}
	}
	err := db.RunInTx(db.OnlySQL(ctx), pool, func(ctx context.Context) error {
		pairs := 0
		names(ctx, func(string) { names(ctx, func(string) { pairs++ }) })
		if pairs != 25 {
			t.Errorf("%d pairs", pairs)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// A row left unread does not keep the statement.
	var who string
	for range 3 {
		if err := db.Conn(ctx, pool).QueryRowContext(ctx, `SELECT who FROM t ORDER BY id`).Scan(&who); err != nil || who != "0" {
			t.Fatal(who, err)
		}
	}
	put("last")
	// More texts than are kept.
	for i := range 400 {
		var n int
		if err := db.Conn(ctx, pool).QueryRowContext(ctx, fmt.Sprintf(`SELECT %d`, i)).Scan(&n); err != nil || n != i {
			t.Fatal(n, err)
		}
	}
}

// Dozens of marked readers do not stand in front of somebody else.
func TestTogether_ReadersStandBack(t *testing.T) {
	pool, _ := togetherPools(t)
	ctx, stop := context.WithCancel(db.Together(context.Background()))
	defer stop()
	conn, err := pool.Conn(ctx) // the one connection: everybody waits
	if err != nil {
		t.Fatal(err)
	}
	before := pool.Stats().WaitCount
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var n int
			if err := db.Conn(ctx, pool).QueryRowContext(ctx, `SELECT 1`).Scan(&n); err != nil {
				t.Error(err)
			}
		}()
	}
	time.Sleep(100 * time.Millisecond)
	if n := pool.Stats().WaitCount - before; n < 1 || n > 5 {
		t.Errorf("%d of 50 marked readers wait for the connection", n)
	}
	_ = conn.Close()
	wg.Wait()
}
