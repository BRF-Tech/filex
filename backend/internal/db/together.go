package db

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
	"time"
	"weak"
)

// One commit for writers that wait at the same moment.
//
// SQLite syncs its log to the disk at every commit, a few milliseconds each
// time, and one connection does all the writing. A job that changes thousands
// of files therefore spends its time on the disk: its own rows, the search
// queue's, the bell's, each with a sync of its own while the others wait in
// line for the connection. PostgreSQL and MySQL put such commits together by
// themselves.
//
// A caller marks its context (Together). Its writes then go into a transaction
// with those of every other marked caller waiting at that moment. ⚠ Nobody is
// answered earlier for it: a call returns once its own rows are committed,
// exactly as without the mark. Each call is a savepoint, so one that fails
// takes nothing of the others with it.
//
// Their statements are kept prepared too: SQLite spends more on reading most
// of them than on running them, and such a job runs the same few over and
// over.
//
// And they stand back: a person who opens a folder waits for the same
// connection, in the order of asking. Only a few reads of marked callers ask
// for it at a time (readsAtOnce), so there are never dozens in front of them.
//
// ⚠ A transaction's function (RunInTx) shares only if its context says it is
// OnlySQL. The caller that commits runs the others' functions, and returns to
// its own work after them: one that waited for a lock this caller holds would
// wait for ever, with the database's only connection.
//
// It changes nothing on the other engines.

type togetherKey struct{}

type onlySQLKey struct{}

// OnlySQL says of the function RunInTx (Store.WithTx) is about to be given that
// it runs a few statements and nothing else: no storage, and no lock that
// anybody holds while they write to the database. It may share a commit then.
func OnlySQL(ctx context.Context) context.Context {
	return context.WithValue(ctx, onlySQLKey{}, true)
}

func onlySQL(ctx context.Context) bool {
	on, _ := ctx.Value(onlySQLKey{}).(bool)
	return on
}

// Together marks ctx: writes through it may share a commit.
func Together(ctx context.Context) context.Context {
	return context.WithValue(ctx, togetherKey{}, true)
}

const (
	// togetherMost and togetherLongest close a shared transaction although
	// more are waiting: its first caller waits for the last.
	togetherMost    = 128
	togetherLongest = 25 * time.Millisecond
	// togetherPause is how long a commit waits for more once writers have been
	// coming together: about what a commit costs. The connection is free
	// meanwhile, for the reads the next writes depend on.
	togetherPause = 2 * time.Millisecond
	// readsAtOnce keeps the connection busy: one that reads, the next waiting.
	readsAtOnce = 3
)

// groups is pool -> *group, for the pools that share commits (ShareCommits).
var groups sync.Map // weak.Pointer[sql.DB] -> *group

// ShareCommits makes marked writes on pool share commits: for an engine that
// syncs at every commit and writes through one connection (SQLite).
func ShareCommits(pool *sql.DB) {
	key := weak.Make(pool)
	if _, had := groups.LoadOrStore(key, &group{reads: make(chan struct{}, readsAtOnce), prepared: map[string]*sql.Stmt{}, wanted: map[string]bool{}}); !had {
		runtime.AddCleanup(pool, func(k weak.Pointer[sql.DB]) { groups.Delete(k) }, key)
	}
	// A statement keeps its pool: one that was closed is let go of here.
	groups.Range(func(k, g any) bool {
		if p := k.(weak.Pointer[sql.DB]).Value(); p != nil && p.Stats().OpenConnections == 0 {
			g.(*group).forget()
		}
		return true
	})
}

func groupOf(ctx context.Context, pool *sql.DB) *group {
	if on, _ := ctx.Value(togetherKey{}).(bool); !on {
		return nil
	}
	g, ok := groups.Load(weak.Make(pool))
	if !ok {
		return nil
	}
	return g.(*group)
}

type group struct {
	reads chan struct{}

	mu      sync.Mutex
	waiting []*member
	leading bool // somebody has a transaction open, or is about to
	busy    bool // the last transaction was of several

	// prepared is what is kept prepared, wanted what a transaction asked for:
	// it has the only connection, so it cannot prepare anything itself.
	prepared map[string]*sql.Stmt
	wanted   map[string]bool
}

// preparedMost bounds the statements kept: a text built anew each time would
// fill it.
const preparedMost = 256

func (g *group) forget() {
	g.mu.Lock()
	defer g.mu.Unlock()
	clear(g.prepared)
}

// ready is query prepared, or nil.
func (g *group) ready(query string) *sql.Stmt {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.prepared[query]
}

func (g *group) want(query string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.prepared)+len(g.wanted) < preparedMost {
		g.wanted[query] = true
	}
}

// prepare keeps query prepared, or answers nil: it is run as it is then. ⚠ Not
// inside a transaction.
func (g *group) prepare(ctx context.Context, pool *sql.DB, query string) *sql.Stmt {
	g.mu.Lock()
	st, full := g.prepared[query], len(g.prepared) >= preparedMost
	g.mu.Unlock()
	if st != nil || full {
		return st
	}
	st, err := pool.PrepareContext(ctx, query)
	if err != nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if had := g.prepared[query]; had != nil {
		_ = st.Close()
		return had
	}
	g.prepared[query] = st
	return st
}

type member struct {
	ctx  context.Context
	fn   func(ctx context.Context) error
	lead chan struct{} // it is this one's turn to open the transaction
	done chan struct{}

	err      error
	panicked any
}

