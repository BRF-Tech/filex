package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

// What a mount could not save (task #632). A program is told "saved" when the
// mount has the bytes, and the vault may still not get them: the server refuses
// them (no room, no permission, a storage made read-only), the write lock is
// lost, the server is gone when the mount stops. They used to be deleted with
// the spool, after "Saved, locked and unmounted."
//
//   - A refusal that will not pass by itself stops every further change with
//     its reason, so the next save of the same person fails where they see it.
//     It is tried again every 30 seconds.
//   - Whatever is given up is written to this computer first, as a small vault
//     of its own under the same key file: encrypted on the disk like the spool
//     is, and opened by `filex decrypt` with the vault's password.
//   - The closing message, and the command's status, say what happened.

// vaultRefusedEvery is how often a refused commit is tried again.
const vaultRefusedEvery = 30 * time.Second

// lastingRefusal reports whether the server said no to a commit in a way that
// asking again a second later does not change. A lost lock and a newer
// generation are not refusals: they end the write session (lost).
func lastingRefusal(err error) bool {
	if _, lost := lostReason(err); lost || cliclient.IsVaultCode(err, cliclient.VaultCodeGeneration) {
		return false
	}
	var status int
	var ve *cliclient.VaultError
	var ae *cliclient.APIError
	switch {
	case errors.As(err, &ve):
		status = ve.Status
	case errors.As(err, &ae):
		status = ae.Status
	}
	switch status {
	case http.StatusRequestTimeout, http.StatusLocked, http.StatusTooEarly, http.StatusTooManyRequests:
		return false
	case http.StatusInsufficientStorage:
		return true
	}
	return status >= 400 && status < 500
}

// refusedCommit keeps err as the reason no more changes are taken, and says it
// once.
func (m *vaultMount) refusedCommit(err error) {
	why := "the server refuses what was saved last (" + err.Error() + ")"
	m.mu.Lock()
	known := m.refused == why
	m.refused, m.refusedAt = why, m.cfg.Now()
	var waiting []string
	for _, op := range m.ops {
		waiting = append(waiting, op.String())
	}
	m.mu.Unlock()
	if !known {
		m.logf("Not saved yet: %s. Until it is, this vault takes no further changes; it is tried again every %d seconds. Waiting: %s",
			why, int(vaultRefusedEvery.Seconds()), strings.Join(waiting, "; "))
		m.tell("server.vault_mount.not_saved_yet", nil)
	}
}

func (m *vaultMount) refusedReason() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.refused
}

// tell shows a notice on the desktop. A program behind GNOME's gio is told
// that a save went well whatever the server says, and Windows' client saves
// after the program has closed the file, so the terminal alone is not enough
// (task #659). No file is named: a notice shows on a locked screen too.
func (m *vaultMount) tell(key string, vars srvtext.Vars) {
	if m.cfg.Tell == nil {
		return
	}
	title := srvtext.Text(m.cfg.Lang, "server.vault_mount.notice_title", srvtext.Vars{"vault": m.s.name})
	m.cfg.Tell(title, srvtext.Text(m.cfg.Lang, key, vars))
}

// unsavedFile is one written file the vault did not get.
type unsavedFile struct {
	path  string
	mtime int64
	spool *vaultSpool
}

// vaultUnsaved is what a write session leaves behind when it ends.
type vaultUnsaved struct {
	changes []string      // every pending change, for the message
	files   []unsavedFile // the complete files, under the names they had last
	open    []string      // files still being written: not complete, not kept
	spools  []*vaultSpool
}

