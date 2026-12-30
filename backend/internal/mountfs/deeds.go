package mountfs

import (
	"path"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

// What this mount tells others, and what they ask of the person here. Whoever
// carries it (internal/mountunlock, in the notes of an encrypted folder) knows
// nothing of open files, and this package nothing of notes.

// Deed is something done on the server through this mount. Kind is Modified (a
// file was saved, a new one too), Renamed (from Path to To) or Removed.
type Deed struct {
	Kind     ChangeKind
	Path, To string // in the mount
	// Version is what was saved, unknown (Expect "") when the server did not say.
	Version cliclient.FileVersion
}

// did tells of d, unless it is only a step of a program's save: the names
// programs put beside a document for a moment mean nothing to anybody else.
func (f *FS) did(d Deed) {
	if f.cfg.Did == nil || passing(d.Path) || (d.Kind == Renamed && passing(d.To)) {
		return
	}
	f.cfg.Did(d)
}

func passing(p string) bool {
	name := path.Base(p)
	return strings.HasPrefix(name, "~") || strings.HasPrefix(name, ".~") || strings.EqualFold(path.Ext(name), ".tmp")
}

// invitedAgain is how long an invitation that is shown is not shown again.
const invitedAgain = 10 * time.Second

// Invited has person ask to edit the file at p together. When a program here
// has it open and this mount holds its lock, the person at this computer is
// told, and the answer is true. Nothing is closed and no lock is given back:
// that is theirs to do.
func (f *FS) Invited(p, person string) (told bool) {
	p, person = normalize(p), printable(person)
	if !f.locks.holds(p) {
		return false
	}
	e, key := f.events, p+"\x00"+person
	e.mu.Lock()
	last, now := e.invited[key], time.Now()
	again := now.Sub(last) >= invitedAgain
	if again {
		if len(e.invited) >= 256 {
			clear(e.invited)
		}
		e.invited[key] = now
	}
	e.mu.Unlock()
	if again {
		f.tellPerson(Notice{Kind: NoticeInvite, Path: p, Person: person, Actions: []NoticeAction{ActionEditTogether},
			Text: srvtext.Text(f.cfg.Lang, "server.mount.invite", srvtext.Vars{"path": p, "person": person})})
	}
	return true
}

// holds reports whether p is locked for a program here that still has it open.
func (k *locks) holds(p string) bool {
	open := len(k.fs.writers(p, false)) > 0
	k.mu.Lock()
	defer k.mu.Unlock()
	l := k.held[p]
	return l != nil && l.token != "" && (open || l.idle.IsZero())
}

// PathOf is where remote, a path on the server, is in the mount; false when it
// is not in it.
func (f *FS) PathOf(remote string) (string, bool) {
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil {
		return "", false
	}
	if f.rootAdapter == "" {
		return normalize(rp.Adapter + "/" + rp.Rel), true
	}
	at := normalize(rp.Rel)
	root := normalize(f.rootRel)
	if rp.Adapter != f.rootAdapter || !within(at, root) {
		return "", false
	}
	return normalize(strings.TrimPrefix(at, strings.TrimSuffix(root, "/"))), true
}

// ChangedUnder is Changed when nobody says which folders at p or under it it was.
func (f *FS) ChangedUnder(p string) { f.changedUnder(normalize(p)) }
