// Package e2eview shows a filex server's encrypted folders in the clear to the
// programs of the person who unlocked them, on that person's computer.
//
// It stands between what talks to programs (`filex mount`: mountfs) and what
// talks to the server (cliclient), and has the same calls as cliclient, so
// neither knows it is there: a listing, a version, a part of a file, an upload,
// a move. Everything outside an unlocked folder goes through as it is.
//
// The rules (docs/E2E-ENCRYPTION.md has the format, which this does not touch):
//
//   - The server is asked about the encrypted file and programs are told about
//     its content, and those are two lengths. Both travel in one value
//     (cliclient.FileVersion.Stored).
//   - No byte is handed over that has not been authenticated.
//   - No content is written to this computer's disk unencrypted, by this layer.
//   - Nothing is written where it is not known whether the folder is encrypted.
//
// ⚠ It holds keys, so nothing the server is made of may import it
// (e2edecrypt/imports_test.go).
package e2eview

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
)

// Server is what a View stands in front of, and what it is.
type Server = cliclient.Server

var _ Server = (*View)(nil)

// Config is how a View behaves.
type Config struct {
	// TempDir is where encrypted files are put on their way, and the encrypted
	// copy of one being read. Empty: the system's.
	TempDir string
	// KeepBytes is how much of the latter is kept. 0: 1 GiB.
	KeepBytes int64
	// EncryptedRaw shows folders that are not unlocked as the server holds
	// them, key file and all, for somebody who backs them up encrypted.
	// Otherwise their files are listed and not opened (LockedError).
	EncryptedRaw bool
	// GOOS is the system whose names the programs use (localname), for the
	// tests of the other two. Empty: this one.
	GOOS string
}

// View is a Server whose unlocked folders are in the clear.
type View struct {
	srv Server
	cfg Config

	mu sync.Mutex
	// folders is what is unlocked and locked the other encrypted folders met,
	// both by their root's path.
	folders map[string]*Folder
	locked  map[string]bool
	// dirs is what a listing said of a folder: the encrypted folder it is in.
	dirs  map[string]dirState
	heads map[string]knownHead
	whole *wholes
	// watched is the roots of a stream by where they are on the server (Watch).
	watched map[string]string
}

type dirState struct {
	root string // "" for none
	at   time.Time
}

// trustDir is how long a listing's word on whether a folder is encrypted is
// enough to write by.
const trustDir = 30 * time.Second

// New is a view of srv with nothing unlocked.
func New(srv Server, cfg Config) *View {
	if cfg.KeepBytes <= 0 {
		cfg.KeepBytes = 1 << 30
	}
	if cfg.GOOS == "" {
		cfg.GOOS = runtime.GOOS
	}
	return &View{srv: srv, cfg: cfg,
		folders: map[string]*Folder{}, locked: map[string]bool{},
		dirs: map[string]dirState{}, heads: map[string]knownHead{}, watched: map[string]string{},
		whole: newWholes(cfg.TempDir, cfg.KeepBytes),
	}
}

// Close locks every folder and removes what is on this computer's disk.
func (v *View) Close() {
	for _, root := range v.Unlocked() {
		v.Lock(root)
	}
	v.whole.drop(nil)
}

// Unlock opens the encrypted folder that remote is, or lies in, and answers
// its root's path. The errors are Open's, ErrNotEncryptedFolder, ErrUnknown and
// the server's.
func (v *View) Unlock(ctx context.Context, remote string, s Secret) (string, error) {
	res, err := v.srv.List(ctx, remote)
	if err != nil {
		return "", err
	}
	if res.E2ERoot == "" {
		if res.E2EUnknown {
			return "", ErrUnknown
		}
		return "", ErrNotEncryptedFolder
	}
	root, err := cliclient.ParseRemotePath(res.E2ERoot)
	if err != nil {
		return "", err
	}
	ver, marker, err := v.keyFile(ctx, root)
	if err != nil {
		return "", err
	}
	f, err := Open(marker, s)
	if err != nil {
		return "", err
	}
	f.ver = ver
	v.mu.Lock()
	was := v.put(root.String(), f)
	delete(v.locked, root.String())
	v.mu.Unlock()
	v.forget(was)
	return root.String(), nil
}

// put makes f the unlocked folder at root, in the place of the one it answers,
// which the caller forgets. The caller holds mu.
func (v *View) put(root string, f *Folder) (was *Folder) {
	f.use(v)
	if was = v.folders[root]; was != nil {
		was.become(f)
	}
	v.folders[root] = f
	return was
}

