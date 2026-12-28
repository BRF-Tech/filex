package ops_test

import (
	"context"
	"testing"
)

// Stop right after `go Run` may come before Run was scheduled. Under -race a
// Wait beside Run's first Add on the same WaitGroup is reported (2026-12-27, a
// loaded host).
func TestStop_BesideARunThatIsOnlyStarting(t *testing.T) {
	for range 40 {
		f := newCrossFixture(t, nil)
		run, cancel := context.WithCancel(context.Background())
		ended := make(chan struct{})
		go func() { defer close(ended); f.svc.Run(run) }()
		f.svc.Stop()
		cancel()
		<-ended
		f.svc.Stop()
	}
}
