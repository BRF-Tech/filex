package mountunlock

import (
	"context"
	"errors"
	"path"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2enote"
	"github.com/brf-tech/filex/backend/internal/e2eview"
	"github.com/brf-tech/filex/backend/internal/mountfs"
)

// The live notes of the unlocked folders (docs/E2E-ENCRYPTION.md, "Live
// notes"). The drive says what was saved, renamed and deleted through it, and
// hears the same of the others: a listing is asked for again a little sooner,
// and a notice can say who it was. Two things only a note can say: that somebody
// asks to edit a file together that a program here has open, and, at once, that
// the folder has another key.
//
// ⚠ A note is news. Nothing waits for one, nothing is changed because of one,
// and the server is asked before anybody is told that something is so. Without
// the channel - an older server, no connection - all of it is found out later.

const (
	// notesWaiting bounds what is to be said, and what was heard and not looked
	// into. Past it a note is dropped: the server's change stream and the next
	// listing say the same.
	notesWaiting = 256
	// notesApart keeps this connection under what the server passes on in a
	// second (realtime.E2ENotesPerSecond).
	notesApart = 150 * time.Millisecond
	// joinAgain is when a folder is asked for again whose rights the server
	// could not read.
	joinAgain = 30 * time.Second
	// otherKeyAgain is how often notes under another key have the key file read:
	// whoever may read the folder can send some without knowing any key.
	otherKeyAgain = 10 * time.Second
	// noteTakes bounds what is asked for one note.
	noteTakes = 20 * time.Second
)

// client is the view with its change stream listened to.
type client struct {
	*e2eview.View
	live *live
}

func (c client) Watch(onChange func(cliclient.TreeChange), onConnected func()) *cliclient.ChangeStream {
	s := c.View.Watch(onChange, onConnected)
	c.live.follow(s)
	return s
}

type live struct {
	of *Folders
	// shown: see Folders.Shown.
	shown func() bool

	ctx  context.Context
	stop context.CancelFunc
	// say and hear are worked on one after the other, each by one goroutine:
	// the stream's reader and a program that saves wait for neither.
	say, hear chan func(context.Context)
	working   sync.WaitGroup

	syncing sync.Mutex // one sync at a time
	sending sync.Mutex // notes leave in the order they were sealed in

	mu     sync.Mutex
	stream *cliclient.ChangeStream
	rooms  map[string]*room
	offset time.Duration // the server's clock minus this one
	over   bool
}

// room is the channel of one unlocked folder.
type room struct {
	notes  *e2enote.Channel
	in     bool // the others hear this drive
	before bool // it has been in: coming back, it may have missed something
	asked  time.Time
}

func newLive(of *Folders) *live {
	l := &live{of: of, rooms: map[string]*room{},
		say: make(chan func(context.Context), notesWaiting), hear: make(chan func(context.Context), notesWaiting)}
	l.ctx, l.stop = context.WithCancel(context.Background())
	return l
}

// follow is the mount's change stream, before it runs.
func (l *live) follow(s *cliclient.ChangeStream) {
	s.OnE2EJoined, s.OnE2ELeft, s.OnE2ENote = l.joined, l.left, l.heard
	l.mu.Lock()
	first := l.stream == nil && !l.over
	l.stream = s
	for _, r := range l.rooms {
		r.in = false
	}
	if first {
		l.working.Add(2)
		go l.work(l.say, notesApart)
		go l.work(l.hear, 0)
	}
	l.mu.Unlock()
	l.sync()
}

func (l *live) work(todo <-chan func(context.Context), pause time.Duration) {
	defer l.working.Done()
	for {
		select {
		case <-l.ctx.Done():
			return
		case do := <-todo:
			ctx, cancel := context.WithTimeout(l.ctx, noteTakes)
			do(ctx)
			cancel()
		}
		if pause > 0 {
			select {
			case <-l.ctx.Done():
				return
			case <-time.After(pause):
			}
		}
	}
}

func later(todo chan<- func(context.Context), do func(context.Context)) {
	select {
	case todo <- do:
	default:
	}
}

// close ends it. Nothing is said to anybody any more.
func (l *live) close() {
	l.mu.Lock()
	l.over = true
	l.mu.Unlock()
	l.stop()
	l.working.Wait()
	l.sync()
}

// sync makes the channels those of the folders that are unlocked now, each with
// the key it is unlocked with.
func (l *live) sync() {
	l.syncing.Lock()
	defer l.syncing.Unlock()
	open := map[string]*e2enote.Channel{}
	for root, st := range l.of.view.States() {
		if st != e2eview.Unlocked {
			continue
		}
		if ch, err := l.of.view.Notes(root); err == nil {
			open[root] = ch
		}
	}
	l.mu.Lock()
	if l.over {
		for _, ch := range open {
			ch.Close()
		}
		clear(open)
	}
	for root, r := range l.rooms {
		if open[root] == nil {
			r.notes.Close()
			delete(l.rooms, root)
		}
	}
	roots := make([]string, 0, len(open))
	for root, ch := range open {
		roots = append(roots, root)
		switch r := l.rooms[root]; {
		case r == nil:
			l.rooms[root] = &room{notes: ch}
		case r.notes.KeyID() == ch.KeyID():
			ch.Close()
		default:
			// Unlocked with its new key before anybody noticed the change.
			r.notes.Close()
			r.notes = ch
			_ = ch.Joined(time.Now().Add(l.offset).UnixMilli())
		}
	}
	stream := l.stream
	l.mu.Unlock()
	if stream != nil {
		stream.SetE2EFolders(roots)
	}
}

