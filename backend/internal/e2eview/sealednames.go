package e2eview

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/localname"
)

// sealedNames is level 2 (docs/E2E-ENCRYPTION.md, "Encrypted names"): a name is
// sealed for the folder it is in, and a folder carries its id in its stored
// name. So a folder's place on the server cannot be worked out from its name,
// only found in the listing of the one above it; a FILE's can, which is what
// makes two computers that save one new name at once meet on the server.
//
// What this computer cannot hold is shown under a name it can, the way sync
// does it (internal/localname): `a:b.txt` as `a_b.txt` on Windows, the second of
// `Plan.docx` and `plan.docx` as `plan (2).docx` on Windows and macOS. On the
// server they keep the names they have.
type sealedNames struct {
	srv  Server
	key  *e2edecrypt.NameKey
	goos string
	tmp  string

	mu sync.Mutex
	// dirs is what the folders held when they were last listed, by where they
	// are on the server.
	dirs map[string]*namedDir
	// called is what each item is called here, by the same path and then by
	// its stored name. It outlives dirs: an item does not change its name on
	// this computer because another one came or went.
	called map[string]map[string]string
	// long is the encoded names behind the long ones, by their hash. One is a
	// function of the other, so it never goes stale.
	long map[string]string
}

type namedDir struct {
	at time.Time
	// rows by the name programs see, folded (fold).
	rows map[string]*row
	// lost is the long names whose sidecar is not there.
	lost []*row
	// sidecars is the hashes that have one.
	sidecars map[string]bool
}

// row is one item.
type row struct {
	stored string
	plain  string // "" when it cannot be read
	shown  string
	dir    bool
	sealed bool // stored is ciphertext
	entry  cliclient.ListEntry
}

const (
	// trustNames is how long a listing's word on where something is does; one
	// that proves wrong is a 404, and forgets it (View.lookAgain).
	trustNames = 30 * time.Second
	// trustAbsence is how long its word that something is NOT there does.
	trustAbsence = 2 * time.Second
	// twinGoes is how long the maker of a second folder of one name has to put
	// it away (oneOfTwo).
	twinGoes = 2 * time.Second
	// maxSidecar is far more than a sidecar is.
	maxSidecar = 4096
)

func newSealedNames(srv Server, key *e2edecrypt.NameKey, goos, tmp string) *sealedNames {
	return &sealedNames{srv: srv, key: key, goos: goos, tmp: tmp,
		dirs: map[string]*namedDir{}, called: map[string]map[string]string{}, long: map[string]string{}}
}

// fold is a name as this computer compares it. macOS hands names over
// decomposed, so the form is ignored everywhere; Windows and macOS ignore case.
func (n *sealedNames) fold(name string) string {
	if localname.Folds(n.goos) {
		return localname.Fold(name)
	}
	return norm.NFC.String(name)
}

func (n *sealedNames) same(a, b string) bool { return n.fold(a) == n.fold(b) }

func (n *sealedNames) changed(in ...cliclient.RemotePath) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, at := range in {
		delete(n.dirs, at.String())
	}
	if len(in) == 0 {
		clear(n.dirs)
	}
}

// spot is one folder on the server and the id the names in it are sealed for.
type spot struct {
	at cliclient.RemotePath
	id []byte
}

// ─────────────────────────── finding ───────────────────────────

// look is the folder's contents by a listing no older than age.
func (n *sealedNames) look(ctx context.Context, s spot, age time.Duration) (*namedDir, error) {
	n.mu.Lock()
	d := n.dirs[s.at.String()]
	n.mu.Unlock()
	if d != nil && time.Since(d.at) < age {
		return d, nil
	}
	res, err := n.srv.List(ctx, s.at.String())
	if err != nil {
		return nil, err
	}
	return n.read(ctx, s, res.Files, true)
}

// find is the item called name in the folder, nil when there is none.
func (n *sealedNames) find(ctx context.Context, s spot, name string) (*row, *namedDir, error) {
	d, err := n.look(ctx, s, trustNames)
	if err != nil {
		return nil, nil, err
	}
	if r := n.in(d, s, name); r != nil || time.Since(d.at) < trustAbsence {
		return r, d, nil
	}
	if d, err = n.look(ctx, s, trustAbsence); err != nil {
		return nil, nil, err
	}
	return n.in(d, s, name), d, nil
}

