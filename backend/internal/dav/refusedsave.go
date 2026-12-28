package dav

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/filelock"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storageref"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// A save the server refuses in the middle (task #632).
//
// Windows' WebDAV client makes a new file with an empty PUT, tells the program
// its content is written, and sends it when the program has closed the file.
// Nobody hears the answer. When it is a refusal - the quota, the upload limit,
// a storage that is full - the empty file stays, and the program goes on with
// its save: it moves the document out of the way, moves the empty file onto
// the document's name and deletes the old one. Every step was carried out,
// and the document was empty with no error anywhere. A copy onto a document
// ends the other way: Windows deletes what it could not write, the document
// that was there before.
//
// The rule, whatever the program and whichever step is refused: the document's
// name holds the old document or the new one, whole.
//
//   - A file proven empty does not take the place of a document. Proven: this
//     person's last PUT of its content was refused, and it is empty. It is not
//     moved or copied onto a document, nor onto a name a document has just
//     left, and its properties are not set (PROPPATCH, how ReplaceFile begins:
//     it then stops before it touches the document). Everything else goes
//     through: other files, files with content, the document going back.
//   - A document that left its name for this save goes back to it when the step
//     that was to put the new one there is refused, whatever it was refused
//     for (putBack): moved back, taken out of the trash, or, emptied in place,
//     restored from the version the emptying kept. So does one whose own
//     DELETE, where it was moved aside, is refused while the name is free.
//   - A DELETE that presents the refused PUT's own lock does not delete a file
//     that has content. It is the copy cleaning up. A person's DELETE has no
//     such lock. Nor, for a moment, does any DELETE of that person where a
//     document was put back: the program takes it for the file it was writing.
//   - An empty PUT of the same save does not empty a document. Where the PUT of
//     the content was answered 403, Windows sends one right after it, with the
//     same lock, and the save ends there without an error.
//   - Content that did not arrive whole is stored nowhere (writeFile.ReadFrom).
//
// ⚠ What is remembered is what the person did, not what is in the folder. The
// first version of this held back every MOVE in the folder of a refused save
// for ten seconds: a valid save of another document was refused in its last
// step, and so was putting that document back.
//
// What this cannot do: a document emptied in place where filex keeps no
// versions has no copy to go back to.
//
// ⚠ Refused before the library runs (preGate): it clears a MOVE's destination
// before it asks the FileSystem to rename.
//
// In memory, as protocolsync's record of a save by replacement is: a server
// restarted between the refusal and the next step knows nothing of it.

const (
	// saveStepFor is how long the next step of a save may take to come where
	// nothing but time ties the two together. A client sends them back to back.
	saveStepFor = 10 * time.Second
	// saveFor is how long after its document left a save is still that save,
	// where more than time says so (protocolsync.ReplaceWindow is as long).
	saveFor = 2 * time.Minute
	// tracesKept is how long a trace is of use.
	tracesKept = 24 * time.Hour
	// tracesOfOne and tracesOfAll bound the memory. A person's traces push out
	// their own oldest ones, not somebody else's.
	tracesOfOne = 256
	tracesOfAll = 32768
	// whyKept bounds the words of a refusal that are kept.
	whyKept = 200
)

// lockMark stands for a request's If header: the header itself is as long as a
// client makes it. The zero value is none.
type lockMark [sha256.Size]byte

func lockMarkOf(ifHeader string) lockMark {
	if ifHeader == "" {
		return lockMark{}
	}
	return sha256.Sum256([]byte(ifHeader))
}

func (m lockMark) same(o lockMark) bool { return m == o && m != lockMark{} }

// saver is the person, on one storage. place is a name there, as a digest: a
// path is as long as a client makes it, too.
type (
	saver struct{ user, storage int64 }
	place [sha256.Size]byte
)

func placeOf(rel string) place { return sha256.Sum256([]byte(normalizeDBPath(rel))) }

