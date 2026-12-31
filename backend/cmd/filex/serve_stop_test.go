//go:build !windows

package main

// `filex serve` as a process of its own, stopped the way Docker stops it. The
// queue's own tests end its context and call Stop; that a real server ever got
// to Stop before its process was gone, they could not see: it did not.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	xwebdav "golang.org/x/net/webdav"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/webdav"
)

const serveChildEnv = "FILEX_TEST_SERVE_CHILD"

// TestServeChild is not a test: it is the server process of the tests below.
func TestServeChild(t *testing.T) {
	if os.Getenv(serveChildEnv) == "" {
		t.Skip("run by the tests of this file")
	}
	cmd := serveCmd()
	cmd.SetArgs([]string{})
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "serve:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

type serveProc struct {
	cmd    *exec.Cmd
	log    *pvSyncBuffer
	exited chan error
}

func startServe(t *testing.T, dir, listen string) *serveProc {
	t.Helper()
	p := &serveProc{cmd: exec.Command(os.Args[0], "-test.run=^TestServeChild$"), log: &pvSyncBuffer{}, exited: make(chan error, 1)}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "FILEX_") {
			p.cmd.Env = append(p.cmd.Env, kv)
		}
	}
	p.cmd.Env = append(p.cmd.Env, serveChildEnv+"=1", "HOME="+dir,
		"FILEX_DATA_DIR="+dir, "FILEX_DB_DRIVER=sqlite", "FILEX_DB_DSN="+filepath.Join(dir, "filex.db"),
		"FILEX_LISTEN="+listen, "FILEX_PUBLIC_URL=http://"+listen,
		"FILEX_UPDATE_CHECK=0", "FILEX_THUMBS_ENABLED=false", "FILEX_APP_PLUGINS_DISABLED=1")
	p.cmd.Stdout, p.cmd.Stderr = p.log, p.log
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { p.exited <- p.cmd.Wait() }()
	t.Cleanup(func() { _ = p.cmd.Process.Kill() })
	return p
}

// wait is how the process ended, within d.
func (p *serveProc) wait(t *testing.T, d time.Duration) error {
	t.Helper()
	select {
	case err := <-p.exited:
		return err
	case <-time.After(d):
		t.Fatalf("the server is still running after %s\n%s", d, p.log)
		return nil
	}
}

