package mountctl

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountunlock"
	"github.com/brf-tech/filex/backend/internal/namefold"
)

// Drive is a mounted drive, as this package is asked about it.
type Drive struct {
	FS      *mountfs.FS
	Folders *mountunlock.Folders
	Info    Info
	// Detach ends the mount and answers once the drive is gone.
	Detach func() error

	// turning: a folder is unlocked or locked by one at a time.
	turning sync.Mutex
}

func (d *Drive) status() Status {
	s := Status{Protocol: Protocol, Info: d.Info, Folders: []Folder{}, Waiting: d.FS.Waiting(), Uploads: d.FS.Uploads()}
	s.Pending = pending(s.Uploads)
	for _, l := range d.FS.Left(context.Background(), false) {
		if l.Problem != mountfs.ProblemAccount && l.Problem != mountfs.ProblemUnreadable {
			s.Left++
		}
	}
	s.Settled = len(s.Uploads) == 0 && s.Left == 0
	for _, f := range d.Folders.List() {
		at := d.FS.FolderAt(f.Root)
		s.Folders = append(s.Folders, Folder{Folder: f, Path: at, File: d.file(at)})
	}
	if s.Waiting == nil {
		s.Waiting = []string{}
	}
	return s
}

func pending(uploads []mountfs.Upload) (n int64) {
	for _, u := range uploads {
		n += u.Size - u.Sent
	}
	return n
}

// file is the mount's path p as programs open it.
func (d *Drive) file(p string) string {
	if d.Info.Path == "" || p == "" {
		return ""
	}
	return filepath.Join(d.Info.Path, filepath.FromSlash(p))
}

func (d *Drive) unlock(ctx context.Context, folder string, s mountunlock.Secret) (Unlocked, error) {
	d.turning.Lock()
	defer d.turning.Unlock()
	if s == (mountunlock.Secret{}) {
		return Unlocked{}, &Error{Code: CodeWrongPassword, Message: "no password was given"}
	}
	root, unsaved, err := d.Folders.Unlock(ctx, folder, s)
	if err != nil {
		return Unlocked{}, err
	}
	u := Unlocked{Root: root}
	if unsaved != nil {
		u.Unsaved = unsaved.Error()
	}
	return u, nil
}

func (d *Drive) lock(ctx context.Context, folder string) (Unlocked, error) {
	d.turning.Lock()
	defer d.turning.Unlock()
	root := ""
	if at, err := cliclient.ParseRemotePath(folder); err == nil {
		for _, f := range d.Folders.List() {
			if f.State != mountunlock.Locked && inside(at.String(), f.Root) {
				root = f.Root
			}
		}
	}
	if root == "" {
		return Unlocked{}, &Error{Code: CodeNotEncrypted, Message: folder + " is not unlocked on this drive"}
	}
	return Unlocked{Root: root}, d.Folders.Lock(ctx, root)
}