func saverOf(p *principal, st *model.Storage) saver {
	s := saver{storage: st.ID}
	if p.User != nil {
		s.user = p.User.ID
	}
	return s
}

// refusedPut is the last PUT with content of a file, when it was refused.
type refusedPut struct {
	at     time.Time
	status int
	why    string
	lock   lockMark
}

type leftHow uint8

const (
	leftMoved   leftHow = iota + 1 // it is at to
	leftTrashed                    // it is node, in the trash, deleted at to
	leftEmptied                    // it is node's version, and the name holds an empty file
)

// departure is a document that left its name by a person's own request.
type departure struct {
	how     leftHow
	at      time.Time
	from    string // leftMoved's name, as the client gave it
	to      string
	seen    storage.Object // what is at to, or the empty file
	node    int64
	version int64
	lock    lockMark // the emptying PUT's
	// claimed: the same person made an empty file on the name right after,
	// and has not closed it (noteUnlocked).
	claimed bool
}

// trace is what is remembered of one name.
type trace struct {
	touched time.Time
	refused *refusedPut
	left    *departure
	// backAt is when putBack put the document here; backFrom is where it was
	// ("": not at another name).
	backAt   time.Time
	backFrom string
}

type saveTraces struct {
	now func() time.Time

	mu  sync.Mutex
	m   map[saver]map[place]*trace
	all int
}

func newSaveTraces() *saveTraces {
	return &saveTraces{now: time.Now, m: map[saver]map[place]*trace{}}
}

// get is a copy of what is remembered of rel.
func (s *saveTraces) get(who saver, rel string) (trace, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.m[who][placeOf(rel)]
	if t == nil || s.now().Sub(t.touched) >= tracesKept {
		return trace{}, false
	}
	return *t, true
}

// cameFrom is the name who moved the document at rel away from last.
func (s *saveTraces) cameFrom(who saver, rel string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	from, at := "", time.Time{}
	for _, t := range s.m[who] {
		if d := t.left; d != nil && d.how == leftMoved && d.to == rel && d.at.After(at) {
			from, at = d.from, d.at
		}
	}
	return from
}

// change runs f on rel's trace, making one when make is set, and forgets the
// trace when f leaves nothing in it.
func (s *saveTraces) change(who saver, rel string, make bool, f func(t *trace, now time.Time)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.changeAt(who, placeOf(rel), make, f)
}

func (s *saveTraces) changeAt(who saver, at place, make bool, f func(t *trace, now time.Time)) {
	now := s.now()
	t := s.m[who][at]
	fresh := t == nil
	if fresh {
		if !make {
			return
		}
		t = &trace{}
	}
	f(t, now)
	t.touched = now
	empty := t.refused == nil && t.left == nil && t.backAt.IsZero()
	switch {
	case empty && !fresh:
		s.forget(who, at)
	case !empty && fresh:
		s.room(who, now)
		if s.m[who] == nil {
			s.m[who] = map[place]*trace{}
		}
		s.m[who][at] = t
		s.all++
	}
}

func (s *saveTraces) forget(who saver, at place) {
	if _, ok := s.m[who][at]; !ok {
		return
	}
	delete(s.m[who], at)
	s.all--
	if len(s.m[who]) == 0 {
		delete(s.m, who)
	}
}

// room makes place for one more trace of who.
func (s *saveTraces) room(who saver, now time.Time) {
	oldest := func(of saver) (at place, when time.Time) {
		for p, t := range s.m[of] {
			if when.IsZero() || t.touched.Before(when) {
				at, when = p, t.touched
			}
		}
		return at, when
	}
	if len(s.m[who]) >= tracesOfOne {
		at, _ := oldest(who)
		s.forget(who, at)
	}
	if s.all < tracesOfAll {
		return
	}
	// The person whose oldest is the oldest of all, and what else is past use.
	var last saver
	var lastAt place
	var when time.Time
	for of, traces := range s.m {
		for p, t := range traces {
			if now.Sub(t.touched) >= tracesKept {
				s.forget(of, p)
			}
		}
		if at, w := oldest(of); !w.IsZero() && (when.IsZero() || w.Before(when)) {
			last, lastAt, when = of, at, w
		}
	}
	if s.all >= tracesOfAll {
		s.forget(last, lastAt)
	}
}