// takeUnsavedLocked empties the pending changes and hands over what they held.
// Files still being written are cut off: their next write, and their closing,
// fail.
func (m *vaultMount) takeUnsavedLocked() vaultUnsaved {
	var u vaultUnsaved
	pending := map[*vaultSpool]bool{}
	for _, op := range m.ops {
		u.changes = append(u.changes, op.String())
		if op.spool == nil {
			continue
		}
		op.spool.lost = true
		if op.spool.closed {
			pending[op.spool] = true
			u.spools = append(u.spools, op.spool)
		} else {
			u.open = append(u.open, op.path)
		}
	}
	_ = m.view.Walk(func(n *e2edecrypt.VaultNode, _ int) error {
		if sp, ok := n.Local.(*vaultSpool); ok && pending[sp] {
			u.files = append(u.files, unsavedFile{path: n.Path(), mtime: n.MTime, spool: sp})
		}
		return nil
	})
	m.ops, m.firstPending, m.refused = nil, time.Time{}, ""
	return u
}

// reportUnsaved keeps u on this computer, says so, and drops its spools.
func (m *vaultMount) reportUnsaved(u vaultUnsaved) {
	if len(u.changes) == 0 {
		return
	}
	m.mu.Lock()
	m.left = true
	m.mu.Unlock()
	m.logf("Not saved: %s", strings.Join(u.changes, "; "))
	if len(u.files) > 0 {
		if dir, err := m.keepUnsaved(u.files); err != nil {
			m.logf("The files could not be kept on this computer either: %v", err)
			m.tell("server.vault_mount.not_saved", nil)
		} else {
			m.logf("The %d file(s) in it are kept on this computer, encrypted, in\n  %s\nOpen them with the vault's password: filex decrypt \"%s\"", len(u.files), dir, dir)
			m.tell("server.vault_mount.kept", srvtext.Vars{"file": dir})
		}
	}
	if len(u.open) > 0 {
		m.logf("Still being written, so not kept: %s", strings.Join(u.open, "; "))
	}
	for _, sp := range u.spools {
		sp.Discard()
	}
}

// keepUnsaved writes files as a vault of one generation, with the vault's own
// key file, into a new folder of the person's, and answers the folder.
func (m *vaultMount) keepUnsaved(files []unsavedFile) (dir string, err error) {
	if len(m.s.marker) == 0 {
		return "", errors.New("the vault's key file is not known")
	}
	root := filepath.Join(os.TempDir(), "filex-unsaved")
	if home, herr := os.UserHomeDir(); herr == nil {
		root = filepath.Join(home, ".filex", "unsaved")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	dir, err = os.MkdirTemp(root, time.Now().Format("2006-01-02 150405 ")+localName(m.s.name)+" ")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	put := func(rel string, b []byte) error {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		return os.WriteFile(p, b, 0o600)
	}
	if err = put(e2e.MarkerName, m.s.marker); err != nil {
		return "", err
	}
	w, err := e2edecrypt.NewVaultWriter(e2edecrypt.VaultWriterConfig{
		Keys: m.s.keys, PackLog2: m.s.info.PackLog2,
		Sink: func(_ context.Context, id [16]byte, pack []byte) error { return put(e2e.VaultPackPath(id), pack) },
	})
	if err != nil {
		return "", err
	}
	ctx := context.Background()
	made := map[string]bool{".": true}
	var mkdir func(p string, mtime int64) error
	mkdir = func(p string, mtime int64) error {
		if made[p] {
			return nil
		}
		if err := mkdir(path.Dir(p), mtime); err != nil {
			return err
		}
		made[p] = true
		return w.Mkdir(p, mtime)
	}
	for _, f := range files {
		if err = mkdir(path.Dir(f.path), f.mtime); err != nil {
			return "", err
		}
		size := f.spool.Size()
		if _, err = w.Write(ctx, f.path, f.mtime, io.NewSectionReader(f.spool, 0, size), size); err != nil {
			return "", fmt.Errorf("%s: %w", f.path, err)
		}
	}
	c, err := w.Commit(ctx)
	if err != nil {
		return "", err
	}
	return dir, put(e2e.VaultIndexPath(c.Index.Generation), c.File)
}

// localName is name as part of a folder name on any system.
func localName(name string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
}
