package mountvia

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/oslitter"
	"github.com/brf-tech/filex/backend/internal/osmount"
)

// fakeMount is a drive that is a folder on this disk: a goroutine carries files
// between the two, as the system and the face's server would.
//
// ⚠ Each file is carried once, and whole: written again and again in place, it
// was empty at every moment a slow machine happened to look at it.
type fakeMount struct {
	dir   string
	s     *oslitter.Store
	gone  bool
	stop  chan struct{}
	elsew bool // the drive is some other server
}

func (m *fakeMount) Path() string             { return m.dir }
func (m *fakeMount) Where() string            { return m.dir }
func (m *fakeMount) LeavesCopies() bool       { return false }
func (m *fakeMount) Left() osmount.Attachment { return osmount.Attachment{} }
func (m *fakeMount) Litter() *oslitter.Store  { return m.s }
func (m *fakeMount) Wait()                    {}
func (m *fakeMount) Unmount() error           { m.gone = true; close(m.stop); return nil }

func (m *fakeMount) carry() {
	carried := map[string]string{}
	for {
		select {
		case <-m.stop:
			return
		case <-time.After(5 * time.Millisecond):
		}
		if m.elsew {
			continue
		}
		for _, f := range m.s.In("/") {
			b, ok := m.s.Read(f.Name())
			if !ok || len(b) == 0 || !strings.HasSuffix(f.Name(), "-r") || carried[f.Name()] == string(b) {
				continue
			}
			at := filepath.Join(m.dir, f.Name())
			if os.WriteFile(at+".part", b, 0o600) == nil && os.Rename(at+".part", at) == nil {
				carried[f.Name()] = string(b)
			}
		}
		names, _ := os.ReadDir(m.dir)
		for _, n := range names {
			if !strings.HasSuffix(n.Name(), "-w") {
				continue
			}
			b, err := os.ReadFile(filepath.Join(m.dir, n.Name()))
			if err == nil && len(b) > 0 && carried[n.Name()] != string(b) {
				_, _ = m.s.Create(n.Name(), true).Write(b)
				carried[n.Name()] = string(b)
			}
		}
	}
}

type fakeFace struct {
	name  string
	err   error
	m     *fakeMount
	asked int
}

func (f *fakeFace) Name() string { return f.name }
func (f *fakeFace) Attach(context.Context, Request) (Mount, error) {
	f.asked++
	if f.err != nil {
		return nil, f.err
	}
	return f.m, nil
}

func newFake(t *testing.T, elsewhere bool) *fakeMount {
	m := &fakeMount{dir: t.TempDir(), s: oslitter.New(nil), stop: make(chan struct{}), elsew: elsewhere}
	go m.carry()
	t.Cleanup(func() {
		if !m.gone {
			_ = m.Unmount()
		}
	})
	return m
}

func TestOrder(t *testing.T) {
	for goos, want := range map[string][]string{
		"windows": {FUSE, SMB, DAV}, "darwin": {SMB, DAV}, "linux": {FUSE, DAV}, "freebsd": {DAV},
	} {
		if got := Order(goos); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v", goos, got)
		}
	}
}

func TestAutoTakesTheFirstThatWorksAndSaysWhyNotTheOthers(t *testing.T) {
	noDriver, noPort := errors.New("no driver"), errors.New("system error 1937")
	fuse, smb := &fakeFace{name: FUSE, err: noDriver}, &fakeFace{name: SMB, err: noPort}
	dav := &fakeFace{name: DAV, m: newFake(t, false)}
	m, c, err := attach(context.Background(), Auto, Order("windows"), []Face{dav, smb, fuse}, Request{})
	if err != nil || m != Mount(dav.m) {
		t.Fatal(m, err)
	}
	if want := (Chosen{DAV, []Skipped{{FUSE, noDriver}, {SMB, noPort}}}); !reflect.DeepEqual(c, want) {
		t.Errorf("%+v", c)
	}
	if left := dav.m.s.In("/"); len(left) != 0 {
		t.Errorf("the trial left %v", left)
	}

	works := &fakeFace{name: FUSE, m: newFake(t, false)}
	dav.asked = 0
	if _, c, err = attach(context.Background(), "", Order("windows"), []Face{works, dav}, Request{}); err != nil || c.Via != FUSE || dav.asked != 0 {
		t.Errorf("%+v, %v, dav asked %d times", c, err, dav.asked)
	}
}

// Windows' answer to a port it may not use can be a connection to another
// server.
func TestADriveThatIsAnotherServerIsNotTaken(t *testing.T) {
	short(t)
	smb := &fakeFace{name: SMB, m: newFake(t, true)}
	dav := &fakeFace{name: DAV, m: newFake(t, false)}
	m, c, err := attach(context.Background(), Auto, Order("darwin"), []Face{smb, dav}, Request{})
	if err != nil || m != Mount(dav.m) || len(c.Skipped) != 1 {
		t.Fatal(m, c, err)
	}
	if !smb.m.gone {
		t.Error("the wrong drive is still attached")
	}
}

func TestOneFaceAskedForIsTheOnlyOneTried(t *testing.T) {
	why := errors.New("no gio")
	fuse, dav := &fakeFace{name: FUSE, m: newFake(t, false)}, &fakeFace{name: DAV, err: why}
	_, _, err := attach(context.Background(), DAV, Order("linux"), []Face{fuse, dav}, Request{})
	if !errors.Is(err, ErrNone) || !errors.Is(err, why) || fuse.asked != 0 {
		t.Errorf("%v, fuse asked %d times", err, fuse.asked)
	}
	if _, _, err = attach(context.Background(), SMB, Order("linux"), []Face{dav}, Request{}); !errors.Is(err, ErrNone) {
		t.Error(err)
	}
	if _, _, err = attach(context.Background(), "webdav", Order("linux"), []Face{dav}, Request{}); err == nil || errors.Is(err, ErrNone) {
		t.Error(err)
	}
}

func short(t *testing.T) {
	was := trialWithin
	trialWithin = time.Second
	t.Cleanup(func() { trialWithin = was })
}