// any: something is remembered of who.
func (s *saveTraces) any(who saver) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.m[who]) > 0
}

// follow changes every departure of who that is at rel now.
func (s *saveTraces) follow(who saver, rel string, f func(d *departure)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.m[who] {
		if t.left != nil && t.left.how == leftMoved && t.left.to == rel {
			d := *t.left // get hands out the pointer
			f(&d)
			t.left = &d
		}
	}
}

// ── what a person does to a name ──

type saveLockKey struct{}

// withSaveLock keeps the request's lock for the writes it ends in.
func withSaveLock(ctx context.Context, ifHeader string) context.Context {
	return context.WithValue(ctx, saveLockKey{}, lockMarkOf(ifHeader))
}

func saveLockOf(ctx context.Context) lockMark {
	m, _ := ctx.Value(saveLockKey{}).(lockMark)
	return m
}

// noteMoved: a file went from one name to another.
func (h *Handler) noteMoved(ctx context.Context, p *principal, st *model.Storage, drv storage.Driver, from, to string) {
	who := saverOf(p, st)
	from, to = strings.Trim(from, "/"), strings.Trim(to, "/")
	seen, err := drv.Stat(ctx, to)
	if err != nil {
		return
	}
	h.traces.follow(who, from, func(d *departure) { d.to, d.seen = to, seen })
	var refused *refusedPut
	h.traces.change(who, from, seen.Size > 0, func(t *trace, now time.Time) {
		refused, t.refused = t.refused, nil
		t.backAt = time.Time{}
		if seen.Size > 0 {
			t.left = &departure{how: leftMoved, at: now, from: from, to: to, seen: seen}
		}
	})
	if seen.Size > 0 {
		refused = nil
	}
	// The name has what the person put there.
	h.traces.change(who, to, refused != nil, func(t *trace, _ time.Time) { *t = trace{refused: refused} })
}

// noteTrashed: a file with content went to the trash.
func (h *Handler) noteTrashed(p *principal, st *model.Storage, rel string, node int64) {
	who := saverOf(p, st)
	rel = strings.Trim(rel, "/")
	now := h.traces.now()
	h.traces.follow(who, rel, func(d *departure) {
		if now.Sub(d.at) < saveFor {
			*d = departure{how: leftTrashed, at: now, to: rel, node: node}
		}
	})
	h.traces.change(who, rel, true, func(t *trace, now time.Time) {
		*t = trace{}
		t.left = &departure{how: leftTrashed, at: now, to: rel, node: node}
	})
}

// noteWritten: a PUT, a LOCK of a free name or a COPY wrote size bytes at rel.
// emptied is the document this write emptied, when it did.
func (h *Handler) noteWritten(ctx context.Context, p *principal, st *model.Storage, drv storage.Driver, rel string, size int64, emptied *departure) {
	who, lock := saverOf(p, st), saveLockOf(ctx)
	if size > 0 {
		h.traces.change(who, rel, false, func(t *trace, _ time.Time) { *t = trace{} })
		return
	}
	seen, err := drv.Stat(ctx, rel)
	if err != nil {
		return
	}
	h.traces.change(who, rel, emptied != nil, func(t *trace, now time.Time) {
		t.backAt = time.Time{}
		// An empty file somebody made on purpose is not the refused one. The
		// same lock is the same save, still going.
		if t.refused != nil && !t.refused.lock.same(lock) {
			t.refused = nil
		}
		switch {
		case emptied != nil:
			d := *emptied
			d.at, d.seen, d.lock = now, seen, lock
			t.left = &d
		case t.left == nil:
		case t.left.how == leftEmptied:
			d := *t.left
			d.seen = seen
			t.left = &d
		case now.Sub(t.left.at) < saveStepFor:
			d := *t.left
			d.claimed = true
			t.left = &d
		default:
			t.left = nil
		}
	})
}

