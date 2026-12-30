package e2eview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
)

// The folder's key file changes while the folder is unlocked: another computer
// gave it a new password, a new folder key, encrypted names.
//
// ⚠⚠ A file that is saved under a folder key that is not the folder's any more
// is one nobody can open. So the key file is asked about before every upload,
// the upload says which key it was encrypted under (the server compares,
// internal/e2e/keyid.go), and the key file is asked about again after it, for
// a server or a key file that does not know ids.

// maxKeyFile is far more than a key file is.
const maxKeyFile = 1 << 20

// keyFile reads the key file of the encrypted folder root.
func (v *View) keyFile(ctx context.Context, root cliclient.RemotePath) (cliclient.FileVersion, []byte, error) {
	at := root.Join(e2edecrypt.MarkerName).String()
	for try := 0; ; try++ {
		ver, err := v.srv.Version(ctx, at)
		if err != nil {
			return ver, nil, err
		}
		if ver.Size <= 0 || ver.Size > maxKeyFile {
			return ver, nil, e2edecrypt.ErrNotMarker
		}
		marker, err := v.srv.ReadRangeOf(ctx, at, 0, ver.Size, ver)
		var changed *cliclient.VersionChangedError
		if errors.As(err, &changed) && try < 3 {
			continue
		}
		return ver, marker, err
	}
}

// current makes sure that the keys p has are the ones of its folder now, and
// answers p with what it is by now: a password that was changed without the key
// needs nobody. *KeyChangedError: the new password is needed.
func (v *View) current(ctx context.Context, p place) (place, error) {
	root, f := p.root.String(), p.folder.now()
	p.folder = f
	if f.outdated() {
		return p, &KeyChangedError{Root: root}
	}
	ver, err := v.srv.Version(ctx, p.root.Join(e2edecrypt.MarkerName).String())
	if notThere(err) {
		return p, ErrNotThere
	}
	if err != nil {
		return p, err
	}
	f.mu.Lock()
	same := f.ver.SameForSure(ver) || f.ver.SameBytes(ver)
	f.mu.Unlock()
	if same {
		return p, nil
	}
	ver, marker, err := v.keyFile(ctx, *p.root)
	if notThere(err) {
		return p, ErrNotThere
	}
	if err != nil {
		return p, err
	}
	if bytes.Equal(marker, f.marker) {
		f.mu.Lock()
		f.ver = ver
		f.mu.Unlock()
		return p, nil
	}
	next, err := f.follow(root, marker)
	if err != nil {
		return p, err
	}
	next.ver = ver
	var was *Folder
	v.mu.Lock()
	if v.folders[root] == f {
		was = v.put(root, next)
	}
	v.mu.Unlock()
	v.forget(was)
	p.folder = f.now() // next, or what somebody quicker put there
	return p, nil
}

// follow is the folder with another key file, when that has the same folder
// key. Otherwise the folder is marked and the answer is a *KeyChangedError.
func (f *Folder) follow(root string, marker []byte) (*Folder, error) {
	fmk, previous, err := f.key(root)
	if err != nil {
		return nil, err
	}
	defer clear(fmk)
	defer clear(previous)
	m, err := e2edecrypt.ParseMarker(marker)
	var newer *e2edecrypt.UnsupportedError
	if errors.As(err, &newer) || (err == nil && m.IsVault()) {
		f.outdate()
		return nil, &KeyChangedError{Root: root}
	}
	if err != nil {
		return nil, ErrUnknown // half written, or not a key file: nobody can say
	}
	keys, err := m.KeysOf(fmk)
	// Its name key opens under this folder key, or the key file says that it is
	// this one: by the id, or by a slot nobody can seal anew without it.
	if err != nil || (keys.Names == nil && !sameKey(f.marker, marker, fmk)) {
		f.outdate()
		return nil, &KeyChangedError{Root: root}
	}
	return &Folder{sealed: keys.Names, marker: slices.Clone(marker), keys: keys}, nil
}

func sameKey(was, now, fmk []byte) bool {
	if id := e2e.KeyIDOf(now); id != "" {
		mine, err := e2edecrypt.KeyID(fmk)
		return err == nil && id == mine
	}
	type slots struct {
		Verify string                   `json:"verify"`
		Rk     *e2edecrypt.RecoverySlot `json:"rk"`
	}
	var a, b slots
	if json.Unmarshal(was, &a) != nil || json.Unmarshal(now, &b) != nil {
		return false
	}
	return a.Verify == b.Verify || (a.Rk != nil && b.Rk != nil && *a.Rk == *b.Rk)
}

// otherKey is the server's refusal of an upload that says another key id than
// the key file does.
func otherKey(err error) bool {
	var refused *cliclient.APIError
	if !errors.As(err, &refused) {
		return false
	}
	var body struct {
		Code string `json:"code"`
	}
	return json.Unmarshal(refused.Body, &body) == nil && body.Code == "E2E_KEY_CHANGED"
}

// unopened is why a file of the folder did not open: when the folder has
// another key by now, that is it.
func (v *View) unopened(ctx context.Context, remote string, p place, err error) error {
	if errors.Is(err, e2edecrypt.ErrFileKey) && p.folder != nil {
		var changed *KeyChangedError
		if _, cerr := v.current(ctx, p); errors.As(cerr, &changed) {
			return changed
		}
	}
	return broken(remote, err)
}
