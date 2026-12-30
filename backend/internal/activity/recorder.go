package activity

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/metrics"
)

// The queue between Record and the writer. Sized for a burst (a sync client
// pushing a few thousand small files) without holding much memory: an Entry
// is a few hundred bytes.
const (
	queueSize  = 8192
	batchMax   = 100
	flushEvery = 500 * time.Millisecond
)

var current atomic.Pointer[Recorder]

// Recorder writes the log: one goroutine takes rows off a bounded queue and
// inserts them in batches. Record never waits for it.
type Recorder struct {
	db      *sql.DB
	dialect string

	ch      chan Entry
	flushCh chan chan struct{}
	stop    chan struct{}
	done    chan struct{}
	once    sync.Once
	running atomic.Bool

	dropped atomic.Int64
	written atomic.Int64
}

// Start builds the recorder for the application's database (dialect is the
// configured driver: sqlite, postgres or mysql), starts its writer and makes
// it the one Record writes to. Close it on shutdown: the rows still queued
// are written then.
func Start(sqlDB *sql.DB, dialect string) *Recorder {
	r := New(sqlDB, dialect)
	r.run()
	current.Store(r)
	return r
}

// New is a recorder that is not running and not the default - for the
// readers (List, Each) and for tests that start it themselves.
func New(sqlDB *sql.DB, dialect string) *Recorder {
	if dialect == "" {
		dialect = "sqlite"
	}
	return &Recorder{
		db:      sqlDB,
		dialect: dialect,
		ch:      make(chan Entry, queueSize),
		flushCh: make(chan chan struct{}),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
}

// SetDefault makes r the recorder Record writes to and starts it if it is not
// running; the returned func puts back the one before. For tests.
func SetDefault(r *Recorder) (restore func()) {
	prev := current.Load()
	if r != nil {
		r.run()
	}
	current.Store(r)
	return func() { current.Store(prev) }
}

// Default is the recorder Record writes to, or nil.
func Default() *Recorder { return current.Load() }

func (r *Recorder) run() {
	r.once.Do(func() {
		r.running.Store(true)
		go r.loop()
	})
}

// Close writes what is queued and stops the writer. Safe to call twice.
func (r *Recorder) Close() {
	if r == nil || !r.running.Load() {
		return
	}
	select {
	case <-r.stop:
	default:
		close(r.stop)
	}
	select {
	case <-r.done:
	case <-time.After(10 * time.Second):
		slog.Warn("activity: close timed out with rows queued", slog.Int("queued", len(r.ch)))
	}
	if current.Load() == r {
		current.CompareAndSwap(r, nil)
	}
}

// Flush returns once every row queued before the call is written. For tests
// and for the CSV export's "up to now".
func (r *Recorder) Flush() {
	if r == nil {
		return
	}
	ack := make(chan struct{})
	select {
	case r.flushCh <- ack:
		select {
		case <-ack:
		case <-time.After(10 * time.Second):
		}
	case <-r.done:
	case <-time.After(10 * time.Second):
	}
}

// Stats is what the writer has done since the process started.
type Stats struct {
	Written int64 `json:"written"`
	Dropped int64 `json:"dropped"`
	Queued  int   `json:"queued"`
}

// Stats is the recorder's counters; zero for nil.
func (r *Recorder) Stats() Stats {
	if r == nil {
		return Stats{}
	}
	return Stats{Written: r.written.Load(), Dropped: r.dropped.Load(), Queued: len(r.ch)}
}

func (r *Recorder) enqueue(e Entry) {
	select {
	case r.ch <- e:
		metrics.FileActivityQueued.Inc()
	default:
		r.dropped.Add(1)
		metrics.FileActivityDropped.WithLabelValues("queue_full").Inc()
	}
}

func (r *Recorder) loop() {
	defer close(r.done)
	t := time.NewTicker(flushEvery)
	defer t.Stop()
	batch := make([]Entry, 0, batchMax)
	write := func() {
		if len(batch) == 0 {
			return
		}
		r.write(batch)
		batch = batch[:0]
	}
	drain := func() {
		for {
			select {
			case e := <-r.ch:
				batch = append(batch, e)
				if len(batch) >= batchMax {
					write()
				}
			default:
				write()
				return
			}
		}
	}
	for {
		select {
		case e := <-r.ch:
			batch = append(batch, e)
			if len(batch) >= batchMax {
				write()
			}
		case <-t.C:
			write()
		case ack := <-r.flushCh:
			drain()
			close(ack)
		case <-r.stop:
			drain()
			return
		}
	}
}

// write inserts one batch in one statement. A batch that fails is retried
// row by row once, so one bad row (a path the column cannot hold) does not
// take the rows beside it along; what still fails is counted as dropped.
func (r *Recorder) write(batch []Entry) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := r.insert(ctx, batch); err != nil {
		for _, e := range batch {
			if err1 := r.insert(ctx, []Entry{e}); err1 != nil {
				r.dropped.Add(1)
				metrics.FileActivityDropped.WithLabelValues("write_failed").Inc()
				slog.Warn("activity: row not written", slog.String("action", e.Action), slog.String("err", err1.Error()))
				continue
			}
			r.written.Add(1)
			metrics.FileActivityWritten.Inc()
		}
	} else {
		r.written.Add(int64(len(batch)))
		metrics.FileActivityWritten.Add(float64(len(batch)))
	}
	metrics.FileActivityBatchSeconds.Observe(time.Since(start).Seconds())
}