// freeAddr is an address nothing listens on, for a server that starts later.
//
// ⚠ The port is free only until somebody takes it, and on 127.0.0.1 anybody
// may: another test's listener, or a connection this test opens itself, whose
// own end gets a port from the same range. Linux answers on all of 127.0.0.0/8,
// so there the port is one of an address nobody else uses.
func freeAddr(t *testing.T) string {
	t.Helper()
	host := "127.0.0.1"
	if runtime.GOOS == "linux" {
		host = fmt.Sprintf("127.%d.%d.%d", 1+rand.IntN(254), rand.IntN(256), 1+rand.IntN(254))
	}
	l, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// A copy the server's SIGTERM cuts off waits in the queue, and the next start
// finishes it, once.
//
// Before: the process ended as soon as the HTTP server stopped listening,
// and the row stayed "running".
func TestServe_ASigtermPutsTheJobBackInTheQueue(t *testing.T) {
	ctx := context.Background()
	files := xwebdav.NewMemFS()
	const body = "the bytes of the copied file"
	dav := &xwebdav.Handler{FileSystem: files, LockSystem: xwebdav.NewMemLS()}
	var copies atomic.Int32
	entered := make(chan struct{})
	share := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "COPY" && copies.Add(1) == 1 {
			// A long one: it goes on until the server hangs up.
			close(entered)
			<-r.Context().Done()
			return
		}
		dav.ServeHTTP(w, r)
	}))
	t.Cleanup(share.Close)
	t.Cleanup(share.CloseClientConnections)

	cfg := map[string]any{"url": share.URL, "user": "u"}
	drv := &webdav.Driver{}
	if err := drv.Init(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := drv.Mkdir(ctx, "to"); err != nil {
		t.Fatal(err)
	}
	if err := drv.Write(ctx, "big.bin", bytes.NewReader([]byte(body)), int64(len(body))); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	engine := db.MustGet("sqlite")
	conn, err := engine.Open(ctx, filepath.Join(dir, "filex.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, engine, conn); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(cfg)
	st, err := engine.NewStore(conn).CreateStorage(ctx, &model.Storage{Name: "share", Driver: "webdav", MountPath: "/share", Enabled: true, ConfigJSON: raw})
	if err != nil {
		t.Fatal(err)
	}
	queue := ops.NewForDialect(conn, "sqlite", func(int64) (storage.Driver, error) { return drv, nil })
	if err := queue.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	op, err := queue.Submit(ctx, ops.OpCopy, st.ID, []string{"big.bin"}, "to/")
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	status := func() string {
		conn, err := engine.Open(ctx, filepath.Join(dir, "filex.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		var s string
		if err := conn.QueryRowContext(ctx, `SELECT status FROM pending_ops WHERE id=?`, op.ID).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	first := startServe(t, dir, freeAddr(t))
	select {
	case <-entered:
	case err := <-first.exited:
		t.Fatalf("the server ended: %v\n%s", err, first.log)
	case <-time.After(2 * time.Minute):
		t.Fatalf("the copy did not start\n%s", first.log)
	}
	if err := first.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	// Docker's ten seconds, and not a slow test machine's on top of them: the
	// steps have their own limits, eight seconds in all.
	if err := first.wait(t, 10*time.Second); err != nil {
		t.Fatalf("a stopped server ended with %v\n%s", err, first.log)
	}
	if !strings.Contains(first.log.String(), "shut down") {
		t.Errorf("the process was gone before the shutdown had ended\n%s", first.log)
	}
	if s := status(); s != ops.StatusPending {
		t.Fatalf("the job's row says %q\n%s", s, first.log)
	}

	second := startServe(t, dir, freeAddr(t))
	for end := time.Now().Add(2 * time.Minute); ; time.Sleep(200 * time.Millisecond) {
		if s := status(); s == ops.StatusOK {
			break
		} else if time.Now().After(end) || s == ops.StatusFailed || s == ops.StatusCancelled {
			t.Fatalf("the job's row says %q\n%s", s, second.log)
		}
	}
	list, err := drv.List(ctx, "to")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "big.bin" || list[0].Size != int64(len(body)) {
		t.Fatalf("the copy is not there once: %+v", list)
	}
	_ = second.cmd.Process.Signal(syscall.SIGTERM)
	if err := second.wait(t, 10*time.Second); err != nil {
		t.Fatalf("a stopped server ended with %v\n%s", err, second.log)
	}
}

// Start waits for the shutdown, and there is none when the address is taken.
func TestServe_AnAddressInUseEndsItAtOnce(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	p := startServe(t, t.TempDir(), l.Addr().String())
	if err := p.wait(t, 2*time.Minute); err == nil {
		t.Fatalf("it ended as if it had served\n%s", p.log)
	}
	if !strings.Contains(p.log.String(), "address already in use") {
		t.Fatalf("it ended for another reason\n%s", p.log)
	}
}

// A shutdown that waits for a client is cut short by a second signal.
func TestServe_ASecondSignalEndsItAtOnce(t *testing.T) {
	addr := freeAddr(t)
	p := startServe(t, t.TempDir(), addr)
	var conn net.Conn
	for end := time.Now().Add(2 * time.Minute); ; time.Sleep(100 * time.Millisecond) {
		var err error
		if conn, err = net.Dial("tcp", addr); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("it does not listen: %v\n%s", err, p.log)
		}
	}
	defer conn.Close()
	// A sign-in whose body never arrives keeps the HTTP server's own stop
	// waiting, for three seconds. The server says "100 Continue" once the
	// handler reads the body: only then is the request one it waits for.
	if _, err := fmt.Fprintf(conn, "POST /api/auth/login HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: 100\r\nExpect: 100-continue\r\n\r\n", addr); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Minute))
	if line, err := bufio.NewReader(conn).ReadString('\n'); err != nil || !strings.Contains(line, " 100 ") {
		t.Fatalf("the server does not read the sign-in's body: %q, %v\n%s", line, err, p.log)
	}
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); !strings.Contains(p.log.String(), "shutting down"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the first signal did not start the shutdown\n%s", p.log)
		}
	}
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := p.wait(t, 10*time.Second); err == nil {
		t.Fatalf("the second signal was not heard: it shut down in full\n%s", p.log)
	}
	if strings.Contains(p.log.String(), "shut down") {
		t.Errorf("it shut down in full\n%s", p.log)
	}
}