func (n *sealedNames) in(d *namedDir, s spot, name string) *row {
	if r := d.rows[n.fold(name)]; r != nil {
		return r
	}
	if len(d.lost) == 0 {
		return nil
	}
	// Its sidecar is not there, so it is listed as it is stored. Whoever knows
	// what it is called finds it all the same: the name leads to the hash.
	// (As a folder's: the same hash, and long whenever a file's is.)
	enc, err := n.key.EncryptName(name, s.id, s.id)
	if err != nil || enc.SidecarName == "" {
		return nil
	}
	for _, r := range d.lost {
		if hashOf(r.stored) == hashOf(enc.Stored) {
			n.learn(enc)
			found := *r
			found.plain, found.shown = norm.NFC.String(name), norm.NFC.String(name)
			return &found
		}
	}
	return nil
}

func hashOf(stored string) string { return e2edecrypt.ClassifyStoredName(stored).Hash }

// walk follows dir from the root down.
func (n *sealedNames) walk(ctx context.Context, root, dir cliclient.RemotePath) (spot, error) {
	s := spot{root, n.key.RootID}
	rel := strings.Trim(strings.TrimPrefix(dir.Rel, root.Rel), "/")
	if rel == "" {
		return s, nil
	}
	for _, name := range strings.Split(rel, "/") {
		r, _, err := n.find(ctx, s, name)
		if err != nil {
			return s, err
		}
		if r == nil || !r.dir {
			return s, noSuchFile()
		}
		s = n.below(s, r)
	}
	return s, nil
}

func (n *sealedNames) below(s spot, r *row) spot {
	return spot{s.at.Join(r.stored), n.key.EffectiveDirID(s.id, r.stored)}
}

func (n *sealedNames) stored(ctx context.Context, root, p cliclient.RemotePath) (cliclient.RemotePath, error) {
	if p == root {
		return p, nil
	}
	s, err := n.walk(ctx, root, p.Dir())
	if err != nil {
		return p, err
	}
	r, _, err := n.find(ctx, s, p.Base())
	if err != nil {
		return p, err
	}
	if r != nil {
		return s.at.Join(r.stored), nil
	}
	enc, err := n.encrypt(p.Base(), s.id, nil)
	if err != nil {
		return p, err
	}
	return s.at.Join(enc.Stored), nil
}

// encrypt is EncryptName with the refusals a server gives for a name.
func (n *sealedNames) encrypt(name string, parent, id []byte) (e2edecrypt.EncryptedName, error) {
	switch why := e2edecrypt.NameProblem(norm.NFC.String(name)); why {
	case "":
		return n.key.EncryptName(name, parent, id)
	case "too_long":
		return e2edecrypt.EncryptedName{}, &cliclient.APIError{Status: http.StatusBadRequest, Code: "name_too_long", Message: "the name is too long"}
	default:
		return e2edecrypt.EncryptedName{}, &cliclient.APIError{Status: http.StatusBadRequest, Code: "bad_name", Message: "not a name a file can have (" + why + ")"}
	}
}

// ─────────────────────────── listing ───────────────────────────

func (n *sealedNames) shown(ctx context.Context, root, dir cliclient.RemotePath, files []cliclient.ListEntry, whole bool) ([]cliclient.ListEntry, error) {
	s, err := n.walk(ctx, root, dir)
	if err != nil {
		return nil, err
	}
	d, err := n.read(ctx, s, files, whole)
	if err != nil {
		return nil, err
	}
	out := make([]cliclient.ListEntry, 0, len(d.rows))
	for _, r := range d.rows {
		e := r.entry
		e.Basename, e.Path = r.shown, dir.Join(r.shown).String()
		if e.Extension = ""; !r.dir {
			e.Extension = strings.TrimPrefix(path.Ext(r.shown), ".")
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b cliclient.ListEntry) int { return strings.Compare(a.Basename, b.Basename) })
	return out, nil
}

