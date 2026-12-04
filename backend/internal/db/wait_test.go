package db

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"embed"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// refused is the error a dial to a port nobody listens on gives.
func refused() error {
	return &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
}

// wrongPassword stands for an engine's final answer; engineSays classifies it
// the way a ServerDriver would.
type wrongPassword struct{}

func (wrongPassword) Error() string { return "password authentication failed (SQLSTATE 28P01)" }

type startingUp struct{}

func (startingUp) Error() string { return "the database system is starting up (SQLSTATE 57P03)" }

func engineSays(err error) ConnectErrorClass {
	switch err.(type) {
	case wrongPassword:
		return ConnectErrorPermanent
	case startingUp:
		return ConnectErrorTransient
	}
	return ConnectErrorUnknown
}

// clock is a fake time that moves only when the waiter pauses.
type clock struct {
	t      time.Time
	pauses []time.Duration
}

func (c *clock) now() time.Time { return c.t }

func (c *clock) sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.pauses = append(c.pauses, d)
	c.t = c.t.Add(d)
	return nil
}

func newReadiness(c *clock, wait time.Duration, log *bytes.Buffer, ping func(n int) error) (readiness, *int) {
	calls := new(int)
	return readiness{
		driver: "postgres",
		ping: func(context.Context) error {
			*calls++
			return ping(*calls)
		},
		classify: engineSays,
		wait:     wait,
		log:      slog.New(slog.NewTextHandler(log, nil)),
		now:      c.now,
		sleep:    c.sleep,
	}, calls
}

func TestWaitReady_WaitsOutARefusingServerAndSaysSo(t *testing.T) {
	c := &clock{t: time.Unix(1_700_000_000, 0)}
	var logs bytes.Buffer
	r, calls := newReadiness(c, 2*time.Minute, &logs, func(n int) error {
		switch {
		case n <= 2:
			return fmt.Errorf("failed to connect: %w", refused())
		case n == 3:
			return startingUp{}
		}
		return nil
	})
	if err := r.run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	if *calls != 4 {
		t.Fatalf("pings = %d, want 4 (two refusals, one 57P03, then up)", *calls)
	}
	want := []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second}
	if fmt.Sprint(c.pauses) != fmt.Sprint(want) {
		t.Fatalf("pauses = %v, want %v (backing off)", c.pauses, want)
	}
	out := logs.String()
	if n := strings.Count(out, "waiting for it to accept connections"); n != 1 {
		t.Fatalf("%d 'waiting' lines, want 1:\n%s", n, out)
	}
	if !strings.Contains(out, "refused") || !strings.Contains(out, "up_to=2m0s") || !strings.Contains(out, "FILEX_DB_WAIT") {
		t.Fatalf("the first line says neither why nor for how long:\n%s", out)
	}
	if !strings.Contains(out, "database: ready") || !strings.Contains(out, "waited=1.75s") {
		t.Fatalf("no 'ready' line with the time waited:\n%s", out)
	}
}

func TestWaitReady_AFirstAnswerLogsNothing(t *testing.T) {
	c := &clock{t: time.Unix(1_700_000_000, 0)}
	var logs bytes.Buffer
	r, calls := newReadiness(c, time.Minute, &logs, func(int) error { return nil })
	if err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if *calls != 1 || logs.Len() != 0 || len(c.pauses) != 0 {
		t.Fatalf("pings=%d pauses=%v logs=%q, want one ping and silence", *calls, c.pauses, logs.String())
	}
}

// A wrong password, a missing database: the answer is final, and filex exits
// with it at once - also when it comes after a refusal (pgx joins the errors
// of every address it tried).
func TestWaitReady_AFinalAnswerIsNotWaitedFor(t *testing.T) {
	for name, final := range map[string]error{
		"alone":           fmt.Errorf("failed to connect: %w", wrongPassword{}),
		"after a refusal": fmt.Errorf("failed to connect: %w", errors.Join(refused(), wrongPassword{})),
		"unrecognised":    errors.New("tls: server refused TLS connection"),
	} {
		t.Run(name, func(t *testing.T) {
			c := &clock{t: time.Unix(1_700_000_000, 0)}
			var logs bytes.Buffer
			r, calls := newReadiness(c, 2*time.Minute, &logs, func(int) error { return final })
			err := r.run(context.Background())
			if err != final {
				t.Fatalf("err = %v, want the engine's own error unchanged", err)
			}
			if *calls != 1 || len(c.pauses) != 0 || logs.Len() != 0 {
				t.Fatalf("pings=%d pauses=%v logs=%q, want one ping, no wait, no line", *calls, c.pauses, logs.String())
			}
		})
	}
}

