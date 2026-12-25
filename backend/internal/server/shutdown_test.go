package server

import (
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/config"
)

// A step that hangs is left behind, and the ones after it run.
func TestRunUntil_AStepThatHangsIsLeftBehind(t *testing.T) {
	never := make(chan struct{})
	defer close(never)
	returned := make(chan struct{})
	go func() {
		runUntil(time.Now().Add(-time.Second), "hangs", func() { <-never })
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(30 * time.Second):
		t.Fatal("a step that hangs holds the shutdown")
	}
	ran := false
	runUntil(time.Now().Add(time.Hour), "ends", func() { ran = true })
	if !ran {
		t.Fatal("a step was not waited for")
	}
}

// Docker kills a container ten seconds after it asked it to stop.
func TestShutdownDefaultFitsDocker(t *testing.T) {
	if d := config.Default().ShutdownTimeout; d <= 0 || d > 9*time.Second {
		t.Fatalf("a default shutdown takes up to %s", d)
	}
	if g := jobsGrace(0); g <= 0 || g >= config.DefaultShutdownTimeout {
		t.Fatalf("the jobs get %s of it", g)
	}
}