// read makes the listing of a folder its names, and remembers it when it is
// the whole one.
func (n *sealedNames) read(ctx context.Context, s spot, files []cliclient.ListEntry, whole bool) (*namedDir, error) {
	d := &namedDir{at: time.Now(), rows: map[string]*row{}, sidecars: map[string]bool{}}
	if err := n.readSidecars(ctx, s, files, d); err != nil {
		return nil, err
	}
	var rows []*row
	for _, f := range files {
		c := e2edecrypt.ClassifyStoredName(f.Basename)
		if c.Kind == e2edecrypt.KindSidecar || isKeyFile(f.Basename) {
			continue
		}
		r := &row{stored: f.Basename, dir: f.Type == "dir", entry: f}
		plain, state := n.key.DecryptStoredName(f.Basename, s.id, func(string) ([]byte, bool) {
			n.mu.Lock()
			defer n.mu.Unlock()
			enc, ok := n.long[c.Hash]
			return []byte(enc), ok
		})
		switch {
		case state == e2edecrypt.NameDecrypted && e2edecrypt.NameProblem(plain) == "":
			r.plain, r.sealed = plain, true
		case state == e2edecrypt.NamePlain:
			// Never encrypted: written past filex, or not reached yet by a
			// change of the folder's level.
			r.plain = plain
		default:
			// Damaged, moved here past filex, or a long one without its
			// sidecar. Listed as it is stored, like `filex decrypt` leaves it.
			r.sealed = true
			if c.Kind == e2edecrypt.KindLong || c.Kind == e2edecrypt.KindLongDir {
				d.lost = append(d.lost, r)
			}
		}
		rows = append(rows, r)
	}
	n.call(s, d, rows)
	if whole {
		n.mu.Lock()
		if len(n.dirs) >= 1024 {
			clear(n.dirs)
		}
		n.dirs[s.at.String()] = d
		n.mu.Unlock()
	}
	return d, nil
}

// call gives every item the name it has on this computer. No two are the same
// there, and one keeps the name it had.
func (n *sealedNames) call(s spot, d *namedDir, rows []*row) {
	n.mu.Lock()
	defer n.mu.Unlock()
	was := n.called[s.at.String()]
	if was == nil {
		if len(n.called) >= 1024 {
			clear(n.called)
		}
		was = map[string]string{}
		n.called[s.at.String()] = was
	}
	fits := func(r *row) string {
		if r.plain == "" {
			return r.stored
		}
		return localname.Alias(r.plain, n.goos)
	}
	take := func(r *row, name string) bool {
		if key := n.fold(name); d.rows[key] == nil && !isKeyFile(name) {
			r.shown = name
			d.rows[key] = r
			was[r.stored] = name
			return true
		}
		return false
	}
	slices.SortFunc(rows, func(a, b *row) int { return strings.Compare(a.stored, b.stored) })
	var rest []*row
	// First who has a name already (a sidecar that came since changes it), then
	// who can have its own, then the others.
	for _, r := range rows {
		if old, ok := was[r.stored]; !ok || (old == r.stored && r.plain != "" && r.plain != r.stored) || !take(r, old) {
			rest = append(rest, r)
		}
	}
	for _, own := range []bool{true, false} {
		left := rest[:0:0]
		for _, r := range rest {
			if name := fits(r); own && (name != r.plain && r.plain != "" || !take(r, name)) {
				left = append(left, r)
			} else if !own && !take(r, name) {
				for i := 2; !take(r, localname.Numbered(name, i, n.goos)); i++ {
				}
			}
		}
		rest = left
	}
}

// readSidecars learns the long names of a listing: what lies next to a long
// item, unless its hash has been read before.
func (n *sealedNames) readSidecars(ctx context.Context, s spot, files []cliclient.ListEntry, d *namedDir) error {
	wanted := map[string]bool{}
	n.mu.Lock()
	for _, f := range files {
		if c := e2edecrypt.ClassifyStoredName(f.Basename); c.Kind == e2edecrypt.KindLong || c.Kind == e2edecrypt.KindLongDir {
			wanted[c.Hash] = n.long[c.Hash] == ""
		}
	}
	n.mu.Unlock()
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var failed error
	slots := make(chan struct{}, 8)
	for _, f := range files {
		c := e2edecrypt.ClassifyStoredName(f.Basename)
		if c.Kind != e2edecrypt.KindSidecar {
			continue
		}
		d.sidecars[c.Hash] = true
		if !wanted[c.Hash] {
			continue
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			enc, err := n.readSidecar(ctx, s.at.Join(f.Basename).String(), c.Hash, f)
			errMu.Lock()
			defer errMu.Unlock()
			switch {
			case err != nil:
				failed = err
			case enc == "":
				delete(d.sidecars, c.Hash) // not the one it says it is: write it anew
			default:
				n.mu.Lock()
				n.long[c.Hash] = enc
				n.mu.Unlock()
			}
		})
	}
	wg.Wait()
	return failed
}