// noteUnlocked: the program closed the file, and its save, whatever it was, is
// over.
func (h *Handler) noteUnlocked(p *principal, st *model.Storage, rel string) {
	h.traces.change(saverOf(p, st), rel, false, func(t *trace, _ time.Time) {
		if t.left != nil && (t.left.claimed || t.left.how == leftEmptied) {
			t.left = nil
		}
	})
}

// emptying is the document an empty write is about to replace. finish, called
// once it has, answers how to get it back, nil when there is no way.
func (h *Handler) emptying(ctx context.Context, st *model.Storage, drv storage.Driver, rel string) (finish func() *departure) {
	none := func() *departure { return nil }
	if h.cfg.Versions == nil {
		return none
	}
	if size, there := contentOf(ctx, drv, rel); !there || size == 0 {
		return none
	}
	n := h.nodeAt(ctx, st, rel)
	if n == nil {
		return none
	}
	newest := func() (id, size int64) {
		if vs, err := h.cfg.Store.ListNodeVersions(ctx, n.ID); err == nil && len(vs) > 0 {
			return vs[0].ID, vs[0].Size
		}
		return 0, 0
	}
	before, _ := newest()
	return func() *departure {
		id, size := newest()
		if id == 0 || id == before || size == 0 {
			return nil
		}
		return &departure{how: leftEmptied, node: n.ID, version: id}
	}
}

// ── what the refusal changes ──

// answer is what a step after the refusal is told: the refusal's own status
// where it says what to change, else 409.
func (r refusedPut) answer(rel string) (int, string) {
	status := http.StatusConflict
	switch r.status {
	case http.StatusForbidden, http.StatusRequestEntityTooLarge, http.StatusInsufficientStorage, http.StatusServiceUnavailable:
		status = r.status
	}
	return status, "the content of " + path.Base(rel) + " was refused (" + r.why + "), so this step of the save was not carried out"
}

// sameSave: a request with lock is of the save whose PUT r was. A program that
// lets others write the file as well holds no lock, and there only time tells.
func (h *Handler) sameSave(r refusedPut, lock lockMark) bool {
	return r.lock.same(lock) || (r.lock == lock && h.traces.now().Sub(r.at) < saveStepFor)
}

// contentOf is the size of the file at rel; false when no file is there.
func contentOf(ctx context.Context, drv storage.Driver, rel string) (int64, bool) {
	obj, err := drv.Stat(ctx, rel)
	return obj.Size, err == nil && obj.Kind != storage.KindDirectory
}

