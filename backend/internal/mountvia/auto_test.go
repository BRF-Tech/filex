package mountvia

import (
	"context"
	"errors"
	"testing"

	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountfs/mountrig"
)

// nextWay is `filex mount` without --via on a computer whose FUSE driver is
// missing or broken: the real driver face is asked first, and the drive has to
// come up the next way. It answers why the driver's did not.
//
// ⚠⚠ Every other test and script named the way it wanted, so nobody saw that
// without WinFsp the first one ended the process.
func nextWay(t *testing.T) error {
	t.Helper()
	fsys, err := mountfs.New(mountfs.Config{
		Client: mountrig.New(t, mountrig.Options{}).Client(), Remote: "docs://", SpoolDir: t.TempDir(), UnsavedDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(fsys.Shut)
	// Twice: a drive that comes back asks the driver again in the same process.
	var why error
	for range 2 {
		next := &fakeFace{name: DAV, m: newFake(t, false)}
		m, c, err := attach(context.Background(), Auto, []string{FUSE, DAV}, []Face{Driver{}, next}, Request{FS: fsys, Label: "docs"})
		if err != nil || m != Mount(next.m) || c.Via != DAV || len(c.Skipped) != 1 || c.Skipped[0].Via != FUSE {
			t.Fatalf("%v %+v %v", m, c, err)
		}
		why = c.Skipped[0].Why
	}
	_, _, err = attach(context.Background(), FUSE, nil, []Face{Driver{}}, Request{FS: fsys, Label: "docs"})
	if !errors.Is(err, ErrNone) {
		t.Errorf("the driver alone: %v", err)
	}
	return why
}