// Lock forgets the keys of the folder at root (Unlock's answer), and what was
// kept of its files.
func (v *View) Lock(root string) {
	v.mu.Lock()
	f := v.folders[root]
	if f != nil {
		delete(v.folders, root)
		v.locked[root] = true
	}
	v.mu.Unlock()
	if f != nil {
		f.lock()
		v.forget(f)
	}
}

// Unlocked is the roots of the unlocked folders.
func (v *View) Unlocked() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	var out []string
	for root := range v.folders {
		out = append(out, root)
	}
	return out
}

// State is what an encrypted folder is to this view.
type State int

const (
	// Locked: its password was not given.
	Locked State = iota
	// Unlocked: its files are in the clear.
	Unlocked
	// KeyChanged: it was unlocked, and its key has been changed elsewhere
	// since. Nothing is written into it before it is unlocked again.
	KeyChanged
)

// States is every encrypted folder this view has met, by its root's path.
func (v *View) States() map[string]State {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := map[string]State{}
	for root := range v.locked {
		out[root] = Locked
	}
	for root, f := range v.folders {
		if out[root] = Unlocked; f.outdated() {
			out[root] = KeyChanged
		}
	}
	return out
}

// ─────────────────────────── whose folder ───────────────────────────

// place is the encrypted folder a path is in: root is nil for none, and folder
// is nil when it is not unlocked.
type place struct {
	root   *cliclient.RemotePath
	folder *Folder
}

func (p place) same(q place) bool {
	return (p.root == nil) == (q.root == nil) && (p.root == nil || *p.root == *q.root)
}

// refuseLocked is the refusal for a folder that is not unlocked, else nil.
func (v *View) refuseLocked(p place) error {
	if p.root != nil && p.folder == nil && !v.cfg.EncryptedRaw {
		return &LockedError{Root: p.root.String()}
	}
	return nil
}

// known is the place of dir by what has been seen so far.
func (v *View) known(dir cliclient.RemotePath) (place, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.knownNow(dir)
}

func (v *View) knownNow(dir cliclient.RemotePath) (place, bool) {
	for at := dir; ; at = at.Dir() {
		if f := v.folders[at.String()]; f != nil {
			return place{&at, f}, true
		}
		if v.locked[at.String()] {
			return place{root: &at}, true
		}
		if at.IsRoot() {
			break
		}
	}
	_, seen := v.dirs[dir.String()]
	return place{}, seen
}

// at is the place of dir, for reading. A folder nobody has listed yet is asked
// about once; what cannot be learned is left to the call that follows, which
// meets the same obstacle.
func (v *View) at(ctx context.Context, dir cliclient.RemotePath) place {
	p, ok := v.known(dir)
	if !ok {
		if res, err := v.srv.List(ctx, dir.String()); err == nil {
			v.note(dir, res)
			p, _ = v.known(dir)
		}
	}
	return p
}

// note remembers what a listing of dir says about encryption.
func (v *View) note(dir cliclient.RemotePath, res *cliclient.ListResult) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, f := range res.Files {
		if f.Type != "dir" {
			continue
		}
		if !f.E2E {
			delete(v.locked, f.Path)
		} else if v.folders[f.Path] == nil {
			v.locked[f.Path] = true
		}
	}
	if len(v.dirs) >= 4096 {
		clear(v.dirs)
	}
	switch key := dir.String(); {
	case res.E2ERoot != "":
		v.dirs[key] = dirState{res.E2ERoot, time.Now()}
		if v.folders[res.E2ERoot] == nil {
			v.locked[res.E2ERoot] = true
		}
	case res.E2EUnknown:
		delete(v.dirs, key)
	default:
		v.dirs[key] = dirState{"", time.Now()}
		if p, _ := v.knownNow(dir); p.root != nil && p.folder == nil {
			delete(v.locked, p.root.String())
		}
	}
}

