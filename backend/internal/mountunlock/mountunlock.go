// Package mountunlock is what `filex mount` does with end-to-end encrypted
// folders: it puts a view that decrypts (internal/e2eview) between the mount
// (internal/mountfs) and the server, and is where whoever asks the person for a
// password, a command or a window, has a folder unlocked and locked again.
//
// A key is in this process's memory from Unlock to Lock or Close, and nowhere
// else. There is nothing that remembers a password.
//
// ⚠ It reaches the keys, so nothing the server is made of may import it
// (internal/e2edecrypt/imports_test.go).
package mountunlock

import (
	"context"
	"io"
	"slices"
	"strings"

	"github.com/brf-tech/filex/backend/internal/e2eview"
	"github.com/brf-tech/filex/backend/internal/mountfs"
)

// Secret opens a folder: its password, or its recovery key.
type Secret = e2eview.Secret

// The errors of Unlock, for a caller that says them in its own words. A wrong
// password is e2edecrypt.ErrWrongPassword, a wrong recovery key
// ErrWrongRecoveryKey.
var (
	ErrNotEncrypted = e2eview.ErrNotEncryptedFolder
	ErrVault        = e2eview.ErrVault
	ErrUnknown      = e2eview.ErrUnknown
)

// Folders are the encrypted folders of one mount.
type Folders struct {
	view *e2eview.View
	fs   *mountfs.FS
	live *live
}

// Of puts the view into cfg, whose Client and SpoolDir are set. Every folder is
// locked. raw shows them as the server holds them instead (e2eview.Config).
// Mounted has to follow.
func Of(cfg *mountfs.Config, raw bool) *Folders {
	v := e2eview.New(cfg.Client, e2eview.Config{TempDir: cfg.SpoolDir, EncryptedRaw: raw})
	f := &Folders{view: v}
	f.live = newLive(f)
	cfg.Client = client{v, f.live}
	cfg.Did = f.live.did
	cfg.Sealed = func(remote string) mountfs.Sealed {
		if s := v.Sealed(remote); s != nil {
			return s
		}
		return nil // and not a nil in an interface
	}
	cfg.ReadKept = func(dir, password, recoveryKey string, w io.Writer) error {
		return e2eview.ReadKept(dir, Secret{Password: password, RecoveryKey: recoveryKey}, w)
	}
	return f
}

// Shown has shown answer whether what the Config's Notice was told is in front
// of the person: whoever asks them to edit a file together is told so only
// then. Without it every notice counts as shown. Set it before the mount
// follows the server.
func (f *Folders) Shown(shown func() bool) { f.live.shown = shown }

// Mounted is told the file system that was made of the Config.
func (f *Folders) Mounted(fs *mountfs.FS) { f.fs = fs }

// Unlock opens the encrypted folder that remote is, or lies in, and answers its
// path on the server. It is unlocked for as long as the mount is up. What was
// waiting to be saved in it is saved then; unsaved says what could not be, and
// goes on waiting.
//
// A folder whose password was changed elsewhere is unlocked again the same way.
func (f *Folders) Unlock(ctx context.Context, remote string, s Secret) (root string, unsaved, err error) {
	if root, err = f.view.Unlock(ctx, remote, s); err != nil {
		return "", nil, err
	}
	f.live.sync()
	if f.fs != nil {
		unsaved = f.fs.UnlockedFolder(ctx, root)
	}
	return root, unsaved, nil
}

// Lock forgets the keys of the folder at root (Unlock's answer). What was
// written in it is saved first. *mountfs.BusyError: these files are open for
// writing, and nothing was locked.
func (f *Folders) Lock(ctx context.Context, root string) error {
	lock := func() {
		f.view.Lock(root)
		f.live.sync()
	}
	if f.fs == nil {
		lock()
		return nil
	}
	return f.fs.LockFolder(ctx, root, lock)
}

// State is what a folder is in this mount.
type State string

const (
	Locked     State = "locked"
	Unlocked   State = "unlocked"
	KeyChanged State = "key_changed" // needs its new password
)

// Folder is one encrypted folder.
type Folder struct {
	Root  string `json:"root"`
	State State  `json:"state"`
}

// List is the encrypted folders that have been met in this mount, by path. One
// nobody has come across yet is not in it.
func (f *Folders) List() []Folder {
	names := map[e2eview.State]State{e2eview.Locked: Locked, e2eview.Unlocked: Unlocked, e2eview.KeyChanged: KeyChanged}
	out := []Folder{}
	for root, st := range f.view.States() {
		out = append(out, Folder{Root: root, State: names[st]})
	}
	slices.SortFunc(out, func(a, b Folder) int { return strings.Compare(a.Root, b.Root) })
	return out
}

// Place is where a path of the mount is on the server.
type Place struct {
	Stored string // with encrypted names, not the path the person sees
	Root   string // of the encrypted folder it is in, "" for none
	State  State
}

// Where answers it for the remote path as the person sees it.
func (f *Folders) Where(ctx context.Context, remote string) (Place, error) {
	stored, root, err := f.view.Where(ctx, remote)
	p := Place{Stored: stored, Root: root}
	if err != nil || root == "" {
		return p, err
	}
	p.State = Locked
	for _, one := range f.List() {
		if one.Root == root {
			p.State = one.State
		}
	}
	return p, nil
}

// Close ends it after the unmount: what is still not saved stays on this
// computer encrypted, and every key is forgotten.
func (f *Folders) Close() {
	f.live.close()
	if f.fs != nil {
		f.fs.Shut()
	}
	f.view.Close()
}
