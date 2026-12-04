package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"log/slog"
	"net"
	"syscall"
	"time"
)

// ConnectErrorClass is what a failed connection says about trying again.
type ConnectErrorClass int

const (
	// ConnectErrorUnknown: this check has nothing to say about the error.
	ConnectErrorUnknown ConnectErrorClass = iota
	// ConnectErrorTransient: the database is not there yet - still starting,
	// not listening yet, its name not in DNS yet. The same attempt can work
	// in a moment.
	ConnectErrorTransient
	// ConnectErrorPermanent: the database answered and said no - a wrong
	// password, a database that does not exist. Trying again changes nothing.
	ConnectErrorPermanent
)

// ServerDriver is a Driver whose database is a server filex connects to, so
// one that can still be starting when filex starts (Postgres, MySQL).
// WaitReady waits only for these: SQLite is a file, and is never waited for.
type ServerDriver interface {
	Driver
	// ClassifyConnectError says what ONE error of the chain a failed
	// connection returned means in this engine's own words: Postgres's
	// 57P03, MySQL's error numbers. It is asked about every error of the
	// chain (Unwrap, and every branch of errors.Join) and answers
	// ConnectErrorUnknown for one it does not know; network errors are
	// WaitReady's own to classify.
	ClassifyConnectError(err error) ConnectErrorClass
}

// The pace of WaitReady: pauses of 250 ms doubling up to 5 s between attempts.
const (
	waitFirstPause = 250 * time.Millisecond
	waitMaxPause   = 5 * time.Second
	// waitAttemptLimit bounds one attempt: an address that drops packets
	// instead of refusing them would otherwise hold one attempt for the
	// operating system's connect timeout, minutes, past the whole wait.
	waitAttemptLimit = 10 * time.Second
	// waitLogEvery is how often a long wait says it is still waiting.
	waitLogEvery = 30 * time.Second
)