// afterRefusedSave answers the steps that follow a refused save. drel is a
// MOVE's or a COPY's destination on dst. A status below 400 is a step that is
// done already.
func (h *Handler) afterRefusedSave(r *http.Request, p *principal, st *model.Storage, rel string, dst *model.Storage, drel string) (int, string) {
	ctx, who := r.Context(), saverOf(p, st)
	t, ok := h.traces.get(who, rel)
	var there trace
	if dst != nil {
		there, _ = h.traces.get(saverOf(p, dst), drel)
	}
	proven := ok && t.refused != nil
	switch {
	case r.Method == http.MethodPut:
		if r.ContentLength != 0 || !proven || !h.sameSave(*t.refused, lockMarkOf(r.Header.Get("If"))) {
			return 0, ""
		}
	case r.Method == http.MethodDelete:
		cleaning := proven && t.refused.lock.same(lockMarkOf(r.Header.Get("If")))
		cleaning = cleaning || (ok && !t.backAt.IsZero() && h.traces.now().Sub(t.backAt) < saveStepFor)
		if !cleaning {
			return 0, ""
		}
	case !proven && there.backFrom == "":
		return 0, ""
	}
	drv, err := h.cfg.Resolver(st.ID)
	if err != nil {
		return http.StatusInternalServerError, "storage driver unavailable"
	}
	size, isFile := contentOf(ctx, drv, rel)
	switch {
	case r.Method == http.MethodPut, r.Method == http.MethodDelete:
		if !isFile || size == 0 {
			return 0, ""
		}
		if t.refused == nil {
			return http.StatusConflict, "the save of " + path.Base(rel) + " was refused and the document was put back; it was not deleted"
		}
		return t.refused.answer(rel)
	case r.Method == "MOVE" && !isFile && there.backFrom == strings.Trim(rel, "/") && there.backFrom != "":
		// The program puts the document back, and it is back.
		if _, back := contentOf(ctx, drv, drel); back && !storage.Exists(ctx, drv, rel) {
			return http.StatusCreated, ""
		}
		return 0, ""
	case !proven || !isFile || size > 0:
		return 0, ""
	case dst == nil: // PROPPATCH
		return t.refused.answer(rel)
	}
	if there.left != nil && (there.left.how == leftMoved || h.traces.now().Sub(there.left.at) < saveStepFor) {
		return t.refused.answer(rel)
	}
	ddrv, err := h.cfg.Resolver(dst.ID)
	if err != nil {
		return http.StatusInternalServerError, "storage driver unavailable"
	}
	if size, isFile := contentOf(ctx, ddrv, drel); isFile && size > 0 {
		return t.refused.answer(rel)
	}
	return 0, ""
}

// stepRefused is a request that was answered with an error. What follows runs
// whether or not the client still waits: one that hung up in the middle of the
// content is a refused save like any other.
func (h *Handler) stepRefused(p *principal, r *http.Request, status int, why string) {
	r = r.WithContext(context.WithoutCancel(r.Context()))
	if st, at := h.filled(r, p); st != nil && at != "" {
		h.noteRefused(r.Context(), p, r, st, at, status, why)
	}
}

// noteRefused is what a refused request leaves behind: the PUT of a file's
// content is remembered, and the document that made room for the new one is
// put back. at is the name the request was to fill, "" for one that fills none.
func (h *Handler) noteRefused(ctx context.Context, p *principal, r *http.Request, st *model.Storage, at string, status int, why string) {
	who := saverOf(p, st)
	drv, err := h.cfg.Resolver(st.ID)
	if err != nil {
		return
	}
	content := r.Method == http.MethodPut && r.ContentLength != 0
	if r.Method == http.MethodPut {
		// A refused empty PUT says nothing about an empty file. On a document
		// it is remembered for the DELETE that cleans up after it.
		if size, there := contentOf(ctx, drv, at); there && (content || size > 0) {
			if why = strings.TrimSpace(why); why == "" {
				why = strings.ToLower(http.StatusText(status))
			}
			if len(why) > whyKept {
				why = strings.ToValidUTF8(why[:whyKept], "")
			}
			lock := lockMarkOf(r.Header.Get("If"))
			h.traces.change(who, at, true, func(t *trace, now time.Time) {
				if !content && t.refused != nil && t.refused.lock == lock {
					return // the content's own refusal says why
				}
				t.refused = &refusedPut{at: now, status: status, why: why, lock: lock}
			})
		}
	}
	h.putBack(ctx, p, st, drv, at, r, content || r.Method == "LOCK")
}

// storageFor is findStorage's answer. The refusal may be that the person has
// lost every right on the storage, and then that is none: it is one they did
// something on a moment ago.
func (h *Handler) storageFor(ctx context.Context, p *principal, name string) *model.Storage {
	if st, _, err := h.findStorage(ctx, p, name); err == nil && st != nil {
		return st
	}
	st, err := storageref.Resolve(ctx, h.cfg.Store, name)
	if err != nil || st == nil || !st.Enabled || !h.traces.any(saverOf(p, st)) {
		return nil
	}
	return st
}