// mayWrite is the place of dir, for making something called name in it. It is
// an error when the server has not said, lately, what this view believes.
func (v *View) mayWrite(ctx context.Context, dir cliclient.RemotePath, name string) (place, error) {
	if isKeyFile(name) {
		return place{}, ErrKeyFile
	}
	for asked := false; ; {
		v.mu.Lock()
		st, ok := v.dirs[dir.String()]
		v.mu.Unlock()
		if asked || !ok || time.Since(st.at) > trustDir {
			res, err := v.listed(ctx, dir)
			var gone *cliclient.APIError
			if errors.As(err, &gone) && gone.Status == http.StatusNotFound && !dir.IsRoot() {
				// It is not there yet, so it is what the folder above is.
				dir = dir.Dir()
				continue
			}
			if err != nil {
				return place{}, err
			}
			if res.E2ERoot == "" && res.E2EUnknown {
				return place{}, ErrUnknown
			}
			st.root, asked = res.E2ERoot, true
		}
		p, _ := v.known(dir)
		root := ""
		if p.root != nil {
			root = p.root.String()
		}
		if root != st.root {
			if !asked {
				asked = true // what was heard here is older than the rest
				continue
			}
			return place{}, ErrNotThere
		}
		if err := v.refuseLocked(p); err != nil {
			return p, err
		}
		if p.folder != nil && p.folder.outdated() {
			return p, &KeyChangedError{Root: root}
		}
		return p, nil
	}
}

// MayWrite asks whether something could be written at remote, for a caller that
// wants to know before a program has written all of it. A refusal is a
// fs.ErrPermission. That the server cannot be asked is none for a folder it
// last said is not encrypted: then the upload meets the same.
func (v *View) MayWrite(ctx context.Context, remote string) error {
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil || rp.IsRoot() {
		return err
	}
	_, err = v.mayWrite(ctx, rp.Dir(), rp.Base())
	if err != nil && !errors.Is(err, fs.ErrPermission) {
		if p, seen := v.known(rp.Dir()); seen && p.root == nil {
			return nil
		}
	}
	return err
}

// isKeyFile: the server takes the key file's name in any letter case for one.
func isKeyFile(name string) bool { return strings.EqualFold(name, e2edecrypt.MarkerName) }

// hides reports whether the item is one programs do not see here.
func (v *View) hides(name string) bool { return isKeyFile(name) && !v.cfg.EncryptedRaw }

// item is the place a file or folder lies in, and where that is on the server.
func (v *View) item(ctx context.Context, remote string) (at cliclient.RemotePath, p place, err error) {
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil || rp.IsRoot() {
		return rp, place{}, err
	}
	if v.hides(rp.Base()) {
		return rp, place{}, noSuchFile()
	}
	p = v.at(ctx, rp.Dir())
	if p.folder != nil {
		rp, err = p.folder.names.stored(ctx, *p.root, rp)
	}
	return rp, p, err
}

// Where answers the path remote has on the server, which is another one in a
// folder that encrypts its names, and the encrypted folder it is, or lies in
// ("" for none).
func (v *View) Where(ctx context.Context, remote string) (stored, root string, err error) {
	at, p, err := v.item(ctx, remote)
	if err != nil {
		return "", "", err
	}
	if p.root == nil { // it may be one itself
		p, _ = v.known(at)
	}
	if p.root != nil {
		root = p.root.String()
	}
	return at.String(), root, nil
}

// Key is a copy of the key of the unlocked folder that remote is, or lies in,
// and of the one before it while the folder is changing keys; whoever asks
// clears both. For editing together (internal/coeditclient), which seals what
// it sends itself.
func (v *View) Key(remote string) (key, previous []byte, err error) {
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil {
		return nil, nil, err
	}
	p, _ := v.known(rp)
	switch {
	case p.root == nil:
		return nil, nil, ErrNotEncryptedFolder
	case p.folder == nil:
		return nil, nil, &LockedError{Root: p.root.String()}
	}
	return p.folder.key(p.root.String())
}

// ─────────────────────────── listing ───────────────────────────

// List is a folder's listing. Raw is the server's own answer.
func (v *View) List(ctx context.Context, remote string) (*cliclient.ListResult, error) {
	if remote == "" {
		return v.srv.List(ctx, "")
	}
	dir, err := cliclient.ParseRemotePath(remote)
	if err != nil {
		return nil, err
	}
	res, err := v.listed(ctx, dir)
	if err != nil {
		return nil, err
	}
	if err := v.addKeyFile(ctx, dir, res); err != nil {
		return nil, err
	}
	return res, v.show(ctx, dir, res, true)
}

