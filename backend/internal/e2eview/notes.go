package e2eview

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2enote"
)

// The live notes of an encrypted folder (internal/e2enote) name a file by its
// path in the folder, with the names it really has. What a program sees is that
// too, but for a name this computer cannot hold (sealedNames).

// Notes is the channel of the unlocked folder root, for the caller to close.
func (v *View) Notes(root string) (*e2enote.Channel, error) {
	key, previous, err := v.Key(root)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	clear(previous)
	return e2enote.New(key)
}

// Inside is what a note calls remote: its path in the unlocked folder root.
// false: it is in none, or is one itself.
func (v *View) Inside(ctx context.Context, remote string) (root, inner string, ok bool) {
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil {
		return "", "", false
	}
	p, _ := v.known(rp)
	if p.folder == nil || *p.root == rp {
		return "", "", false
	}
	inner = strings.Trim(strings.TrimPrefix(rp.Rel, p.root.Rel), "/")
	if n, sealed := p.folder.now().names.(*sealedNames); sealed {
		inner = n.inside(ctx, *p.root, inner)
	}
	return p.root.String(), inner, true
}

// Outside is the way back: the path programs know what a note calls inner by.
// ⚠ inner is what somebody else wrote.
func (v *View) Outside(ctx context.Context, root, inner string) (remote string, ok bool) {
	rp, err := cliclient.ParseRemotePath(root)
	if err != nil || inner == "." || !fs.ValidPath(inner) {
		return "", false
	}
	p, _ := v.known(rp)
	if p.folder == nil || *p.root != rp {
		return "", false
	}
	if n, sealed := p.folder.now().names.(*sealedNames); sealed {
		inner = n.outside(ctx, rp, inner)
	}
	return rp.Join(inner).String(), true
}

// inside is inner, as programs see it, under the names the items really have.
func (n *sealedNames) inside(ctx context.Context, root cliclient.RemotePath, inner string) string {
	return n.each(ctx, root, inner, func(d *namedDir, name string) (*row, string) {
		r := d.rows[n.fold(name)]
		if r == nil {
			return nil, ""
		}
		return r, r.plain
	})
}

// outside is inner, with the real names, as programs see it.
func (n *sealedNames) outside(ctx context.Context, root cliclient.RemotePath, inner string) string {
	return n.each(ctx, root, inner, func(d *namedDir, name string) (*row, string) {
		name = norm.NFC.String(name)
		for _, r := range d.rows {
			if r.plain == name {
				return r, r.shown
			}
		}
		return nil, ""
	})
}

// each calls every item on the way of inner what called says. One that is not
// there (any more, or yet) keeps its name, and so does what is under it.
func (n *sealedNames) each(ctx context.Context, root cliclient.RemotePath, inner string, called func(*namedDir, string) (*row, string)) string {
	parts := strings.Split(inner, "/")
	s := spot{root, n.key.RootID}
	for i, name := range parts {
		var r *row
		to := ""
		for _, age := range []time.Duration{trustNames, trustAbsence} {
			d, err := n.look(ctx, s, age)
			if err != nil {
				break
			}
			if r, to = called(d, name); r != nil {
				break
			}
		}
		if r == nil {
			break
		}
		if to != "" {
			parts[i] = to
		}
		if !r.dir {
			break
		}
		s = n.below(s, r)
	}
	return strings.Join(parts, "/")
}

// LookAtKey reads the key file of the unlocked folder root again.
// *KeyChangedError: it has another key now, and nothing is written with this
// one.
func (v *View) LookAtKey(ctx context.Context, root string) error {
	rp, err := cliclient.ParseRemotePath(root)
	if err != nil {
		return err
	}
	p, _ := v.known(rp)
	if p.folder == nil {
		return nil
	}
	var changed *KeyChangedError
	if _, err = v.current(ctx, p); errors.As(err, &changed) {
		return changed
	}
	return nil // it is asked again before the next save
}