// filled is the storage and the name a request is to put a file at, nil for
// none.
func (h *Handler) filled(r *http.Request, p *principal) (*model.Storage, string) {
	at := r.URL.Path
	switch r.Method {
	case http.MethodPut, "LOCK":
	case http.MethodDelete:
		// The document moved aside is not deleted, and the save ends here.
		name, rel, ok := splitDavPath(at)
		if !ok {
			return nil, ""
		}
		st := h.storageFor(r.Context(), p, name)
		if st == nil {
			return nil, ""
		}
		return st, h.traces.cameFrom(saverOf(p, st), strings.Trim(rel, "/"))
	case "MOVE", "COPY":
		var ok bool
		if at, ok = destinationPath(r); !ok {
			return nil, ""
		}
	default:
		return nil, ""
	}
	name, rel, ok := splitDavPath(at)
	if !ok || name == "" || rel == "" {
		return nil, ""
	}
	return h.storageFor(r.Context(), p, name), strings.Trim(rel, "/")
}

// putBack gives the name at its document back after the step that was to fill
// it was refused. Nothing with content is ever replaced: what is at the name is
// nothing, or the empty file this save made there.
//
// writing: the step was to write in the file at the name, or to lock it for that.
//
// It undoes what this person did a moment ago, so it asks for no permission of
// its own: the refusal may be that they have none any more, and the document
// would stay where no program looks for it.
func (h *Handler) putBack(ctx context.Context, p *principal, st *model.Storage, drv storage.Driver, at string, r *http.Request, writing bool) {
	t, ok := h.traces.get(saverOf(p, st), at)
	if !ok || t.left == nil || st.ReadOnly {
		return
	}
	d, now := *t.left, h.traces.now()
	fresh := now.Sub(d.at) < saveStepFor
	lock := lockMarkOf(r.Header.Get("If"))
	// A program that holds a lock may write for as long as it likes.
	claimed := d.claimed && (lock != lockMark{} || now.Sub(d.at) < saveFor)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	here, err := drv.Stat(ctx, at)
	free := storage.Absent(err)
	switch {
	case err != nil && !free, err == nil && (here.Kind == storage.KindDirectory || here.Size > 0):
		return
	case d.how == leftEmptied:
		if !writing || free || !(fresh || d.lock.same(lock)) ||
			storage.StillAsSeen(ctx, drv, at, d.seen) != nil { // and again in the file's turn
			return
		}
		err = h.restoreEmptied(ctx, st, d, protocolsync.StillAsSeen(drv, at, d.seen))
	case !free && (!(writing && claimed) || h.lockedByAnother(ctx, p, st, at)):
		return
	case free && !fresh && !claimed && !(r.Method == "MOVE" && d.how == leftMoved && h.savedWith(ctx, p, st, drv, r, d, now)):
		return
	case d.how == leftMoved:
		if storage.StillAsSeen(ctx, drv, d.to, d.seen) != nil || h.lockedByAnother(ctx, p, st, d.to) {
			return
		}
		if err = h.clearEmpty(ctx, st, drv, at, here, free); err == nil {
			err = h.moveBack(ctx, st, drv, d.to, at)
		}
	case d.how == leftTrashed:
		if h.cfg.Untrash == nil {
			return
		}
		if err = h.clearEmpty(ctx, st, drv, at, here, free); err == nil {
			err = h.cfg.Untrash(ctx, st.ID, d.node)
		}
		if err == nil && d.to != at { // it was moved aside, and deleted there
			err = h.moveBack(ctx, st, drv, d.to, at)
		}
	}
	if err != nil {
		slog.Warn("dav: a refused save's document was not put back", slog.Int64("storage", st.ID),
			slog.String("path", at), slog.String("err", err.Error()))
		return
	}
	slog.Info("dav: a save was refused, the document is back at its name",
		slog.Int64("storage", st.ID), slog.String("path", at))
	h.traces.change(saverOf(p, st), at, true, func(t *trace, now time.Time) {
		t.left, t.backAt, t.backFrom = nil, now, d.to
	})
}

