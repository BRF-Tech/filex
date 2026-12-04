package server

import (
	"context"
	"embed"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/testutil/fakepg"
)

func postgresConfig(t *testing.T, dsn string) config.Config {
	t.Helper()
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.DB.Driver = "postgres"
	cfg.DB.DSN = dsn
	return cfg
}

// GitHub #147: with the Helm chart's own Postgres, filex started while
// Postgres was still starting, its migration failed with "connection refused"
// and the process exited, so the pod went into a restart loop. New waits now:
// the server below says "the database system is starting up" (57P03) twice,
// and New must come back for a third connection. The third is refused with a
// wrong password, which ends the wait at once (the fake runs no SQL, so it
// cannot let a migration through).
//
// Before the fix New returned at the first connection with the 57P03 error.
func TestNew_WaitsForAPostgresStillStartingUp(t *testing.T) {
	pg := fakepg.Start(t, func(n int) *pgproto3.ErrorResponse {
		if n <= 2 {
			return fakepg.StartingUp()
		}
		return fakepg.WrongPassword()
	})
	start := time.Now()
	_, err := New(context.Background(), postgresConfig(t, pg.DSN()), embed.FS{})
	if err == nil {
		t.Fatal("New succeeded against a server that runs no SQL")
	}
	if n := pg.Conns(); n != 3 {
		t.Fatalf("%d connections, want 3: New gave up on a server that was still starting (%v)", n, err)
	}
	if !strings.Contains(err.Error(), "28P01") || strings.Contains(err.Error(), "57P03") {
		t.Fatalf("err = %v, want the 28P01 that ended the wait", err)
	}
	if !strings.HasPrefix(err.Error(), "server: migrate: ") {
		t.Fatalf("err = %q, want the message the migration gave before", err)
	}
	if el := time.Since(start); el > 20*time.Second {
		t.Fatalf("took %s", el)
	}
}

// A wrong password is the server's final answer: New fails at once, with
// the same message as before.
func TestNew_DoesNotWaitForAWrongPassword(t *testing.T) {
	pg := fakepg.Start(t, func(int) *pgproto3.ErrorResponse { return fakepg.WrongPassword() })
	start := time.Now()
	_, err := New(context.Background(), postgresConfig(t, pg.DSN()), embed.FS{})
	if err == nil || !strings.HasPrefix(err.Error(), "server: migrate: ") || !strings.Contains(err.Error(), "28P01") {
		t.Fatalf("err = %v, want server: migrate: ... 28P01", err)
	}
	// One connection for the wait's ping (the migration alone, before the
	// wait, tried two).
	if n, el := pg.Conns(), time.Since(start); n > 2 || el > 5*time.Second {
		t.Fatalf("%d connections in %s: a wrong password is not waited for", n, el)
	}
}