func TestWaitReady_GivesUpWithTheLastErrorAndSaysWhileItWaits(t *testing.T) {
	c := &clock{t: time.Unix(1_700_000_000, 0)}
	var logs bytes.Buffer
	var last error
	r, calls := newReadiness(c, 70*time.Second, &logs, func(n int) error {
		last = fmt.Errorf("attempt %d: %w", n, refused())
		return last
	})
	err := r.run(context.Background())
	if err == nil || err != last {
		t.Fatalf("err = %v, want the last attempt's error (%v)", err, last)
	}
	var total time.Duration
	for _, p := range c.pauses {
		if p > 5*time.Second {
			t.Fatalf("a pause of %s: the pause is capped at 5s (%v)", p, c.pauses)
		}
		total += p
	}
	if total != 70*time.Second {
		t.Fatalf("paused %s in all, want exactly the 70s wait (%v)", total, c.pauses)
	}
	if *calls != len(c.pauses)+1 {
		t.Fatalf("pings = %d after %d pauses: one more ping than pauses, the last at the deadline", *calls, len(c.pauses))
	}
	out := logs.String()
	if n := strings.Count(out, "database: waiting for it"); n != 1 {
		t.Fatalf("%d first lines, want 1:\n%s", n, out)
	}
	if n := strings.Count(out, "still waiting"); n != 2 {
		t.Fatalf("%d 'still waiting' lines in 70s, want 2 (every 30s):\n%s", n, out)
	}
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "gave up waiting") {
		t.Fatalf("no WARN when it gave up:\n%s", out)
	}
}

func TestWaitReady_StopsWhenFilexIsStopped(t *testing.T) {
	c := &clock{t: time.Unix(1_700_000_000, 0)}
	var logs bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	r, calls := newReadiness(c, 2*time.Minute, &logs, func(n int) error {
		if n == 2 {
			cancel()
		}
		return refused()
	})
	err := r.run(ctx)
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("err = %v, want the database's error", err)
	}
	if *calls != 2 {
		t.Fatalf("pings = %d after the stop, want 2", *calls)
	}
}

// One attempt is bounded: an address that drops packets would otherwise hold
// it for the operating system's connect timeout.
func TestWaitReady_OneAttemptIsBounded(t *testing.T) {
	c := &clock{t: time.Unix(1_700_000_000, 0)}
	var limits []time.Duration
	r := readiness{
		driver: "mysql",
		ping: func(ctx context.Context) error {
			dl, ok := ctx.Deadline()
			if !ok {
				t.Fatal("an attempt without a deadline")
			}
			limits = append(limits, time.Until(dl).Round(time.Second))
			return nil
		},
		classify: engineSays,
		wait:     2 * time.Minute,
		log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		now:      c.now,
		sleep:    c.sleep,
	}
	if err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(limits) != 1 || limits[0] != 10*time.Second {
		t.Fatalf("attempt limits = %v, want [10s]", limits)
	}
}

