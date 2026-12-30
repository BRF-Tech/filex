// Package mountvia attaches one mountfs.FS to this computer in whichever way
// works here: through a file system driver (fuse), or as a network drive the
// system connects to a server on this same computer (smb, dav).
//
// A Face is one such way. It translates, and decides nothing: what a save, a
// lock or a conflict means is mountfs's alone, so that a document behaves the
// same whichever face carries it (internal/mountfs/mounttest holds them to
// it).
package mountvia

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/oslitter"
	"github.com/brf-tech/filex/backend/internal/osmount"
)

// The faces, as `filex mount --via` names them.
const (
	Auto = "auto"
	FUSE = "fuse" // WinFsp on Windows
	SMB  = "smb"
	DAV  = "dav"
)

// Order is what Auto tries on goos, the best first. fuse is not in it on
// macOS: there is no driver filex may bring (internal/mountfs/fuse_other.go).
func Order(goos string) []string {
	switch goos {
	case "windows":
		return []string{FUSE, SMB, DAV}
	case "darwin":
		return []string{SMB, DAV}
	case "linux":
		return []string{FUSE, DAV}
	}
	return []string{DAV}
}

// Face is one way to attach a drive.
type Face interface {
	// Name is FUSE, SMB or DAV.
	Name() string
	// Attach serves req.FS and has the system attach it. Whatever goes wrong
	// is an error, with nothing left behind: the next face is tried then. It
	// must not go on by itself where it is not sure that the drive is this
	// server.
	Attach(ctx context.Context, req Request) (Mount, error)
}

// Request is the drive to attach.
type Request struct {
	FS *mountfs.FS
	// Mountpoint is a drive letter or a folder; "" is the face's choice: the
	// first free letter, or ~/filex-drives/<Label>.
	Mountpoint string
	// Label is the drive's name for the person.
	Label string
	// Lang is the person's language, for what Say is told.
	Lang  string
	Debug bool
	// Say tells the person something. Never nil once it is in a Face.
	Say func(Notice)
}

// Notice is something the person should see: the window prints Text, and the
// desktop app shows it with a button for each of Actions.
type Notice = mountfs.Notice

// Kinds and actions of the faces' own notices, beside those of mountfs.
const (
	// KindTooLarge: the system will not open this file on this drive.
	KindTooLarge mountfs.NoticeKind = "file_too_large"

	ActionOpenInFilex mountfs.NoticeAction = "open_in_filex"
	ActionRaiseLimit  mountfs.NoticeAction = "raise_limit"
)

// Mount is an attached drive.
type Mount interface {
	// Path is the folder programs open files in ("Z:\", "/home/a/filex-drives/docs"),
	// "" where there is none (GNOME without its FUSE helper).
	Path() string
	// Where names the place for the person.
	Where() string
	// LeavesCopies reports whether the system keeps readable copies of files
	// on this computer's disk after they are closed. Whoever asks for the
	// password of an encrypted folder has to say so.
	LeavesCopies() bool
	// Litter is where the drive's own files of the system are (mountfs.FS's).
	// The drive is tried out through it; nil: it is not.
	Litter() *oslitter.Store
	// Left is what the system would keep of the drive if this process went
	// without a word (osmount.Guard).
	Left() osmount.Attachment
	// Wait returns when the drive is gone, whoever detached it.
	Wait()
	// Unmount detaches it and waits for what is still being saved.
	Unmount() error
}

// Skipped is a face that did not work here, and why.
type Skipped struct {
	Via string
	Why error
}

// Chosen is how a drive came to be attached.
type Chosen struct {
	Via     string
	Skipped []Skipped
}

// ErrNone is Attach's error when no face worked.
var ErrNone = errors.New("the drive could not be attached")

const attachWithin = 2 * time.Minute

// trialWithin is how long one step of the trial may take (tests shorten it).
var trialWithin = 20 * time.Second

// Attach attaches req.FS via one face, or via the first of Order that works.
func Attach(ctx context.Context, via string, faces []Face, req Request) (Mount, Chosen, error) {
	return attach(ctx, via, Order(runtime.GOOS), faces, req)
}