// addKeyFile puts the key file into the listing of an encrypted folder that is
// shown as the server holds it: the server lists it for nobody.
//
// ⚠ A copy of the folder without it is one that nobody can ever open. When it
// is not known what it is, the listing fails.
func (v *View) addKeyFile(ctx context.Context, dir cliclient.RemotePath, res *cliclient.ListResult) error {
	p, _ := v.known(dir)
	if !v.cfg.EncryptedRaw || p.folder != nil || p.root == nil || *p.root != dir ||
		slices.ContainsFunc(res.Files, func(f cliclient.ListEntry) bool { return isKeyFile(f.Basename) }) {
		return nil
	}
	at := dir.Join(e2edecrypt.MarkerName)
	ver, err := v.srv.Version(ctx, at.String())
	if err != nil {
		return err
	}
	f := cliclient.ListEntry{Path: at.String(), Basename: at.Base(), Type: "file", Extension: "json", Size: ver.Size}
	if !ver.ModTime.IsZero() {
		f.LastModified = ver.ModTime.UnixMilli()
	}
	res.Files = append(res.Files, f)
	return nil
}

// listed is the server's own listing of dir, noted.
func (v *View) listed(ctx context.Context, dir cliclient.RemotePath) (*cliclient.ListResult, error) {
	p, _ := v.known(dir)
	if p.folder != nil && p.folder.asks() {
		p, _ = v.current(ctx, p) // refused where something is written
	}
	for again := false; ; again = true {
		ask, err := dir, error(nil)
		if p.folder != nil {
			ask, err = p.folder.names.stored(ctx, *p.root, dir)
		}
		var res *cliclient.ListResult
		if err == nil {
			res, err = v.srv.List(ctx, ask.String())
		}
		if v.lookAgain(p, err) && !again {
			continue // somebody moved it, or one on the way, since
		}
		if err != nil {
			return nil, err
		}
		v.note(dir, res)
		return res, nil
	}
}

// lookAgain is told how a request for something in p went. When the server does
// not have what was asked for, what is remembered of the names is forgotten.
func (v *View) lookAgain(p place, err error) bool {
	if p.folder == nil || !(notThere(err) || errors.Is(err, cliclient.ErrPreconditionFailed)) {
		return false
	}
	p.folder.names.changed()
	return true
}

// show makes the server's listing of dir the one programs see.
// whole says that it is all of it.
func (v *View) show(ctx context.Context, dir cliclient.RemotePath, res *cliclient.ListResult, whole bool) error {
	p, _ := v.known(dir)
	keep := res.Files[:0]
	for _, f := range res.Files {
		if !v.hides(f.Basename) {
			keep = append(keep, f)
		}
	}
	res.Files = keep
	if p.folder == nil {
		return nil
	}
	for i := range res.Files {
		if f := &res.Files[i]; f.Type != "dir" && !f.Plaintext {
			// By the length, unless its header has been read: a request for
			// each file would make a large folder unusable. Opening one asks.
			if n, ok := v.sizeOf(f.Path, f.Version()); ok {
				f.Size, f.Stored = n, f.Size
			}
		}
	}
	var err error
	res.Files, err = p.folder.names.shown(ctx, *p.root, dir, res.Files, whole)
	return err
}

// ListStats is List as stats.
func (v *View) ListStats(ctx context.Context, remote string) ([]*cliclient.Stat, error) {
	res, err := v.List(ctx, remote)
	if err != nil {
		return nil, err
	}
	return res.Stats(), nil
}

// StatPath is one entry of its folder's listing.
func (v *View) StatPath(ctx context.Context, remote string) (*cliclient.Stat, error) {
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil {
		return nil, err
	}
	if rp.IsRoot() {
		return v.srv.StatPath(ctx, remote)
	}
	list, err := v.ListStats(ctx, rp.Dir().String())
	if err != nil {
		return nil, err
	}
	same := plainNames{}.same
	if p, _ := v.known(rp.Dir()); p.folder != nil {
		same = p.folder.names.same
	}
	for _, st := range list {
		if same(st.Name, rp.Base()) {
			return st, nil
		}
	}
	return nil, noSuchFile()
}

// answered is an upload's answer (cliclient.ListedIn) as programs see it.
func (v *View) answered(ctx context.Context, dir cliclient.RemotePath, raw []byte) []byte {
	var res cliclient.ListResult
	if json.Unmarshal(raw, &res) != nil || len(res.Files) == 0 || v.show(ctx, dir, &res, false) != nil {
		return raw
	}
	out, err := json.Marshal(res)
	if err != nil {
		return raw
	}
	return out
}

// ─────────────────────────── changing ───────────────────────────