const insertCols = `INSERT INTO file_activity (at, tenant_id, storage_id, user_id, user_label, credential, ip, protocol, client, action, path, dest_path, size_before, size_after, version, result, detail) VALUES `

func (r *Recorder) insert(ctx context.Context, batch []Entry) error {
	// The tenant, when the row does not carry one, is the acting account's
	// (or a public link maker's) at the moment of writing; the account's
	// address, when the row was written without it (a queued operation's
	// worker knows only the id), is read the same way.
	row := `(?, COALESCE(?, (SELECT provider_id FROM users WHERE id = ?)), ?, ?, COALESCE(NULLIF(?, ''), (SELECT email FROM users WHERE id = ?), ''), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	if r.dialect == "postgres" {
		row = `(?, COALESCE(?::bigint, (SELECT provider_id FROM users WHERE id = ?::bigint)), ?, ?, COALESCE(NULLIF(?::text, ''), (SELECT email FROM users WHERE id = ?::bigint), ''), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	}
	var b strings.Builder
	b.WriteString(insertCols)
	args := make([]any, 0, len(batch)*19)
	for i, e := range batch {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(row)
		var tenantUser any
		switch {
		case e.UserID != nil:
			tenantUser = *e.UserID
		case e.TenantOf > 0:
			tenantUser = e.TenantOf
		}
		var detail any
		if len(e.Detail) > 0 {
			if j, err := json.Marshal(e.Detail); err == nil {
				detail = string(j)
			}
		}
		args = append(args,
			e.At.UnixMilli(), nullInt(e.TenantID), tenantUser, nullInt(e.StorageID), nullInt(e.UserID),
			clip(e.User, 320), nullInt(e.UserID), clip(e.Credential, 255), clip(e.IP, 64), clip(e.Protocol, 16), clip(e.Client, 16), clip(e.Action, 32),
			e.Path, nullStr(e.DestPath), nullInt(e.SizeBefore), nullInt(e.SizeAfter), nullStr(clip(e.Version, 64)),
			clip(e.Result, 16), detail,
		)
	}
	q := b.String()
	if r.dialect == "postgres" {
		q = db.DollarPlaceholders(q)
	}
	_, err := r.db.ExecContext(ctx, q, args...)
	return err
}

func nullInt(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// clip keeps s within n bytes without cutting a character in two.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
