package e2eview

import (
	"context"
	"path"
	"strings"

	"github.com/brf-tech/filex/backend/internal/cliclient"
)

// The server's change stream names folders as it has them. In a folder whose
// names are encrypted nobody else would know which one is meant.

// Changes is cliclient's.
func (v *View) Changes(ctx context.Context, remote, since string) (string, bool, error) {
	return v.srv.Changes(ctx, v.path(ctx, remote), since)
}

// Watch is cliclient's, in the names programs see. A folder that was never
// shown here is given as the last one on the way to it that was.
func (v *View) Watch(onChange func(cliclient.TreeChange), onConnected func()) *cliclient.ChangeStream {
	s := v.srv.Watch(func(t cliclient.TreeChange) {
		if onChange != nil {
			onChange(v.heard(t))
		}
	}, onConnected)
	inner := s.Where
	s.Where = func(ctx context.Context, root string) string {
		at := v.path(ctx, root)
		if inner != nil {
			at = inner(ctx, at)
		}
		v.mu.Lock()
		v.watched[at] = root
		v.mu.Unlock()
		return at
	}
	return s
}

// heard is one frame in the names programs see. ⚠ It asks the server nothing:
// it runs in the stream's reader.
func (v *View) heard(t cliclient.TreeChange) cliclient.TreeChange {
	v.mu.Lock()
	root, ok := v.watched[t.Root]
	v.mu.Unlock()
	if !ok {
		root = t.Root
	}
	stored, err1 := cliclient.ParseRemotePath(t.Root)
	shown, err2 := cliclient.ParseRemotePath(root)
	if err1 != nil || err2 != nil {
		return t
	}
	t.Root = root
	dirs := make([]string, 0, len(t.Dirs))
	for _, d := range t.Dirs {
		at := stored.Join(d)
		now, sealed := v.shownAt(at)
		if sealed {
			t.Name, t.NewName = "", ""
		}
		if !sealed || !within(shown, now) {
			dirs = append(dirs, d)
			continue
		}
		dirs = append(dirs, strings.Trim(strings.TrimPrefix(now.Rel, shown.Rel), "/"))
	}
	if t.Dirs != nil {
		t.Dirs = dirs
	}
	return t
}

// shownAt is what programs call the server's folder at, as far as that is
// known, and whether it is in an unlocked folder whose names are encrypted.
func (v *View) shownAt(at cliclient.RemotePath) (cliclient.RemotePath, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for root, f := range v.folders {
		rp, err := cliclient.ParseRemotePath(root)
		if err != nil || !within(rp, at) {
			continue
		}
		if rp == at {
			f.mu.Lock()
			f.ask = true // the key file lies here
			f.mu.Unlock()
		}
		n, ok := f.names.(*sealedNames)
		if !ok {
			return at, false
		}
		n.changed(at)
		return n.lastShown(rp, at), true
	}
	return at, false
}

// lastShown is the folder at under the names it and those above it were last
// shown by, up to the first that never was.
func (n *sealedNames) lastShown(root, at cliclient.RemotePath) cliclient.RemotePath {
	n.mu.Lock()
	defer n.mu.Unlock()
	shown, stored := root, root
	for _, name := range strings.Split(strings.Trim(strings.TrimPrefix(at.Rel, root.Rel), "/"), "/") {
		as := n.called[stored.String()][name]
		if name == "" || as == "" {
			break
		}
		stored, shown = stored.Join(name), cliclient.RemotePath{Adapter: shown.Adapter, Rel: path.Join(shown.Rel, as)}
	}
	return shown
}
