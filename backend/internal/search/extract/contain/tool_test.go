package contain

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The tools these tests run are this test binary, started again with one of
// the roles below as its first argument (the environment a tool gets is
// trimmed, so the role cannot travel there).
const (
	roleGrow = "contain-test-tool-grow"
	roleEnv  = "contain-test-tool-env"
	roleOOM  = "contain-test-tool-oom"
	roleIdle = "contain-test-tool-idle"
)

func init() {
	if len(os.Args) < 2 {
		return
	}
	switch os.Args[1] {
	case roleGrow:
		// Take memory and touch it, a megabyte at a time, until stopped.
		var hold [][]byte
		for {
			b := make([]byte, 1<<20)
			for i := range b {
				b[i] = 1
			}
			hold = append(hold, b)
			time.Sleep(time.Millisecond)
		}
	case roleIdle:
		time.Sleep(time.Minute)
		os.Exit(0)
	case roleEnv:
		fmt.Print(strings.Join(os.Environ(), "\n"))
		os.Exit(0)
	case roleOOM:
		// The score is written right after the start; wait for it.
		deadline := time.Now().Add(5 * time.Second)
		for {
			b, _ := os.ReadFile("/proc/self/oom_score_adj")
			if s := strings.TrimSpace(string(b)); s == "1000" || time.Now().After(deadline) {
				fmt.Print(s)
				os.Exit(0)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func testBinary(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Skipf("os.Executable: %v", err)
	}
	return exe
}

// The OCR tools of task #221 read untrusted PDFs: one whose memory grows past
// the extraction ceiling is killed, and the caller - the server - goes on.
func TestTool_OverItsCeilingTheToolIsKilled(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the memory watch reads /proc")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	start := time.Now()
	err := Tool(ctx, 96<<20, &bytes.Buffer{}, testBinary(t), roleGrow)
	if !errors.Is(err, ErrStopped) || !strings.Contains(err.Error(), "memory ceiling") {
		t.Fatalf("err = %v, want ErrStopped over the memory ceiling", err)
	}
	if took := time.Since(start); took > 30*time.Second {
		t.Fatalf("the tool ran %s before it was stopped", took)
	}
}

// Should the machine run out of memory anyway, the kernel takes the tool, not
// filex.
func TestTool_IsFirstInLineForTheOOMKiller(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("oom_score_adj is Linux's")
	}
	var out bytes.Buffer
	if err := Tool(context.Background(), 256<<20, &out, testBinary(t), roleOOM); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "1000" {
		t.Fatalf("the tool's oom_score_adj is %q, want 1000", got)
	}
}

// A tool that reads untrusted bytes sees no secret of the server's.
func TestTool_GetsATrimmedEnvironment(t *testing.T) {
	t.Setenv("FILEX_DB_DSN", "postgres://secret")
	var out bytes.Buffer
	if err := Tool(context.Background(), 0, &out, testBinary(t), roleEnv); err != nil {
		t.Fatal(err)
	}
	env := out.String()
	if strings.Contains(env, "FILEX_") {
		t.Fatalf("the tool saw filex's settings:\n%s", env)
	}
	if !strings.Contains(env, "OMP_THREAD_LIMIT=1") {
		t.Fatalf("tesseract is not held to one thread:\n%s", env)
	}
}

func TestTool_TheDeadlineStopsIt(t *testing.T) {
	short(t, time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := Tool(ctx, 0, &bytes.Buffer{}, testBinary(t), roleIdle)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the deadline", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("stopped after %s", took)
	}
}