// readSidecar is the encoded name in a sidecar, "" when it is not the one the
// hash is of. What cannot be read at all right now is an error: the item would
// change its name for as long as the network is slow.
func (n *sealedNames) readSidecar(ctx context.Context, at, hash string, f cliclient.ListEntry) (string, error) {
	ver := onServer(f.Version()) // View.show has made its size a plaintext's
	if ver.Size <= 0 || ver.Size > maxSidecar {
		return "", nil
	}
	b, err := n.srv.ReadRangeOf(ctx, at, 0, ver.Size, ver)
	var changed *cliclient.VersionChangedError
	if errors.As(err, &changed) && changed.Now.Size > 0 && changed.Now.Size <= maxSidecar {
		b, err = n.srv.ReadRangeOf(ctx, at, 0, changed.Now.Size, changed.Now)
	}
	if notThere(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	enc, ok := e2edecrypt.EncodedOf(hash+e2edecrypt.LongSuffix, func(string) ([]byte, bool) { return b, true })
	if !ok {
		return "", nil
	}
	return enc, nil
}

func notThere(err error) bool {
	var ae *cliclient.APIError
	return errors.As(err, &ae) && ae.Status == http.StatusNotFound
}

// ─────────────────────────── writing ───────────────────────────

func taken(p cliclient.RemotePath) error {
	return fmt.Errorf("%w: %s", cliclient.ErrTargetExists, p)
}

func (n *sealedNames) target(ctx context.Context, root, p cliclient.RemotePath) (cliclient.RemotePath, error) {
	s, err := n.walk(ctx, root, p.Dir())
	if err != nil {
		return p, err
	}
	r, d, err := n.find(ctx, s, p.Base())
	if err != nil {
		return p, err
	}
	if r != nil {
		if r.dir { // the server sees two names there
			return p, taken(p)
		}
		return s.at.Join(r.stored), n.beside(ctx, s, d, r.stored)
	}
	enc, err := n.encrypt(p.Base(), s.id, nil)
	if err != nil {
		return p, err
	}
	n.learn(enc)
	return s.at.Join(enc.Stored), n.beside(ctx, s, d, enc.Stored)
}

// learn remembers what a long name stands for.
func (n *sealedNames) learn(enc e2edecrypt.EncryptedName) {
	if enc.SidecarName != "" {
		n.mu.Lock()
		n.long[hashOf(enc.Stored)] = enc.Encoded
		n.mu.Unlock()
	}
}

// beside writes the sidecar of a long stored name that is about to be in the
// folder, unless it is there. ⚠ Before the item, always: stopped in between, a
// sidecar without an item is nothing, an item without one has no name.
func (n *sealedNames) beside(ctx context.Context, s spot, d *namedDir, stored string) error {
	name, long := e2edecrypt.SidecarNameFor(stored)
	if !long || d.sidecars[hashOf(stored)] {
		return nil
	}
	n.mu.Lock()
	enc := n.long[hashOf(stored)]
	n.mu.Unlock()
	if enc == "" {
		return nil // nobody here knows it either
	}
	f, err := os.CreateTemp(n.tmp, "filex-name-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(enc)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	_, err = n.srv.UploadTo(ctx, f.Name(), s.at, name, "")
	return err
}

func (n *sealedNames) mkdir(ctx context.Context, root, p cliclient.RemotePath) ([]byte, error) {
	s, err := n.walk(ctx, root, p.Dir())
	if err != nil {
		return nil, err
	}
	// ⚠ Looked at now, not a while ago: a second folder of one name is one the
	// server does not notice, each has an id of its own.
	d, err := n.look(ctx, s, 0)
	if err != nil {
		return nil, err
	}
	if r := n.in(d, s, p.Base()); r != nil {
		if !r.dir {
			return nil, taken(p)
		}
		return n.srv.Mkdir(ctx, s.at.Join(r.stored).String()) // what it says to one that is there
	}
	id := make([]byte, e2edecrypt.DirIDBytes)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	enc, err := n.encrypt(p.Base(), s.id, id)
	if err != nil {
		return nil, err
	}
	n.learn(enc)
	if err := n.beside(ctx, s, d, enc.Stored); err != nil {
		return nil, err
	}
	raw, err := n.srv.Mkdir(ctx, s.at.Join(enc.Stored).String())
	n.changed(s.at)
	if err != nil {
		return raw, err
	}
	return n.oneOfTwo(ctx, s, enc.Stored, raw)
}

// oneOfTwo looks whether another computer made a folder of the same name at the
// same time as mine was made, and leaves one: mine, which nobody has been told
// of, goes to the trash. When both look and see both, the one whose stored name
// sorts first stays: its maker gives the other the time to go, and only when it
// does not (its maker looked before mine was there) is it mine that goes.
// raw is the answer to the making of mine, and the answer is what it is now.
// Not by age: a folder's time is that of the last change in it.
func (n *sealedNames) oneOfTwo(ctx context.Context, s spot, mine string, raw []byte) ([]byte, error) {
	for waited := false; ; waited = true {
		d, err := n.look(ctx, s, 0)
		if err != nil {
			return raw, nil // it was made, and that is what was asked
		}
		var me, twin *row
		for _, r := range d.rows {
			if r.stored == mine {
				me = r
			}
		}
		for _, r := range d.rows {
			if me != nil && r != me && r.dir && r.plain != "" && n.fold(r.plain) == n.fold(me.plain) {
				twin = r
			}
		}
		if twin == nil {
			return raw, nil
		}
		if mine < twin.stored && !waited {
			select {
			case <-time.After(twinGoes):
				continue
			case <-ctx.Done():
				return raw, nil
			}
		}
		if _, err := n.srv.Remove(ctx, s.at.Join(mine).String()); err != nil {
			return raw, err
		}
		n.mu.Lock()
		delete(n.called[s.at.String()], mine)
		delete(n.called[s.at.String()], twin.stored) // it was the second here, and has the name now
		n.mu.Unlock()
		n.changed(s.at)
		return n.srv.Mkdir(ctx, s.at.Join(twin.stored).String()) // the folder as it is now
	}
}

func (n *sealedNames) move(ctx context.Context, root, src, dst cliclient.RemotePath) (to, now cliclient.RemotePath, err error) {
	from, err := n.walk(ctx, root, src.Dir())
	if err != nil {
		return dst, dst, err
	}
	what, _, err := n.find(ctx, from, src.Base())
	if err != nil {
		return dst, dst, err
	}
	if what == nil {
		return dst, dst, noSuchFile()
	}
	now = dst
	for into := false; ; into = true {
		if now == root { // the folder itself: into it
			now = now.Join(src.Base())
			continue
		}
		s, err := n.walk(ctx, root, now.Dir())
		if err != nil {
			return dst, dst, err
		}
		d, err := n.look(ctx, s, 0)
		if err != nil {
			return dst, dst, err
		}
		there := n.in(d, s, now.Base())
		itself := there != nil && s.at == from.at && there.stored == what.stored
		switch {
		case there != nil && !itself && there.dir && !into:
			now = now.Join(src.Base())
			continue
		case there != nil && !itself:
			return dst, dst, taken(now)
		}
		// What it is called here may be this computer's word for it.
		name := now.Base()
		if name == what.shown && what.plain != "" {
			name = what.plain
		}
		if what.plain == "" && name == what.shown {
			// Nobody can read it, so it cannot be sealed for another folder.
			return s.at.Join(what.stored), now, nil
		}
		var id []byte
		if what.dir {
			id = n.key.EffectiveDirID(from.id, what.stored) // what is inside is sealed for it
		}
		enc, err := n.encrypt(name, s.id, id)
		if err != nil {
			return dst, dst, err
		}
		n.learn(enc)
		if err := n.beside(ctx, s, d, enc.Stored); err != nil {
			return dst, dst, err
		}
		return s.at.Join(enc.Stored), now, nil
	}
}

// ─────────────────────────── on this computer ───────────────────────────

// kept: sealed as if it lay in the folder's root. `filex decrypt` takes a file
// next to a key file for one of those, and one taken elsewhere on its own too.
func (n *sealedNames) kept(name string) (keptName, error) {
	enc, err := n.encrypt(name, n.key.RootID, nil)
	return keptName{enc.Stored, enc.SidecarName, enc.SidecarContent}, err
}
