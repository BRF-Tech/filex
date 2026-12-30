// Package mounttest is what a drive of `filex mount` has to do, whichever way
// it is attached: the scenarios run against a whole filex server, and each face
// (internal/mountvia) brings the drive as the programs of one computer see it.
//
// A face has to pass all of Scenarios. What it cannot do for a reason of its
// protocol or of the system's client is named in Face.Differs, with the reason;
// anything else that differs is a failure.
package mounttest

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountfs/mountrig"
)

// Rig is a whole filex server with one storage, docs://. Every drive on it is
// one more computer.
type Rig struct{ *mountrig.Rig }

// NewRig starts a server. versions: it keeps what an overwrite replaces.
func NewRig(t *testing.T, versions bool) *Rig {
	t.Helper()
	return &Rig{mountrig.New(t, mountrig.Options{Versions: versions})}
}

// What the tests of a drive say things with.
var (
	Pattern = mountrig.Pattern
	Later   = mountrig.Later
	Same    = mountrig.Same
	WaitFor = mountrig.WaitFor
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// FS is one more computer's file system of docs://. Its locks are looked after
// until the test ends.
func (r *Rig) FS(change func(*mountfs.Config)) *mountfs.FS {
	r.T.Helper()
	cfg := mountfs.Config{Client: r.Client(), Remote: "docs://", SpoolDir: r.T.TempDir(), UnsavedDir: r.T.TempDir()}
	if change != nil {
		change(&cfg)
	}
	if r.E2E != nil && cfg.Sealed == nil {
		v := r.E2E.View(r.T, cfg.Client, cfg.SpoolDir)
		cfg.Client = v
		cfg.Sealed = func(remote string) mountfs.Sealed {
			if s := v.Sealed(remote); s != nil {
				return s
			}
			return nil
		}
	}
	f, err := mountfs.New(cfg)
	must(r.T, err)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.KeepLocks(ctx)
	}()
	r.T.Cleanup(func() { stop(); <-done; f.Shut() })
	return f
}

// Follow has f hear what others do on the server until the test ends, as
// `filex mount` does.
func (r *Rig) Follow(f *mountfs.FS) {
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.Follow(ctx)
	}()
	r.T.Cleanup(func() { stop(); <-done })
}

// Told collects a computer's notices.
type Told struct {
	mu   sync.Mutex
	said []string
}

// To has c's notices told here.
func (n *Told) To(c *mountfs.Config) {
	c.Notice = func(m mountfs.Notice) {
		n.mu.Lock()
		defer n.mu.Unlock()
		n.said = append(n.said, m.Text)
	}
}

// All is what was said.
func (n *Told) All() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.said)
}