// inside: the remote path p is dir, or lies in it.
func inside(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

func (d *Drive) unmount(force bool) error {
	if force {
		return d.Detach()
	}
	if open := d.FS.StillWriting("/"); len(open) > 0 {
		return &mountfs.BusyError{Paths: open}
	}
	return d.Detach()
}

// resolve says what the file at a path of this computer is on the server.
func (d *Drive) resolve(ctx context.Context, file string) (Place, error) {
	parts, ok := within(d.Info.Path, file, runtime.GOOS)
	if !ok {
		return Place{}, &Error{Code: CodeOutside, Message: file + " is not on this drive"}
	}
	p, st, err := d.find(ctx, parts)
	if err != nil {
		return Place{}, err
	}
	out := Place{Path: p, Remote: d.FS.Remote(p), Dir: st.IsDir, Writing: len(d.FS.OpenForWriting(p)) > 0 && !st.IsDir}
	if out.Remote == "" { // the list of storages
		return out, nil
	}
	at, err := d.Folders.Where(ctx, out.Remote)
	if err != nil {
		return Place{}, err
	}
	out.Stored, out.Root, out.State, out.Encrypted = at.Stored, at.Root, at.State, at.Root != ""
	return out, nil
}

// find is the file the system means by a path: it may write a name in other
// letters than the server has (Windows, macOS), or in other code points (macOS
// takes an "ö" apart).
func (d *Drive) find(ctx context.Context, parts []string) (string, *cliclient.Stat, error) {
	at := "/" + strings.Join(parts, "/")
	st, err := d.FS.Stat(ctx, at)
	if err == nil || mountfs.Classify(err) != mountfs.ErrNotFound {
		return at, st, err
	}
	at = "/"
	for _, name := range parts {
		list, lerr := d.FS.ReadDir(ctx, at)
		if lerr != nil {
			return "", nil, lerr
		}
		found := ""
		st = nil
		for _, one := range list {
			if one.Name == name {
				found, st = one.Name, one
				break
			}
			if found == "" && same(one.Name, name, runtime.GOOS) {
				found, st = one.Name, one
			}
		}
		if st == nil {
			return "", nil, err
		}
		at = strings.TrimSuffix(at, "/") + "/" + found
	}
	return at, st, nil
}

// same: goos takes the two names for one.
func same(a, b, goos string) bool {
	if goos == "linux" {
		return a == b
	}
	return namefold.String(a) == namefold.String(b)
}

// within is the way from the folder root to file, both paths of a goos
// computer; false when file is not in it.
func within(root, file, goos string) ([]string, bool) {
	split := func(p string) []string {
		if goos == "windows" {
			p = strings.ReplaceAll(p, "/", `\`)
			// The long form of the same path.
			if rest, ok := strings.CutPrefix(p, `\\?\UNC\`); ok {
				p = `\\` + rest
			} else {
				p = strings.TrimPrefix(p, `\\?\`)
			}
			p = strings.ReplaceAll(p, `\`, "/")
		}
		var out []string
		for _, s := range strings.Split(p, "/") {
			if s != "" && s != "." {
				out = append(out, s)
			}
		}
		return out
	}
	top, all := split(root), split(file)
	if root == "" || len(all) < len(top) {
		return nil, false
	}
	for i, s := range top {
		if !same(s, all[i], goos) {
			return nil, false
		}
	}
	for _, s := range all {
		if s == ".." {
			return nil, false
		}
	}
	return all[len(top):], true
}

// Refusal is err as it goes over the channel.
func Refusal(err error) *Error {
	var e *Error
	var busy *mountfs.BusyError
	var kept *mountfs.RecoverError
	code := CodeFailed
	switch {
	case errors.As(err, &e):
		return e
	case errors.As(err, &kept):
		return &Error{Code: kept.Code, Message: kept.Message, Folder: kept.Folder}
	case errors.As(err, &busy):
		return &Error{Code: CodeBusy, Message: err.Error(), Paths: busy.Paths}
	case errors.Is(err, e2edecrypt.ErrWrongPassword):
		return &Error{Code: CodeWrongPassword, Message: "wrong password"}
	case errors.Is(err, e2edecrypt.ErrWrongRecoveryKey):
		return &Error{Code: CodeWrongRecoveryKey, Message: "wrong recovery key, or the folder has none"}
	case errors.Is(err, mountunlock.ErrNotEncrypted):
		code = CodeNotEncrypted
	case errors.Is(err, mountunlock.ErrVault):
		code = CodeVault
	case errors.Is(err, mountunlock.ErrUnknown):
		code = CodeUnknown
	case cliclient.IsUnauthorized(err):
		code = CodeAuth
	case errors.Is(err, os.ErrNotExist) || mountfs.Classify(err) == mountfs.ErrNotFound:
		code = CodeNotFound
	}
	return &Error{Code: code, Message: err.Error()}
}
