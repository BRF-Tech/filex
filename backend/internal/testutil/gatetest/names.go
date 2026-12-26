package gatetest

import (
	"context"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/writehook"
)

// WaitsForName has somebody else hold rel's name on storageID (writehook.Names,
// what a rename, a move, a copy, a delete and a restore hold) while change
// runs: change must not be done before the name is let go, and must be after.
//
// A change that asks nobody runs right through, and the test fails here: that
// is how two of them found one name free and the second replaced the first
// one's bytes.
func WaitsForName(t *testing.T, storageID int64, rel string, change func()) {
	t.Helper()
	done, err := writehook.Names(context.Background(), time.Second, storageID, rel)
	waits(t, "the name "+rel+" was somebody else's", done, err, change)
}

// WaitsForWriter is WaitsForName with a file being written at rel
// (writehook.Turn): what puts something at a name must wait for that too.
func WaitsForWriter(t *testing.T, storageID int64, rel string, change func()) {
	t.Helper()
	done, err := writehook.Turn(context.Background(), storageID, rel)
	waits(t, "a file was being written at "+rel, done, err, change)
}

func waits(t *testing.T, while string, letGo func(), err error, change func()) {
	t.Helper()
	if err != nil {
		t.Fatalf("the name is not free before the test: %v", err)
	}
	defer letGo()
	finished := make(chan struct{})
	go func() {
		defer close(finished) // a change that fails its test ends here too
		change()
	}()
	select {
	case <-finished:
		t.Fatalf("the change went through while %s", while)
	case <-time.After(300 * time.Millisecond):
	}
	letGo()
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		t.Fatalf("the change never finished once the name was free")
	}
}
