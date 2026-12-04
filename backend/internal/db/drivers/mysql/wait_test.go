package mysql_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	mysqldrv "github.com/go-sql-driver/mysql"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/db/drivers/mysql"
	"github.com/brf-tech/filex/backend/internal/testutil/refusedport"
)

// refusingMySQL answers the n-th connection (from 1) with an error packet in
// place of the handshake, the way a MySQL server turns a client away before
// it has said who it is (too many connections, a blocked host, shutting
// down). It returns the address and the number of connections taken.
func refusingMySQL(t *testing.T, errno func(n int) uint16) (string, func() int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	conns := 0
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns++
			n := conns
			mu.Unlock()
			payload := []byte{0xff, 0, 0, '#'}
			binary.LittleEndian.PutUint16(payload[1:3], errno(n))
			payload = append(payload, "HY000"...)
			payload = append(payload, fmt.Sprintf("error %d", errno(n))...)
			head := []byte{byte(len(payload)), byte(len(payload) >> 8), byte(len(payload) >> 16), 0}
			_, _ = c.Write(append(head, payload...))
			_ = c.Close()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	return ln.Addr().String(), func() int {
		mu.Lock()
		defer mu.Unlock()
		return conns
	}
}

func waitFor(t *testing.T, addr string, wait time.Duration) (string, time.Duration, error) {
	t.Helper()
	drv := db.MustGet("mysql")
	conn, err := drv.Open(context.Background(), "filex:filex@tcp("+addr+")/filex")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	var logs bytes.Buffer
	start := time.Now()
	err = db.WaitReady(context.Background(), drv, conn, wait, slog.New(slog.NewTextHandler(&logs, nil)))
	return logs.String(), time.Since(start), err
}

// 1053, "Server shutdown in progress", is waited out; the access denied that
// follows is final and returned at once.
func TestWaitReady_MySQLShuttingDownIsWaitedForAndAccessDeniedIsNot(t *testing.T) {
	addr, conns := refusingMySQL(t, func(n int) uint16 {
		if n <= 2 {
			return 1053
		}
		return 1045
	})
	logs, _, err := waitFor(t, addr, 30*time.Second)
	if err == nil || !strings.Contains(err.Error(), "1045") {
		t.Fatalf("err = %v, want the 1045 that ended the wait", err)
	}
	if n := conns(); n != 3 {
		t.Fatalf("%d connections, want 3 (two 1053, then 1045)", n)
	}
	if !strings.Contains(logs, "waiting for it to accept connections") || !strings.Contains(logs, "1053") {
		t.Fatalf("the log does not tell the wait:\n%s", logs)
	}
}

func TestWaitReady_MySQLUnknownDatabaseIsNotWaitedFor(t *testing.T) {
	addr, conns := refusingMySQL(t, func(int) uint16 { return 1049 })
	logs, took, err := waitFor(t, addr, 30*time.Second)
	if err == nil || !strings.Contains(err.Error(), "1049") {
		t.Fatalf("err = %v, want 1049", err)
	}
	if conns() != 1 || logs != "" || took > 5*time.Second {
		t.Fatalf("%d connections in %s, logs %q: a final answer is not waited for", conns(), took, logs)
	}
}

func TestWaitReady_MySQLRefusedUntilTheWaitRunsOut(t *testing.T) {
	logs, took, err := waitFor(t, refusedport.Addr(t), time.Second)
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("err = %v, want the refusal", err)
	}
	if took < time.Second || !strings.Contains(logs, "gave up waiting") {
		t.Fatalf("gave up after %s, logs:\n%s", took, logs)
	}
}

func TestClassifyConnectError_MySQLNumbers(t *testing.T) {
	var d mysql.Driver
	for name, tc := range map[string]struct {
		err  error
		want db.ConnectErrorClass
	}{
		"1053 shutting down": {&mysqldrv.MySQLError{Number: 1053}, db.ConnectErrorTransient},
		"invalid connection": {mysqldrv.ErrInvalidConn, db.ConnectErrorTransient},
		"1045 access denied": {&mysqldrv.MySQLError{Number: 1045}, db.ConnectErrorPermanent},
		"1049 unknown db":    {&mysqldrv.MySQLError{Number: 1049}, db.ConnectErrorPermanent},
		"1130 host":          {&mysqldrv.MySQLError{Number: 1130}, db.ConnectErrorPermanent},
		"network":            {io.EOF, db.ConnectErrorUnknown},
	} {
		if got := d.ClassifyConnectError(tc.err); got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
}