func TestClassifyConnectChain(t *testing.T) {
	pgx := func(err error) error { return fmt.Errorf("failed to connect to `user=filex database=filex`: %w", err) }
	for name, tc := range map[string]struct {
		err  error
		want ConnectErrorClass
	}{
		"refused":                 {pgx(refused()), ConnectErrorTransient},
		"reset while reading":     {&net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}, ConnectErrorTransient},
		"no such host":            {pgx(&net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "filex-postgresql", IsNotFound: true}}), ConnectErrorTransient},
		"pgx hostname resolving":  {pgx(fmt.Errorf("hostname resolving error: %w", errors.Join(&net.DNSError{Err: "no such host", Name: "db", IsNotFound: true}))), ConnectErrorTransient},
		"attempt timed out":       {pgx(fmt.Errorf("dial error: timeout: %w", context.DeadlineExceeded)), ConnectErrorTransient},
		"closed before answering": {fmt.Errorf("receive message failed: %w", io.ErrUnexpectedEOF), ConnectErrorTransient},
		"bad conn":                {driver.ErrBadConn, ConnectErrorTransient},
		"engine starting":         {pgx(startingUp{}), ConnectErrorTransient},
		"engine final":            {pgx(wrongPassword{}), ConnectErrorPermanent},
		"final beats refused":     {pgx(errors.Join(refused(), wrongPassword{})), ConnectErrorPermanent},
		"refused beside final":    {pgx(errors.Join(wrongPassword{}, refused())), ConnectErrorPermanent},
		"socket not allowed":      {&net.OpError{Op: "dial", Net: "unix", Err: os.NewSyscallError("connect", syscall.EACCES)}, ConnectErrorPermanent},
		"not an address":          {&net.OpError{Op: "dial", Net: "tcp", Err: &net.AddrError{Err: "missing port in address", Addr: "db"}}, ConnectErrorPermanent},
		"tls alert":               {&net.OpError{Op: "remote error", Err: errors.New("tls: bad certificate")}, ConnectErrorUnknown},
		"anything else":           {errors.New("x509: certificate signed by unknown authority"), ConnectErrorUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ClassifyConnectChain(engineSays, tc.err); got != tc.want {
				t.Fatalf("ClassifyConnectChain(%v) = %d, want %d", tc.err, got, tc.want)
			}
		})
	}
}

// notAServer is a Driver that is not a ServerDriver - SQLite's place.
type notAServer struct{}

func (notAServer) Name() string                                  { return "sqlite" }
func (notAServer) Open(context.Context, string) (*sql.DB, error) { return nil, nil }
func (notAServer) MigrationsFS() embed.FS                        { return embed.FS{} }
func (notAServer) Dialect() string                               { return "sqlite3" }
func (notAServer) NewStore(*sql.DB) Store                        { return nil }

type aServer struct{ notAServer }

func (aServer) Name() string                                 { return "postgres" }
func (aServer) ClassifyConnectError(error) ConnectErrorClass { return ConnectErrorUnknown }

// countingConnector refuses every connection and counts them.
type countingConnector struct{ n atomic.Int32 }

func (c *countingConnector) Connect(context.Context) (driver.Conn, error) {
	c.n.Add(1)
	return nil, refused()
}
func (c *countingConnector) Driver() driver.Driver { return nil }

// SQLite is a file and FILEX_DB_WAIT=0 is "do not wait": neither pings, so
// the migration fails the way it always did.
func TestWaitReady_NeitherSQLiteNorAZeroWaitPings(t *testing.T) {
	for name, tc := range map[string]struct {
		drv  Driver
		wait time.Duration
	}{
		"sqlite":  {notAServer{}, time.Minute},
		"wait 0":  {aServer{}, 0},
		"wait <0": {aServer{}, -time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			cc := &countingConnector{}
			conn := sql.OpenDB(cc)
			t.Cleanup(func() { _ = conn.Close() })
			var logs bytes.Buffer
			if err := WaitReady(context.Background(), tc.drv, conn, tc.wait, slog.New(slog.NewTextHandler(&logs, nil))); err != nil {
				t.Fatalf("WaitReady = %v, want nil", err)
			}
			if n := cc.n.Load(); n != 0 || logs.Len() != 0 {
				t.Fatalf("%d connections, logs %q: want none", n, logs.String())
			}
		})
	}
	// The same server driver with a wait does ping (and, refused, waits).
	cc := &countingConnector{}
	conn := sql.OpenDB(cc)
	t.Cleanup(func() { _ = conn.Close() })
	start := time.Now()
	err := WaitReady(context.Background(), aServer{}, conn, 300*time.Millisecond, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err == nil || cc.n.Load() < 2 {
		t.Fatalf("err=%v after %d connections, want a refusal after more than one", err, cc.n.Load())
	}
	if el := time.Since(start); el < 300*time.Millisecond {
		t.Fatalf("gave up after %s, before the 300ms wait", el)
	}
}