// WaitReady waits, for up to wait, until the database behind conn accepts a
// connection (GitHub #147). A database server started beside filex - a
// Compose service, the Helm chart's Postgres - can still be starting when
// filex starts, and the first query, the migration, used to fail on
// "connection refused" and exit, which Kubernetes answers with a restart and
// then a CrashLoopBackOff.
//
// Only an error that means "not there yet" is waited out: a refused or reset
// connection, a name DNS does not know yet, no answer in time, Postgres's
// "the database system is starting up" (57P03), and what the driver adds
// through ServerDriver. Any other error - a wrong password (28P01, MySQL
// 1045), a database that does not exist (3D000, 1049), a refused TLS
// handshake - is returned at once: waiting would not change it. When wait
// runs out, the last error is returned.
//
// wait <= 0, a driver that is not a ServerDriver (SQLite) and a database that
// answers the first ping all return nil at once, without a log line; the
// first two do not even ping, so the migration that follows fails the way it
// always did.
//
// It logs one INFO when it starts waiting (with the reason), one every 30 s
// while it waits, one INFO when the database answers (with how long it took)
// and one WARN when it gives up.
func WaitReady(ctx context.Context, drv Driver, conn *sql.DB, wait time.Duration, log *slog.Logger) error {
	sd, ok := drv.(ServerDriver)
	if !ok || wait <= 0 || conn == nil {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	return readiness{
		driver:   drv.Name(),
		ping:     conn.PingContext,
		classify: sd.ClassifyConnectError,
		wait:     wait,
		log:      log,
		now:      time.Now,
		sleep:    sleepCtx,
	}.run(ctx)
}

// readiness is WaitReady with its clock, its pause and its ping taken apart,
// so a test can drive it without waiting.
type readiness struct {
	driver   string
	ping     func(ctx context.Context) error
	classify func(err error) ConnectErrorClass
	wait     time.Duration
	log      *slog.Logger
	now      func() time.Time
	sleep    func(ctx context.Context, d time.Duration) error
}

func (r readiness) run(ctx context.Context) error {
	start := r.now()
	deadline := start.Add(r.wait)
	pause := waitFirstPause
	var waiting bool
	var lastLog time.Time
	for {
		err := r.attempt(ctx, deadline)
		if err == nil {
			if waiting {
				r.log.Info("database: ready, starting",
					slog.String("driver", r.driver),
					slog.Duration("waited", r.now().Sub(start).Round(time.Millisecond)))
			}
			return nil
		}
		if ctx.Err() != nil {
			// filex is being stopped while it waits: stop with it.
			return err
		}
		if ClassifyConnectChain(r.classify, err) != ConnectErrorTransient {
			return err
		}
		now := r.now()
		left := deadline.Sub(now)
		if left <= 0 {
			r.log.Warn("database: gave up waiting for it to accept connections; raise FILEX_DB_WAIT if it needs longer to start",
				slog.String("driver", r.driver),
				slog.Duration("waited", now.Sub(start).Round(time.Millisecond)),
				slog.Any("err", err))
			return err
		}
		switch {
		case !waiting:
			waiting = true
			lastLog = now
			r.log.Info("database: waiting for it to accept connections",
				slog.String("driver", r.driver),
				slog.Duration("up_to", r.wait),
				slog.String("setting", "FILEX_DB_WAIT"),
				slog.Any("reason", err))
		case now.Sub(lastLog) >= waitLogEvery:
			lastLog = now
			r.log.Info("database: still waiting for it to accept connections",
				slog.String("driver", r.driver),
				slog.Duration("waited", now.Sub(start).Round(time.Second)),
				slog.Duration("left", left.Round(time.Second)),
				slog.Any("reason", err))
		}
		if r.sleep(ctx, min(pause, left)) != nil {
			// Stopped while waiting: the database's error says the most.
			return err
		}
		pause = min(pause*2, waitMaxPause)
	}
}

// attempt pings once, for no longer than waitAttemptLimit. Its last attempt
// may end up to a second past the deadline rather than be cut so short that
// it could not connect at all.
func (r readiness) attempt(ctx context.Context, deadline time.Time) error {
	limit := min(waitAttemptLimit, max(deadline.Sub(r.now()), time.Second))
	actx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return r.ping(actx)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// ClassifyConnectChain walks err - Unwrap, and every branch of errors.Join
// (pgx joins the error of each address it tried) - and says what the chain
// as a whole means. One permanent error anywhere makes it permanent: pgx
// stops at a wrong password on the second address after a refusal on the
// first, and that password will not get better. Otherwise one transient error
// makes it transient. A chain with neither is ConnectErrorUnknown, which
// WaitReady treats as permanent: it waits only for what it recognises.
//
// engine classifies one error in the engine's own words
// (ServerDriver.ClassifyConnectError); nil means none.
func ClassifyConnectChain(engine func(error) ConnectErrorClass, err error) ConnectErrorClass {
	class := ConnectErrorUnknown
	var visit func(e error)
	visit = func(e error) {
		if e == nil || class == ConnectErrorPermanent {
			return
		}
		c := ConnectErrorUnknown
		if engine != nil {
			c = engine(e)
		}
		if c == ConnectErrorUnknown {
			c = networkErrorClass(e)
		}
		switch c {
		case ConnectErrorPermanent:
			class = ConnectErrorPermanent
			return
		case ConnectErrorTransient:
			class = ConnectErrorTransient
		}
		switch u := e.(type) {
		case interface{ Unwrap() []error }:
			for _, x := range u.Unwrap() {
				visit(x)
			}
		case interface{ Unwrap() error }:
			visit(u.Unwrap())
		}
	}
	visit(err)
	return class
}

// networkErrorClass classifies one error of the chain that belongs to the
// network or to database/sql rather than to an engine.
func networkErrorClass(e error) ConnectErrorClass {
	switch e {
	case driver.ErrBadConn, io.EOF, io.ErrUnexpectedEOF:
		// The server took the connection and closed it before answering: a
		// server between its first-start setup and its real start, a proxy
		// or a sidecar in front of one that is not up yet.
		return ConnectErrorTransient
	}
	switch t := e.(type) {
	case *net.AddrError:
		// An address that cannot be one ("missing port in address").
		return ConnectErrorPermanent
	case *net.DNSError:
		// "no such host": in Kubernetes, the database's Service or headless
		// name is published once its pod is; a DNS server that did not answer.
		return ConnectErrorTransient
	case *net.OpError:
		// A dial, read or write that failed: refused, reset, no route. A TLS
		// alert from the server ("remote error") is an answer, not absence.
		switch t.Op {
		case "dial", "read", "write":
			return ConnectErrorTransient
		}
		return ConnectErrorUnknown
	case syscall.Errno:
		switch t {
		case syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.ECONNABORTED,
			syscall.EHOSTUNREACH, syscall.ENETUNREACH, syscall.ETIMEDOUT,
			// A Unix socket the server has not created yet.
			syscall.ENOENT:
			return ConnectErrorTransient
		case syscall.EACCES, syscall.EPERM:
			return ConnectErrorPermanent
		}
		return ConnectErrorUnknown
	}
	if ne, ok := e.(net.Error); ok && ne.Timeout() {
		// No answer in time, the attempt's own limit included
		// (context.DeadlineExceeded is a net.Error that timed out).
		return ConnectErrorTransient
	}
	return ConnectErrorUnknown
}
