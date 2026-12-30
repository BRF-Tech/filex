package e2eview

import (
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
)

// Secret opens a folder: its password, or its recovery key. The operator's
// escrow key is not one, as in `filex decrypt` (e2edecrypt, marker.go).
type Secret struct {
	Password    string
	RecoveryKey string
}

// Folder is one unlocked encrypted folder. Its keys are in memory only, until
// Lock.
type Folder struct {
	names  names
	sealed *e2edecrypt.NameKey // level 2, else nil
	marker []byte              // its key file, as it was opened

	mu   sync.Mutex
	keys *e2edecrypt.Keys // nil: locked
	// ver is the version marker was last seen as. old: the folder's key is not
	// this one any more. next is this folder unlocked again, or with the key
	// file of a later day.
	ver  cliclient.FileVersion
	old  bool
	next *Folder
	// ask: something happened to the key file, by an event.
	ask bool
}

// now is the folder as it was last unlocked.
func (f *Folder) now() *Folder {
	for {
		f.mu.Lock()
		next := f.next
		f.mu.Unlock()
		if next == nil {
			return f
		}
		f = next
	}
}

// become has next take the folder's place, for whoever still has this one.
func (f *Folder) become(next *Folder) {
	f.mu.Lock()
	f.next = next
	f.mu.Unlock()
	f.lock()
}

func (f *Folder) locked() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.keys == nil
}

func (f *Folder) outdated() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.old
}

// asks reports, once, that the key file should be looked at.
func (f *Folder) asks() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	was := f.ask
	f.ask = false
	return was
}

func (f *Folder) outdate() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.old = true
}

// Open opens a folder by its key file, .filex-e2e.json, and a secret. The
// errors are e2edecrypt's (ErrWrongPassword, ErrWrongRecoveryKey, ErrNotMarker,
// *UnsupportedError) and ErrVault. It is used through a View (Unlock).
func Open(marker []byte, s Secret) (*Folder, error) {
	m, err := e2edecrypt.ParseMarker(marker)
	if err != nil {
		return nil, err
	}
	if m.IsVault() {
		return nil, ErrVault
	}
	var keys *e2edecrypt.Keys
	if s.RecoveryKey != "" {
		keys, err = m.UnlockRecoveryKey(s.RecoveryKey)
	} else {
		keys, err = m.UnlockPassword(s.Password)
	}
	if err != nil {
		return nil, err
	}
	return &Folder{sealed: keys.Names, marker: slices.Clone(marker), keys: keys}, nil
}

// use makes the folder one of a view's.
func (f *Folder) use(v *View) {
	if f.sealed != nil {
		f.names = newSealedNames(v.srv, f.sealed, v.cfg.GOOS, v.cfg.TempDir)
	} else {
		f.names = plainNames{v.srv, v.cfg.GOOS}
	}
}

// key is a copy of the folder key, and of the previous one of a folder mid
// re-key; the caller clears both. A Lock meanwhile does not pull them away.
func (f *Folder) key(root string) (fmk, previous []byte, err error) {
	f = f.now()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.keys == nil {
		return nil, nil, &LockedError{Root: root}
	}
	return slices.Clone(f.keys.FMK), slices.Clone(f.keys.Previous), nil
}

// seal writes the size bytes of r to w as a file of the folder.
func (f *Folder) seal(root string, w io.Writer, r io.Reader, size int64) error {
	fmk, previous, err := f.key(root)
	if err != nil {
		return err
	}
	defer clear(fmk)
	clear(previous)
	return e2edecrypt.EncryptFile(w, r, size, fmk, nil)
}

// id is the id of the folder key, "" for one that is locked.
func (f *Folder) id() string {
	fmk, previous, err := f.key("")
	if err != nil {
		return ""
	}
	defer clear(fmk)
	clear(previous)
	id, _ := e2edecrypt.KeyID(fmk)
	return id
}

func (f *Folder) lock() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.keys != nil {
		clear(f.keys.FMK)
		clear(f.keys.Previous)
		f.keys = nil
	}
}

// within reports whether p is root or lies in it.
func within(root, p cliclient.RemotePath) bool {
	return root.Adapter == p.Adapter && (root.Rel == "" || p.Rel == root.Rel || strings.HasPrefix(p.Rel, root.Rel+"/"))
}

// moved is p after from became to.
func moved(p, from, to cliclient.RemotePath) cliclient.RemotePath {
	return to.Join(strings.TrimPrefix(p.Rel, from.Rel))
}
