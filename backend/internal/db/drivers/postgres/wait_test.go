package postgres_test

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/db/drivers/postgres"
	"github.com/brf-tech/filex/backend/internal/testutil/fakepg"
	"github.com/brf-tech/filex/backend/internal/testutil/refusedport"
)

func open(t *testing.T, dsn string) (db.Driver, *sql.DB) {
	t.Helper()
	drv := db.MustGet("postgres")
	conn, err := drv.Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return drv, conn
}

// The chart's Postgres, the image's first start: "the database system is
// starting up" (57P03) until it is up. filex waits it out through pgx's own
// error, and says so (GitHub #147).
func TestWaitReady_PostgresStartingUpIsWaitedFor(t *testing.T) {
	pg := fakepg.Start(t, func(n int) *pgproto3.ErrorResponse {
		if n <= 2 {
			return fakepg.StartingUp()
		}
		return nil
	})
	drv, conn := open(t, pg.DSN())
	var logs bytes.Buffer
	if err := db.WaitReady(context.Background(), drv, conn, 30*time.Second, slog.New(slog.NewTextHandler(&logs, nil))); err != nil {
		t.Fatalf("WaitReady: %v\n%s", err, logs.String())
	}
	if n := pg.Conns(); n != 3 {
		t.Fatalf("%d connections, want 3 (two refused with 57P03, one in)", n)
	}
	out := logs.String()
	for _, want := range []string{"waiting for it to accept connections", "57P03", "driver=postgres", "database: ready", "waited="} {
		if !strings.Contains(out, want) {
			t.Fatalf("the log does not say %q:\n%s", want, out)
		}
	}
}

// A wrong password (28P01) is the server's final answer: no wait, no line,
// the error as pgx gave it.
func TestWaitReady_PostgresWrongPasswordIsNotWaitedFor(t *testing.T) {
	pg := fakepg.Start(t, func(int) *pgproto3.ErrorResponse { return fakepg.WrongPassword() })
	drv, conn := open(t, pg.DSN())
	var logs bytes.Buffer
	start := time.Now()
	err := db.WaitReady(context.Background(), drv, conn, 30*time.Second, slog.New(slog.NewTextHandler(&logs, nil)))
	if err == nil || !strings.Contains(err.Error(), "28P01") {
		t.Fatalf("err = %v, want pgx's 28P01", err)
	}
	if n := pg.Conns(); n != 1 {
		t.Fatalf("%d connections, want 1", n)
	}
	if el := time.Since(start); el > 5*time.Second || logs.Len() != 0 {
		t.Fatalf("took %s and logged %q: a final answer is not waited for", el, logs.String())
	}
}

// Nothing listening yet: refused until the wait runs out, then that error.
func TestWaitReady_PostgresRefusedUntilTheWaitRunsOut(t *testing.T) {
	drv, conn := open(t, "postgres://filex:filex@"+refusedport.Addr(t)+"/filex?sslmode=disable")
	var logs bytes.Buffer
	start := time.Now()
	err := db.WaitReady(context.Background(), drv, conn, 1500*time.Millisecond, slog.New(slog.NewTextHandler(&logs, nil)))
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("err = %v, want the refusal", err)
	}
	if el := time.Since(start); el < 1500*time.Millisecond {
		t.Fatalf("gave up after %s, before the 1.5s wait", el)
	}
	if out := logs.String(); !strings.Contains(out, "waiting for it to accept connections") || !strings.Contains(out, "gave up waiting") {
		t.Fatalf("the log does not tell the wait:\n%s", out)
	}
}

func TestClassifyConnectError_OnlyStartingUpWaits(t *testing.T) {
	var d postgres.Driver
	for code, want := range map[string]db.ConnectErrorClass{
		"57P03": db.ConnectErrorTransient,
		"28P01": db.ConnectErrorPermanent,
		"28000": db.ConnectErrorPermanent,
		"3D000": db.ConnectErrorPermanent,
		"53300": db.ConnectErrorPermanent,
	} {
		if got := d.ClassifyConnectError(sqlState(code)); got != want {
			t.Errorf("%s: %d, want %d", code, got, want)
		}
	}
	if got := d.ClassifyConnectError(io.EOF); got != db.ConnectErrorUnknown {
		t.Errorf("a network error is not the engine's to classify: %d", got)
	}
}

type sqlState string

func (s sqlState) Error() string    { return "SQLSTATE " + string(s) }
func (s sqlState) SQLState() string { return string(s) }