// savedWith: r moves a file proven empty, whose content was refused as part of
// the save d left for.
func (h *Handler) savedWith(ctx context.Context, p *principal, st *model.Storage, drv storage.Driver, r *http.Request, d departure, now time.Time) bool {
	_, rel, _ := splitDavPath(r.URL.Path)
	t, ok := h.traces.get(saverOf(p, st), rel)
	if !ok || t.refused == nil || (now.Sub(d.at) >= saveFor && now.Sub(t.refused.at) >= saveStepFor) {
		return false
	}
	size, there := contentOf(ctx, drv, rel)
	return there && size == 0
}

// clearEmpty takes away the empty file the save had made on the name. In the
// file's turn: a file somebody else is writing there is not taken for it.
func (h *Handler) clearEmpty(ctx context.Context, st *model.Storage, drv storage.Driver, rel string, seen storage.Object, free bool) error {
	if free {
		return nil
	}
	del, ok := drv.(storage.Deleter)
	if !ok {
		return storage.ErrUnsupported
	}
	done, err := writehook.Turn(ctx, st.ID, rel)
	if err != nil {
		return err
	}
	defer done()
	return h.sync.Purge(ctx, st, rel, func(ctx context.Context) error {
		if err := del.Delete(ctx, rel); err != nil && !storage.Gone(err) {
			return err
		}
		return nil
	}, func(ctx context.Context) error { return storage.StillAsSeen(ctx, drv, rel, seen) })
}

func (h *Handler) moveBack(ctx context.Context, st *model.Storage, drv storage.Driver, from, to string) error {
	mv, ok := drv.(storage.Mover)
	if !ok {
		return storage.ErrUnsupported
	}
	return h.sync.Relocate(ctx, st, from, to, func(ctx context.Context) error { return mv.Move(ctx, from, to) },
		h.sync.StillFree(st, drv, to, from))
}

// lockedByAnother: somebody else is editing rel, or nobody can say.
func (h *Handler) lockedByAnother(ctx context.Context, p *principal, st *model.Storage, rel string) bool {
	l, err := h.cfg.Locks.On(ctx, time.Now(), filelock.At(st.ID, rel))
	return err != nil || (l != nil && (p.User == nil || l.HolderUserID != p.User.ID))
}

// restoreEmptied writes the content back that an empty PUT replaced. The empty
// state is not kept as a version: nobody asked for it. still is asked once the
// restore has the file's turn: it may have waited there for somebody else's
// save, which no version would hold.
func (h *Handler) restoreEmptied(ctx context.Context, st *model.Storage, d departure, still protocolsync.Check) error {
	if err := h.cfg.Versions.Restore(versioning.WithoutSnapshot(ctx), d.node, d.version, false, writehook.Still(still)); err != nil {
		return err
	}
	if n, err := h.cfg.Store.GetNode(ctx, d.node); err == nil && n != nil {
		empty := int64(0)
		n.PrevSize = &empty
		h.sync.IndexNode(ctx, n)
		writehook.OnFileWritten(ctx, st.ID, n, writehook.OriginDAV, writehook.Replaced,
			map[string]any{"restored_version_id": d.version})
	}
	return nil
}

// nodeAt is the catalogue's row of the file at rel, nil for none.
func (h *Handler) nodeAt(ctx context.Context, st *model.Storage, rel string) *model.Node {
	n, err := h.cfg.Store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, rel))
	if err != nil || n == nil || n.Type != model.NodeTypeFile {
		return nil
	}
	return n
}