// ─────────────────────────── the channel's frames ───────────────────────────
//
// They come from the stream's reader, which must not be held up.

func (l *live) joined(j cliclient.E2EJoined) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r := l.rooms[j.Path]
	if r == nil {
		return
	}
	l.offset = time.Until(time.UnixMilli(j.Now))
	r.in = r.notes.Joined(j.Now) == nil
	if r.before {
		later(l.hear, func(ctx context.Context) { l.missed(ctx, j.Path) })
	}
	r.before = true
}

func (l *live) left(root, reason string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r := l.rooms[root]; r != nil {
		r.in = false
	}
	if reason == "unavailable" && !l.over {
		time.AfterFunc(joinAgain, l.sync)
	}
}

func (l *live) heard(n cliclient.E2ENote) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r := l.rooms[n.Path]
	if r == nil {
		return
	}
	note, missed, err := r.notes.Open(n.From.Conn, e2enote.Sealed{Key: n.Key, SN: n.SN, Ctr: n.Ctr, CT: n.CT})
	switch {
	case err == nil:
		later(l.hear, func(ctx context.Context) { l.take(ctx, n.Path, note, n.From.Name) })
	case errors.Is(err, e2enote.ErrOtherKey) && time.Since(r.asked) >= otherKeyAgain:
		r.asked = time.Now()
		later(l.hear, func(ctx context.Context) { l.lookAtKey(ctx, n.Path) })
	}
	if missed {
		later(l.hear, func(ctx context.Context) { l.missed(ctx, n.Path) })
	}
}

// ─────────────────────────── what the others say ───────────────────────────

func (l *live) take(ctx context.Context, root string, n e2enote.Note, person string) {
	fs := l.of.fs
	if fs == nil {
		return
	}
	at := func(inner string) (string, bool) {
		remote, ok := l.of.view.Outside(ctx, root, inner)
		if !ok {
			return "", false
		}
		return fs.PathOf(remote)
	}
	if n.Action == e2enote.Rekeyed {
		l.lookAtKey(ctx, root)
		return
	}
	p, here := at(n.Path)
	switch n.Action {
	case e2enote.Saved:
		if here {
			fs.SavedBy(p, person)
		}
	case e2enote.Deleted:
		if here {
			fs.Changed(path.Dir(p))
		}
	case e2enote.Renamed:
		switch to, there := at(n.NewPath); {
		case here && there:
			fs.Renamed(p, to)
		case here:
			fs.Changed(path.Dir(p))
		case there:
			fs.Changed(path.Dir(to))
		}
	case e2enote.Invite:
		// ⚠ Answered only when it is in front of the person: whoever asks waits
		// for them then.
		if here && fs.Invited(p, person) && (l.shown == nil || l.shown()) {
			l.send(root, e2enote.Note{Action: e2enote.Invited, Path: n.Path})
		}
	}
}

// missed: something may have happened that nobody said here.
func (l *live) missed(ctx context.Context, root string) {
	l.lookAtKey(ctx, root)
	if fs := l.of.fs; fs != nil {
		fs.ChangedUnder(fs.FolderAt(root))
	}
}

// lookAtKey reads the key file again. A folder with another key is as good as
// locked from then on: nothing is saved into it, what was written waits, and
// the person is asked for the new password.
func (l *live) lookAtKey(ctx context.Context, root string) {
	err := l.of.view.LookAtKey(ctx, root)
	if err == nil {
		return
	}
	l.sync()
	if fs := l.of.fs; fs != nil {
		fs.FolderLocked(err)
	}
}

// ─────────────────────────── what this drive says ───────────────────────────

// did is mountfs.Config.Did.
func (l *live) did(d mountfs.Deed) {
	l.mu.Lock()
	quiet := l.stream == nil || len(l.rooms) == 0
	l.mu.Unlock()
	if quiet {
		return
	}
	later(l.say, func(ctx context.Context) {
		root, inner, ok := l.inside(ctx, d.Path)
		if !ok {
			return
		}
		n := e2enote.Note{Path: inner}
		switch d.Kind {
		case mountfs.Modified:
			n.Action, n.Version = e2enote.Saved, d.Version.Expect()
		case mountfs.Removed:
			n.Action = e2enote.Deleted
		case mountfs.Renamed:
			n.Action = e2enote.Renamed
			var in string
			if in, n.NewPath, ok = l.inside(ctx, d.To); !ok || in != root {
				return
			}
		default:
			return
		}
		l.send(root, n)
	})
}

func (l *live) inside(ctx context.Context, p string) (root, inner string, ok bool) {
	return l.of.view.Inside(ctx, l.of.fs.Remote(p))
}

// send seals n and sends it. Nobody hears it when there is no connection, and
// it is not kept.
func (l *live) send(root string, n e2enote.Note) {
	l.sending.Lock()
	defer l.sending.Unlock()
	l.mu.Lock()
	r, stream := l.rooms[root], l.stream
	if r == nil || !r.in || stream == nil {
		l.mu.Unlock()
		return
	}
	sealed, err := r.notes.Seal(n)
	l.mu.Unlock()
	if err != nil {
		return // locked meanwhile, or a path too long for a note
	}
	_ = stream.SendE2ENote(cliclient.E2ENote{Path: root, Key: sealed.Key, SN: sealed.SN, Ctr: sealed.Ctr, CT: sealed.CT})
}