// Mkdir makes a folder.
func (v *View) Mkdir(ctx context.Context, remote string) ([]byte, error) {
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil {
		return nil, err
	}
	p, err := v.mayWrite(ctx, rp.Dir(), rp.Base())
	if err != nil {
		return nil, err
	}
	if p.folder == nil {
		return v.srv.Mkdir(ctx, rp.String())
	}
	raw, err := p.folder.names.mkdir(ctx, *p.root, rp)
	if v.lookAgain(p, err); err != nil {
		return nil, err
	}
	return v.answered(ctx, rp.Dir(), raw), nil
}

// changing is item for something that is about to be moved or deleted.
func (v *View) changing(ctx context.Context, remote string) (rp, at cliclient.RemotePath, p place, err error) {
	if rp, err = cliclient.ParseRemotePath(remote); err != nil {
		return
	}
	if isKeyFile(rp.Base()) {
		err = ErrKeyFile
		return
	}
	if at, p, err = v.item(ctx, remote); err == nil {
		err = v.refuseLocked(p)
	}
	return
}

// Remove sends an item to the trash. An encrypted folder that goes is
// forgotten, and so are its keys.
func (v *View) Remove(ctx context.Context, remote string) ([]byte, error) {
	rp, at, p, err := v.changing(ctx, remote)
	if err != nil {
		return nil, err
	}
	raw, err := v.srv.Remove(ctx, at.String())
	if v.lookAgain(p, err); err != nil {
		return raw, err
	}
	v.rebind(rp, nil)
	if p.folder == nil {
		return raw, nil
	}
	p.folder.names.changed(at.Dir())
	return v.answered(ctx, rp.Dir(), raw), nil
}

// RestoreTrash puts an item back. The server knows it by a number, so what is
// remembered of the names is forgotten in every folder.
func (v *View) RestoreTrash(ctx context.Context, id int64) ([]byte, error) {
	raw, err := v.srv.RestoreTrash(ctx, id)
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, f := range v.folders {
		f.names.changed()
	}
	return raw, err
}

// MoveIf is cliclient's, within one encrypted folder or outside them all. An
// encrypted folder itself can be moved, and stays unlocked.
func (v *View) MoveIf(ctx context.Context, src, dst, expect string) (*cliclient.Transfer, error) {
	from, to, now, p, err := v.transfer(ctx, src, dst)
	if err != nil {
		return nil, err
	}
	t, err := v.srv.MoveIf(ctx, from.String(), to.String(), expect)
	if v.lookAgain(p, err); err != nil {
		return t, err
	}
	was, _ := cliclient.ParseRemotePath(src)
	if t.Into {
		now = now.Join(was.Base())
	}
	v.rebind(was, &now)
	if p.folder != nil {
		p.folder.names.changed(from.Dir(), to.Dir())
	}
	if t.Version != nil && p.folder != nil {
		ver, err := v.describe(ctx, now.String(), t.To, p, *t.Version)
		if t.Version = &ver; err != nil {
			t.Version = nil // "nobody looked", and the caller asks
		}
	}
	return v.landed(t, p, dst, now), nil
}

// Copy is cliclient's, by the same rules.
func (v *View) Copy(ctx context.Context, src, dst string) (*cliclient.Transfer, error) {
	from, to, now, p, err := v.transfer(ctx, src, dst)
	if err != nil {
		return nil, err
	}
	t, err := v.srv.Copy(ctx, from.String(), to.String())
	if v.lookAgain(p, err); err != nil {
		return t, err
	}
	if t.Into {
		now = now.Join(from.Base())
	}
	if p.folder != nil {
		p.folder.names.changed(to.Dir())
	}
	return v.landed(t, p, dst, now), nil
}

// landed is the server's account of a move or a copy to dst in the paths
// programs use: now is where the item is.
func (v *View) landed(t *cliclient.Transfer, p place, dst string, now cliclient.RemotePath) *cliclient.Transfer {
	if asked, err := cliclient.ParseRemotePath(dst); err == nil && p.folder != nil {
		t.Into, t.Folder, t.To = now != asked, now.Dir(), now
	}
	return t
}