func attach(ctx context.Context, via string, order []string, faces []Face, req Request) (Mount, Chosen, error) {
	if req.Say == nil {
		req.Say = func(Notice) {}
	}
	switch via {
	case "", Auto:
	case FUSE, SMB, DAV:
		order = []string{via}
	default:
		return nil, Chosen{}, fmt.Errorf("--via %s: it is auto, fuse, smb or dav", via)
	}
	var c Chosen
	if osmount.IsDriveLetter(req.Mountpoint) {
		if _, err := os.Stat(req.Mountpoint + `\`); err == nil {
			return nil, c, fmt.Errorf("drive %s: %w - pick a free letter", req.Mountpoint, osmount.ErrInUse)
		}
	}
	for _, name := range order {
		var face Face
		for _, f := range faces {
			if f.Name() == name {
				face = f
			}
		}
		if face == nil {
			if len(order) == 1 {
				return nil, c, fmt.Errorf("%w: this filex has no --via %s", ErrNone, name)
			}
			continue
		}
		m, err := one(ctx, face, req)
		if err == nil {
			c.Via = name
			return m, c, nil
		}
		c.Skipped = append(c.Skipped, Skipped{name, err})
		if ctx.Err() != nil {
			return nil, c, ctx.Err()
		}
	}
	why := make([]string, 0, len(c.Skipped))
	errs := []error{ErrNone}
	for _, s := range c.Skipped {
		why = append(why, "\n  "+s.Via+": "+s.Why.Error())
		errs = append(errs, s.Why)
	}
	return nil, c, &noneError{text: ErrNone.Error() + ":" + strings.Join(why, ""), errs: errs}
}

type noneError struct {
	text string
	errs []error
}

func (e *noneError) Error() string   { return e.text }
func (e *noneError) Unwrap() []error { return e.errs }

// one attaches through face and tries the drive out.
func one(ctx context.Context, face Face, req Request) (Mount, error) {
	ctx, cancel := context.WithTimeout(ctx, attachWithin)
	defer cancel()
	m, err := face.Attach(ctx, req)
	if err != nil {
		return nil, err
	}
	tried := make(chan error, 1)
	go func() { tried <- tryOut(ctx, m, req.FS != nil && req.FS.ReadOnly()) }()
	select {
	case err = <-tried:
	case <-ctx.Done():
		err = ctx.Err()
	case <-time.After(3 * trialWithin):
		err = errors.New("the drive does not answer")
	}
	if err != nil {
		if uerr := m.Unmount(); uerr != nil {
			err = fmt.Errorf("%w (and detaching it: %v)", err, uerr)
		}
		return nil, err
	}
	return m, nil
}

// tryOut reads a small file through the drive that only this server has, and
// writes another that this server must then have. Neither goes to the filex
// server.
//
// ⚠⚠ That is not a formality. With EnableAlternativePorts off, Windows
// answers a request for another port by connecting to 445 - to whatever
// server that is - without an error (measured, filex-windows-lab run
// 52079799376).
func tryOut(ctx context.Context, m Mount, readOnly bool) error {
	s, dir := m.Litter(), m.Path()
	if s == nil || dir == "" {
		return nil
	}
	mark := make([]byte, 24)
	if _, err := rand.Read(mark); err != nil {
		return err
	}
	name := oslitter.TrialPrefix + hex.EncodeToString(mark[:6])
	content := []byte(hex.EncodeToString(mark[6:]))
	in, out := "/"+name+"-r", "/"+name+"-w"
	defer s.Remove(in)
	defer s.Remove(out)
	if _, err := s.Create(in, true).Write(content); err != nil {
		return err
	}
	err := eventually(ctx, func() error {
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(in)))
		if err == nil && !bytes.Equal(got, content) {
			err = errors.New("it reads something else")
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("a file could not be read through the drive: %w", err)
	}
	if readOnly {
		return nil
	}
	at := filepath.Join(dir, filepath.FromSlash(out))
	err = eventually(ctx, func() error {
		if err := os.WriteFile(at, content, 0o600); err != nil {
			return err
		}
		if got, _ := s.Read(out); !bytes.Equal(got, content) {
			return errors.New("it did not arrive")
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("a file could not be written through the drive: %w", err)
	}
	_ = os.Remove(at)
	return nil
}

func eventually(ctx context.Context, f func() error) error {
	end := time.Now().Add(trialWithin)
	for {
		err := f()
		if err == nil || time.Now().After(end) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(250 * time.Millisecond):
		}
	}
}