func (g *group) run(ctx context.Context, pool *sql.DB, fn func(ctx context.Context) error) error {
	m := &member{ctx: ctx, fn: fn, lead: make(chan struct{}), done: make(chan struct{})}
	g.mu.Lock()
	g.waiting = append(g.waiting, m)
	first := !g.leading
	g.leading = true
	g.mu.Unlock()

	if !first {
		select {
		case <-m.done:
		case <-m.lead:
			first = true
		case <-ctx.Done():
			if g.leave(m) {
				return ctx.Err()
			}
			// It is being written, or its turn has come: see it through.
			select {
			case <-m.done:
			case <-m.lead:
				first = true
			}
		}
	}
	if first {
		g.commit(pool)
	}
	if m.panicked != nil {
		panic(m.panicked)
	}
	return m.err
}

// leave takes m out of the line; false when it is not merely waiting any more.
func (g *group) leave(m *member) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	select {
	case <-m.lead:
		return false
	default:
	}
	for i, w := range g.waiting {
		if w == m {
			g.waiting = append(g.waiting[:i:i], g.waiting[i+1:]...)
			return true
		}
	}
	return false
}

func (g *group) next() *member {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.waiting) == 0 {
		return nil
	}
	m := g.waiting[0]
	g.waiting = g.waiting[1:]
	return m
}

// commit writes what waits, the caller's own first, and hands on.
func (g *group) commit(pool *sql.DB) {
	g.mu.Lock()
	pause := g.busy
	wanted := g.wanted
	g.wanted = map[string]bool{}
	g.mu.Unlock()
	for query := range wanted {
		g.prepare(context.Background(), pool, query)
	}
	if pause {
		time.Sleep(togetherPause)
	}
	// ⚠ Nobody's context: it is everybody's transaction. One that ended would
	// roll back what the others wrote.
	tx, failed := pool.BeginTx(context.Background(), nil)
	began := time.Now()
	var in []*member
	for len(in) == 0 || (len(in) < togetherMost && time.Since(began) < togetherLongest) {
		m := g.next()
		if m == nil {
			break
		}
		in = append(in, m)
		if failed == nil {
			failed = m.write(tx, pool, g)
		}
		if failed != nil {
			break
		}
	}
	if tx != nil {
		if failed != nil {
			_ = tx.Rollback()
		} else {
			failed = tx.Commit()
		}
	}
	if failed != nil && len(in) > 1 {
		slog.Warn("db: a commit shared by several writes failed", slog.Int("writes", len(in)), slog.String("err", failed.Error()))
	}
	for _, m := range in {
		if failed != nil && m.err == nil {
			m.err = failed
		}
		close(m.done)
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.busy = len(in) > 1
	if len(g.waiting) == 0 {
		g.leading = false
		return
	}
	close(g.waiting[0].lead)
}

// write runs m in tx. The error is one that ends the whole transaction; m's
// own is in m.err.
func (m *member) write(tx *sql.Tx, pool *sql.DB, g *group) (broken error) {
	if m.err = m.ctx.Err(); m.err != nil {
		return nil
	}
	all := context.Background()
	if _, err := tx.ExecContext(all, `SAVEPOINT one`); err != nil {
		return err
	}
	func() {
		defer func() {
			if p := recover(); p != nil {
				m.panicked, m.err = p, fmt.Errorf("db: panic in a write: %v", p)
			}
		}()
		// ⚠ Not cut short in the middle of a statement: SQLite answers an
		// interrupted write by rolling the whole transaction back.
		m.err = m.fn(context.WithValue(context.WithoutCancel(m.ctx), txKey{}, &txState{pool: pool, tx: tx, with: sharedTx{tx, g}}))
	}()
	if m.err != nil {
		if _, err := tx.ExecContext(all, `ROLLBACK TO one`); err != nil {
			return err
		}
	}
	_, broken = tx.ExecContext(all, `RELEASE one`)
	return broken
}

// together is the Querier of a marked context: writes join the shared
// transaction, reads go to the pool.
type together struct {
	pool *sql.DB
	g    *group
}

func (t together) ExecContext(ctx context.Context, query string, args ...any) (res sql.Result, err error) {
	err = t.g.run(ctx, t.pool, func(ctx context.Context) error {
		res, err = Conn(ctx, t.pool).ExecContext(ctx, query, args...)
		return err
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// read waits until few enough others are asking for the connection. A caller
// that ended is let through: the pool says so.
func (g *group) read(ctx context.Context) (done func()) {
	select {
	case g.reads <- struct{}{}:
		return func() { <-g.reads }
	case <-ctx.Done():
		return func() {}
	}
}

func (t together) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	defer t.g.read(ctx)()
	if st := t.g.prepare(ctx, t.pool, query); st != nil {
		return st.QueryContext(ctx, args...)
	}
	return t.pool.QueryContext(ctx, query, args...)
}

func (t together) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	defer t.g.read(ctx)()
	if st := t.g.prepare(ctx, t.pool, query); st != nil {
		return st.QueryRowContext(ctx, args...)
	}
	return t.pool.QueryRowContext(ctx, query, args...)
}

// sharedTx is the Querier inside a shared transaction. ⚠ Only what returns no
// rows is run prepared: a prepared statement has one cursor, and a query may
// be asked again while its rows are still being read.
type sharedTx struct {
	*sql.Tx
	g *group
}

func (t sharedTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if st := t.g.ready(query); st != nil {
		return t.Tx.StmtContext(ctx, st).ExecContext(ctx, args...)
	}
	t.g.want(query)
	return t.Tx.ExecContext(ctx, query, args...)
}