// transfer checks a move or a copy against the folders' boundaries, and
// answers where both ends are on the server, and where programs will find the
// item (its own path in dst when that is a folder of names of its own). The server refuses to cross one
// too (e2e.GuardTransfer); a server from before it did, does not.
func (v *View) transfer(ctx context.Context, src, dst string) (from, to, now cliclient.RemotePath, p place, err error) {
	was, from, p, err := v.changing(ctx, src)
	if err != nil {
		return
	}
	if now, err = cliclient.ParseRemotePath(dst); err != nil {
		return
	}
	var in place
	if in, err = v.mayWrite(ctx, now.Dir(), now.Base()); err != nil {
		return
	}
	if now != was {
		// The target may be a folder the item goes into, and that one the root
		// of an encrypted folder.
		if deeper, _ := v.known(now); deeper.root != nil {
			in = deeper
		}
	}
	if err = v.refuseLocked(in); err != nil {
		return
	}
	if self, _ := v.known(was); p.root == nil && self.root != nil {
		if in.root != nil {
			err = ErrNested
		}
	} else if !p.same(in) {
		switch {
		case p.root == nil:
			err = ErrInto
		case in.root == nil:
			err = ErrOut
		default:
			err = ErrAcross
		}
	}
	if err != nil {
		return
	}
	to = now
	if in.folder != nil {
		to, now, err = in.folder.names.move(ctx, *in.root, was, now)
	}
	return
}

// rebind follows the encrypted folders at from, and under it, to where they
// are now; nil is nowhere.
func (v *View) rebind(from cliclient.RemotePath, to *cliclient.RemotePath) {
	var gone []*Folder
	v.mu.Lock()
	folders, locked := map[string]*Folder{}, map[string]bool{}
	where := func(root string) (string, bool) {
		rp, err := cliclient.ParseRemotePath(root)
		if err != nil || !within(from, rp) {
			return root, true
		}
		if to == nil {
			return "", false
		}
		return moved(rp, from, *to).String(), true
	}
	for root, f := range v.folders {
		if now, ok := where(root); ok {
			folders[now] = f
		} else {
			gone = append(gone, f)
		}
	}
	for root := range v.locked {
		if now, ok := where(root); ok {
			locked[now] = true
		}
	}
	v.folders, v.locked = folders, locked
	for dir := range v.dirs {
		if rp, err := cliclient.ParseRemotePath(dir); err != nil || within(from, rp) || (to != nil && within(*to, rp)) {
			delete(v.dirs, dir)
		}
	}
	v.mu.Unlock()
	for _, f := range gone {
		f.lock()
		v.forget(f)
	}
}

// ─────────────────────────── the rest ───────────────────────────

// Space is the room at remote.
func (v *View) Space(ctx context.Context, remote string) (*cliclient.Space, error) {
	return v.srv.Space(ctx, v.path(ctx, remote))
}

// path is where remote is on the server; remote itself when that cannot be
// told, and the server says what is wrong.
func (v *View) path(ctx context.Context, remote string) string {
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil {
		return remote
	}
	if p, _ := v.known(rp); p.folder != nil {
		if at, err := p.folder.names.stored(ctx, *p.root, rp); err == nil {
			return at.String()
		}
	}
	return remote
}

// TakeFileLock, FileLockOn, RenewFileLocks and ReleaseFileLocks: a lock is on
// a name, and the server does not look at what the file holds.
func (v *View) TakeFileLock(ctx context.Context, remote, label, device string) (*cliclient.FileLock, error) {
	return v.srv.TakeFileLock(ctx, v.path(ctx, remote), label, device)
}

// FileLockOn answers who has remote.
func (v *View) FileLockOn(ctx context.Context, remote string) (*cliclient.FileLockHolder, error) {
	return v.srv.FileLockOn(ctx, v.path(ctx, remote))
}

// RenewFileLocks renews locks.
func (v *View) RenewFileLocks(ctx context.Context, tokens []string) ([]cliclient.FileLockRenewal, error) {
	return v.srv.RenewFileLocks(ctx, tokens)
}

// ReleaseFileLocks gives locks back.
func (v *View) ReleaseFileLocks(ctx context.Context, tokens []string) error {
	return v.srv.ReleaseFileLocks(ctx, tokens)
}

// ConflictKept has the server tell the other person; name is in remote's
// folder.
func (v *View) ConflictKept(ctx context.Context, remote, name string, theirsIsCopy bool) {
	if rp, err := cliclient.ParseRemotePath(remote); err == nil {
		if at, err := cliclient.ParseRemotePath(v.path(ctx, rp.Dir().Join(name).String())); err == nil {
			name = at.Base()
		}
	}
	v.srv.ConflictKept(ctx, v.path(ctx, remote), name, theirsIsCopy)
}
