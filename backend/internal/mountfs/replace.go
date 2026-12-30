package mountfs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/localname"
)

// A save that replaces the document (GitHub #203).
//
// Word, PowerPoint and Excel never write into the document they have open.
// They write a new file beside it, rename the document out of the way, rename
// the new file onto its name and delete the old one; Windows' ReplaceFile and
// editors that keep a backup do the same or half of it. None of those steps
// writes over anything, so what save.go compares never came up: whoever saved
// second put somebody else's save in the trash, and nobody was told.
// One rename over the document is made of the same steps here (FS.over).
//
// So this file remembers two things. Which version of a document each program
// here last had: the one it read, or the one it saved. And, for a file made
// here, which program made it and when it began to write it. When such a file
// takes the name a document has just left, the document that left has to be the
// version its program had. When it is not, it is somebody else's save, and it
// is kept as `plan (conflict 2026-12-20 15.04).docx`.
//
// ⚠⚠ The other version gets the second name here, not this one, unlike in
// save.go. The program has replaced the document and goes on from there: it
// opens the name again, and its next save replaces what is there. Given
// somebody else's version under that name, it would take it for its own and
// write over it at its next save, this time for good. The document's own
// record (its history, shares and comments) stays with the name in both cases.
//
// ⚠ The question is asked when the new file is about to take the name. The
// document stands under a name nobody else knows then, so nothing changes
// between the answer and what is done about it. The other version has its
// second name before the new file has the first one. When it cannot be given
// one, nothing is replaced: the document goes back to its name, and the
// program is told that its save failed.

// replaceWindow is how long after a document left its name a new file under it
// is taken for its next save, the time its upload takes left out. The server
// joins the same steps for as long (protocolsync.ReplaceWindow), uploads
// included.
var replaceWindow = 2 * time.Minute

// deleteFirst is how long after a document was deleted a new file that is
// renamed onto its name is still the one it was deleted for. macOS makes two
// requests over SMB of a rename onto a taken name, one right after the other:
// a delete and a rename (filex-windows-lab run 52545298747). Taken as they
// came, they put the document in the trash with its history, its shares and
// whatever somebody else had saved in it. A person who deletes a document and
// gives another its name takes longer.
const deleteFirst = 5 * time.Second

type processKey struct{}

// asProcess marks ctx as a call of the program pid; 0 is one nobody could name.
func asProcess(ctx context.Context, pid int) context.Context {
	return context.WithValue(ctx, processKey{}, pid)
}

func processIn(ctx context.Context) int {
	pid, _ := ctx.Value(processKey{}).(int)
	return pid
}

// reading is one version of a file, and what is known here of its bytes.
type reading struct {
	ver cliclient.FileVersion

	mu sync.Mutex
	// sum is the digest of all of it, blocks those of the blocks that went
	// through here. Either may be missing.
	sum    []byte
	blocks map[int64][sha256.Size]byte
}

// saw keeps the digest of one block. Files too large to be compared are left
// alone: hashing a film costs more than playing it.
func (r *reading) saw(idx int64, data []byte) {
	if r.ver.Size > compareMax {
		return
	}
	r.mu.Lock()
	_, known := r.blocks[idx]
	r.mu.Unlock()
	if known {
		return
	}
	sum := sha256.Sum256(data)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.blocks == nil {
		r.blocks = map[int64][sha256.Size]byte{}
	}
	r.blocks[idx] = sum
}

// dated is r under another date.
func (r *reading) dated(ver cliclient.FileVersion) *reading {
	r.mu.Lock()
	defer r.mu.Unlock()
	return &reading{ver: ver, sum: r.sum, blocks: maps.Clone(r.blocks)}
}

// holds compares r's bytes with those of all, a version read whole (wholeOf).
// known is false when too little of r was seen to tell.
func (r *reading) holds(all *reading, blocks int64) (same, known bool) {
	if r == nil {
		return false, false
	}
	if r.ver.Size != all.ver.Size {
		return false, true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sum != nil {
		return bytes.Equal(r.sum, all.sum), true
	}
	for idx, sum := range r.blocks {
		if sum != all.blocks[idx] {
			return false, true
		}
	}
	whole := int64(len(r.blocks)) == blocks
	return whole, whole
}

// basis is a version one program had of a document, from since on.
type basis struct {
	of      *reading
	since   time.Time
	holders int // its open files that read it
}

// made is a file that was created through this mount.
type made struct {
	by int
	// begun is when its first byte was written: what its program knew of the
	// document it is a new copy of, it knew by then.
	begun time.Time
	wrote bool
	of    *reading // as it was uploaded last
	// sent and landed are when that upload began and ended.
	sent, landed time.Time
}

// departed is a document that was renamed away from its name.
type departed struct {
	to    string
	ver   cliclient.FileVersion
	known bool // ver is what it was when it left: the server looked
	at    time.Time
	// now is what it is under its new name, when known; own, that it was the
	// version this mount named itself, and not the one the server had just then.
	now *cliclient.FileVersion
	own bool
}

// copied is somebody else's version of a document, and the name it was given.
type copied struct {
	of   cliclient.FileVersion
	name string
	at   time.Time
}

// ledger is what this file remembers. Its lock is a leaf: nothing is waited
// for, and no other lock is taken, while it is held.
type ledger struct {
	mu sync.Mutex
	// based: a document's path, then a program, then the versions it had of
	// it, the newest last. bases is how many of those there are, at most.
	based map[string]map[int][]*basis
	bases int
	made  map[string]*made
	left  map[string]*departed
	// kept is the last version kept beside each document: a program that has
	// to try its save again makes no second copy of it.
	kept map[string]*copied
	// own is the last version of each document that was saved here.
	own map[string]*ownSave
	// binned is a document a program here had, deleted here a moment ago.
	binned map[string]binned
	// asides are the names documents were given to make room for their next
	// version, which has come since.
	asides map[string]time.Time
}

type binned struct {
	id int64
	at time.Time
}

type ownSave struct {
	ver cliclient.FileVersion
	at  time.Time
}

func newLedger() *ledger {
	return &ledger{
		based: map[string]map[int][]*basis{}, made: map[string]*made{},
		left: map[string]*departed{}, kept: map[string]*copied{}, own: map[string]*ownSave{},
		binned: map[string]binned{}, asides: map[string]time.Time{},
	}
}

const (
	// ledgerMax bounds what is remembered of each kind: past it, the oldest
	// goes.
	ledgerMax = 4096
	basesMax  = 4
)

// oldest drops the oldest quarter of m when it is full.
func oldest[K comparable, V any](m map[K]V, at func(V) time.Time) {
	if len(m) < ledgerMax {
		return
	}
	keys := slices.Collect(maps.Keys(m))
	slices.SortFunc(keys, func(a, b K) int { return at(m[a]).Compare(at(m[b])) })
	for _, k := range keys[:ledgerMax/4] {
		delete(m, k)
	}
}

// read records that pid read r at p, and answers the basis for the open file
// to let go of; nil when the program goes on having an older version, because
// it still has that one open.
func (l *ledger) read(p string, pid int, r *reading) *basis {
	l.mu.Lock()
	defer l.mu.Unlock()
	had := l.based[p][pid]
	for _, b := range had {
		if b.holders > 0 && !b.of.ver.Same(r.ver) {
			return nil
		}
	}
	if n := len(had); n > 0 && had[n-1].of == r {
		had[n-1].holders++
		return had[n-1]
	}
	b := &basis{of: r, since: time.Now(), holders: 1}
	l.put(p, pid, append(had, b))
	return b
}

func (l *ledger) letGo(b *basis) {
	l.mu.Lock()
	b.holders--
	l.mu.Unlock()
}

// saved records that pid saved r at p: the version it has from here on,
// whatever it still has open.
func (l *ledger) saved(p string, pid int, r *reading) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.put(p, pid, []*basis{{of: r, since: time.Now()}})
	l.saves(p, r)
}

func (l *ledger) saves(p string, r *reading) {
	oldest(l.own, func(o *ownSave) time.Time { return o.at })
	l.own[p] = &ownSave{r.ver, time.Now()}
}

// isOurs reports whether ver of the document p was saved here.
func (l *ledger) isOurs(p string, ver cliclient.FileVersion) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	o := l.own[p]
	return o != nil && (o.ver.Same(ver) || o.ver.SameBytes(ver))
}

// documentsIn are the documents in the folder d programs here have had, and
// the versions they had of them.
func (l *ledger) documentsIn(d string) map[string][]cliclient.FileVersion {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string][]cliclient.FileVersion{}
	for p, programs := range l.based {
		if path.Dir(p) != d {
			continue
		}
		for _, had := range programs {
			for _, b := range had {
				out[p] = append(out[p], b.of.ver)
			}
		}
	}
	return out
}

func (l *ledger) put(p string, pid int, had []*basis) {
	if len(l.based[p][pid]) == 0 {
		if l.bases >= ledgerMax {
			l.forget()
		}
		l.bases++
	}
	if l.based[p] == nil {
		l.based[p] = map[int][]*basis{}
	}
	l.based[p][pid] = had[max(0, len(had)-basesMax):]
}

// forget drops the oldest of what programs had, but nothing an open file
// holds. A program that has read more than its share pays for it first: one
// that goes through every file, as a virus scanner does, would otherwise push
// out the document somebody is writing.
func (l *ledger) forget() {
	type entry struct {
		p    string
		pid  int
		last time.Time
	}
	share, all := map[int]int{}, []entry{}
	for p, programs := range l.based {
		for pid, had := range programs {
			share[pid]++
			if !slices.ContainsFunc(had, func(b *basis) bool { return b.holders > 0 }) {
				all = append(all, entry{p, pid, had[len(had)-1].since})
			}
		}
	}
	greedy := func(e entry) bool { return share[e.pid] > ledgerMax/4 }
	slices.SortFunc(all, func(a, b entry) int {
		if greedy(a) != greedy(b) {
			if greedy(a) {
				return -1
			}
			return 1
		}
		return a.last.Compare(b.last)
	})
	for _, e := range all[:min(len(all), ledgerMax/4)] {
		delete(l.based[e.p], e.pid)
		if len(l.based[e.p]) == 0 {
			delete(l.based, e.p)
		}
	}
	l.bases = 0
	for _, programs := range l.based {
		l.bases += len(programs)
	}
}

// basisOf is the version pid had of p at the time at, in every reading of it;
// nil when it never had one.
func (l *ledger) basisOf(p string, pid int, at time.Time) []*reading {
	l.mu.Lock()
	defer l.mu.Unlock()
	had := l.based[p][pid]
	if len(had) == 0 {
		return nil
	}
	b := had[0]
	for _, next := range had[1:] {
		if !next.since.After(at) {
			b = next
		}
	}
	out := []*reading{b.of}
	for _, o := range had {
		if o != b && o.of.ver.Same(b.of.ver) {
			out = append(out, o.of)
		}
	}
	return out
}

func (l *ledger) create(p string, pid int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.make(p, pid)
}

func (l *ledger) make(p string, pid int) {
	oldest(l.made, func(m *made) time.Time { return m.begun })
	l.made[p] = &made{by: pid, begun: time.Now()}
}

// begins is pid writing the file at p from its first byte on: it is as good as
// made here. anew: it has just been emptied, whatever was known of it.
func (l *ledger) begins(p string, pid int, anew bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if anew || l.made[p] == nil {
		l.make(p, pid)
	}
}

// madeFor reports whether the file at p was made here by a program that has
// had the document doc.
func (l *ledger) madeFor(p, doc string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := l.made[p]
	return m != nil && len(l.based[doc][m.by]) > 0
}

// wrote is the first write of an open file at p.
func (l *ledger) wrote(p string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if m := l.made[p]; m != nil && !m.wrote {
		m.wrote, m.begun = true, time.Now()
	}
}

// uploaded is a save at p, by the programs that wrote it, begun at sent.
func (l *ledger) uploaded(p string, by []int, r *reading, sent time.Time) {
	for _, pid := range by {
		l.saved(p, pid, r)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.saves(p, r)
	if m := l.made[p]; m != nil {
		m.of, m.sent, m.landed = r, sent, time.Now()
	}
}

// departure is the document that left the name p a moment before at, if one did.
func (l *ledger) departure(p string, at time.Time) *departed {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.gone(p, at, nil)
}

// gone is departure for the file m, whose rename to p was asked for at at. The
// time its upload took does not count.
func (l *ledger) gone(p string, at time.Time, m *made) *departed {
	d := l.left[p]
	if d == nil {
		return nil
	}
	if at.Sub(d.at) > replaceWindow {
		if m == nil || m.landed.Before(d.at) || m.sent.Sub(d.at) > replaceWindow || at.Sub(m.landed) > replaceWindow {
			return nil
		}
	}
	was := *d
	return &was
}

// away reports whether the document p left its name and nothing has it again;
// late, that this was longer ago than a save takes.
func (l *ledger) away(p string, at time.Time) (left, late bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	d := l.left[p]
	return d != nil, d != nil && at.Sub(d.at) > replaceWindow
}

// aside reports whether p is the name a document was given a moment ago to make
// room for its next version.
func (l *ledger) aside(p string, at time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, d := range l.left {
		if d.to == p && at.Sub(d.at) <= replaceWindow {
			return true
		}
	}
	return false
}

// settled: something has the name p again.
func (l *ledger) settled(p string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if d := l.left[p]; d != nil {
		oldest(l.asides, func(at time.Time) time.Time { return at })
		l.asides[d.to] = time.Now()
	}
	delete(l.left, p)
}

// about answers what is known before from is renamed to to: how the file was
// made, if it was made here, whether a program here has it, and the document
// that has just left the name it gets.
func (l *ledger) about(from, to string, at time.Time) (m *made, read bool, gone *departed) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if had := l.made[from]; had != nil {
		was := *had
		m = &was
	}
	return m, len(l.based[from]) > 0, l.gone(to, at, m)
}

// moved is a rename that went through. The versions programs had stay with the
// old name: a program saves to a name, and that is where it will come back.
// Everything under a renamed folder goes along.
func (l *ledger) moved(from, to string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.made, to)
	if m := l.made[from]; m != nil {
		l.made[to] = m
		delete(l.made, from)
	}
	for _, d := range l.left {
		if within(d.to, from) {
			d.to = to + strings.TrimPrefix(d.to, from)
		}
	}
	rekey(l.made, from, to)
	rekey(l.based, from, to)
	rekey(l.left, from, to)
}

// rekey moves the entries under the folder from, not the one at it.
func rekey[V any](m map[string]V, from, to string) {
	moved := map[string]V{}
	for p, v := range m {
		if strings.HasPrefix(p, from+"/") {
			moved[to+strings.TrimPrefix(p, from)] = v
			delete(m, p)
		}
	}
	for p, v := range moved {
		m[p] = v
	}
}

// cameBack: the document d has its name p again, by the rename was. If it is
// still what left, the programs that had it have it. An object store dated it
// anew twice, and without this it would look like somebody else's save.
func (l *ledger) cameBack(p string, d, was *departed) {
	if !d.known || !was.own {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, had := range l.based[p] {
		for _, b := range had {
			if b.of.ver.Same(d.ver) {
				b.of = b.of.dated(*was.now)
			}
		}
	}
	if c := l.kept[p]; c != nil && c.of.Same(d.ver) {
		c.of = *was.now
	}
}

func (l *ledger) leaves(p string, d *departed) {
	l.mu.Lock()
	defer l.mu.Unlock()
	oldest(l.left, func(d *departed) time.Time { return d.at })
	l.left[p] = d
}

// arrived: the file made at from is the document p now. The name it was made
// under means nothing any more, and may be used for the next one.
func (l *ledger) arrived(from, p string) {
	l.mu.Lock()
	delete(l.made, p)
	delete(l.based, from)
	l.mu.Unlock()
}

func (l *ledger) removed(p string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.made, p)
	for q, d := range l.left {
		if within(d.to, p) {
			delete(l.left, q) // in the trash: there is no name to keep it by
		}
	}
}

// madeBeside reports whether a program that has had the document p has made a
// file beside it, or in a folder beside it (macOS makes one for a save): its
// next version, maybe. ⚠ Not of an editor's backup, the
// document's former self under another name: the document will be renamed to
// that name again at the next save, and does not replace the backup.
func (l *ledger) madeBeside(p string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Since(l.asides[p]) <= replaceWindow {
		return false
	}
	for q, m := range l.made {
		in := path.Dir(q)
		if q != p && (in == path.Dir(p) || path.Dir(in) == path.Dir(p)) && len(l.based[p][m.by]) > 0 {
			return true
		}
	}
	return false
}

func (l *ledger) bins(p string, id int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	oldest(l.binned, func(b binned) time.Time { return b.at })
	l.binned[p] = binned{id, time.Now()}
}

// replacedInTwo answers the document that was deleted to make room for the
// file at from, whose rename to its name was asked for at at; 0 for none.
func (l *ledger) replacedInTwo(from, p string, at time.Time) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, was := l.binned[p]
	delete(l.binned, p)
	if !was || l.made[from] == nil || at.Sub(b.at) > deleteFirst {
		return 0
	}
	return b.id
}

// keeps records that c is kept beside p; copyOf answers the last one.
func (l *ledger) keeps(p string, c *copied) {
	l.mu.Lock()
	defer l.mu.Unlock()
	oldest(l.kept, func(c *copied) time.Time { return c.at })
	l.kept[p] = c
}

func (l *ledger) copyOf(p string) *copied {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.kept[p]
}

// sees records that this open file's program has the version it reads.
func (h *File) sees() {
	if h.own != nil {
		return
	}
	c := h.c
	c.mu.Lock()
	r, p, own := c.now, c.path, c.dirty || !c.there
	c.mu.Unlock()
	if own || h.seen.Load() == r {
		return
	}
	h.seeing.Lock()
	defer h.seeing.Unlock()
	if h.seen.Load() == r || h.closed.Load() {
		return
	}
	if h.basis != nil {
		c.fs.ledger.letGo(h.basis)
	}
	h.basis = c.fs.ledger.read(p, h.by, r)
	h.seen.Store(r)
}

// forgets lets go of it, when the file is closed.
func (h *File) forgets() {
	h.seeing.Lock()
	defer h.seeing.Unlock()
	if h.basis != nil {
		h.c.fs.ledger.letGo(h.basis)
		h.basis = nil
	}
}

// move renames src to dst on the server and answers which version of the file
// that was. The server is told which one is meant, and renames no other: mine
// when that is what this mount put there, else, for a document some program
// here has (asked), the one it holds now. What it holds is not evidence of
// what was renamed: only a server that says it looked makes the answer known.
func (f *FS) move(ctx context.Context, src, dst string, mine *reading, asked bool) (*departed, error) {
	for n := 0; ; n++ {
		d, expect, own := &departed{}, "", false
		if n == 0 && mine != nil {
			d.ver, expect = mine.ver, mine.ver.Expect()
			own = expect != ""
		}
		if !own && asked && n < 4 { // the last try asks nothing
			var err error
			if d.ver, _, err = f.version(ctx, src); err == nil {
				expect, _ = f.expect(ctx, src, d.ver)
			}
		}
		t, err := f.cfg.Client.MoveIf(ctx, src, dst, expect)
		if expect != "" && errors.Is(err, cliclient.ErrPreconditionFailed) {
			continue // it is another one by now
		}
		if err != nil {
			return nil, err
		}
		d.at = time.Now()
		if t.Version != nil && t.Version.Size == d.ver.Size {
			d.now, d.known, d.own = t.Version, true, own
		}
		return d, nil
	}
}

// landed is what a program has of the file at remote, which it has just put
// there: of, under the date the rename gave it. was is that rename.
//
// ⚠ Not simply what is there when it is asked: somebody may have saved in
// between, and taken for the program's own that save would be replaced without
// a word by its next one.
func (f *FS) landed(ctx context.Context, remote string, of *reading, was *departed) *reading {
	if of == nil {
		return nil
	}
	if was.own {
		return of.dated(*was.now)
	}
	ver, _, err := f.version(ctx, remote)
	if err != nil || ver.Size != of.ver.Size {
		return of
	}
	if of.ver.SameForSure(ver) || of.ver.SameBytes(ver) || ver.Size > compareMax {
		return of.dated(ver)
	}
	all, _, err := f.wholeOf(ctx, remote)
	if err != nil || !bytes.Equal(all.sum, of.sum) {
		return of
	}
	return of.dated(all.ver)
}

// creating is a program writing the document p anew, after it renamed the old
// one to its backup's name.
func (f *FS) creating(ctx context.Context, p string, by int) error {
	asked := time.Now()
	if f.ledger.departure(p, asked) == nil {
		return nil
	}
	f.moving.Lock()
	defer f.moving.Unlock()
	d := f.ledger.departure(p, asked)
	if d == nil {
		return nil
	}
	if err := f.replacing(ctx, p, d, by, asked, nil); err != nil {
		return err
	}
	f.ledger.settled(p)
	return nil
}

// replacing asks whether the document d, which left the name p, is somebody
// else's save, and keeps it if so, before a file the program by began to write
// at begun takes the name. mine is that file, when it is written already. An
// error means nothing may take the name. The caller holds moving.
func (f *FS) replacing(ctx context.Context, p string, d *departed, by int, begun time.Time, mine *reading) error {
	had := f.ledger.basisOf(p, by, begun)
	if len(had) == 0 {
		return nil // it never opened the document: it means to replace it
	}
	if !f.isAnother(ctx, d, had, mine) {
		return nil
	}
	err := f.keepOther(ctx, p, d)
	if err == nil {
		return nil
	}
	if perr := f.putBack(ctx, p, d); perr != nil {
		f.notice(fmt.Sprintf("%s changed on the server while it was open here, and the other version could not be kept beside it (%v). It was not saved: the other version is %s", p, err, d.to))
		return err
	}
	f.notice(fmt.Sprintf("%s changed on the server while it was open here, and the other version could not be kept beside it (%v). It was not saved: %s is the other version", p, err, p))
	return err
}

// putBack gives the document its name again.
func (f *FS) putBack(ctx context.Context, p string, d *departed) error {
	aside := d.to
	_, release := f.hold(aside)
	defer release()
	src, _ := f.remoteOf(aside)
	dst, _ := f.remoteOf(p)
	was, err := f.move(ctx, src, dst, d.stood(), false)
	if err != nil {
		return err
	}
	f.moveOpen(aside, p)
	f.Forget(aside)
	f.Forget(p)
	f.ledger.settled(p)
	f.ledger.moved(normalize(aside), p)
	f.ledger.cameBack(p, d, was)
	return nil
}

// stood is the document as it was put under the name it left for, to name it by
// when it goes back; nil when that is not known.
func (d *departed) stood() *reading {
	if !d.known {
		return nil
	}
	return &reading{ver: *d.now}
}

// isAnother reports whether d is none of the versions in had, nor mine.
func (f *FS) isAnother(ctx context.Context, d *departed, had []*reading, mine *reading) bool {
	remote, _ := f.remoteOf(d.to)
	if !d.known {
		ver, _, err := f.version(ctx, remote)
		if err != nil {
			return Classify(err) != ErrNotFound
		}
		d.ver = ver
	}
	same, alike := false, mine != nil && mine.ver.Size == d.ver.Size
	for _, r := range had {
		if r.ver.SameForSure(d.ver) || r.ver.SameBytes(d.ver) || (d.now != nil && r.ver.SameBytes(*d.now)) {
			return false
		}
		same = same || r.ver.Same(d.ver)
		alike = alike || r.ver.Size == d.ver.Size
	}
	// Dated anew, or with a date two saves can share: the bytes say.
	if alike && d.ver.Size <= compareMax {
		all, blocks, err := f.wholeOf(ctx, remote)
		// Not when somebody has written to it under its new name since: that
		// is not what left.
		if err == nil && (d.now == nil || d.now.Same(all.ver)) {
			if equal, _ := mine.holds(all, blocks); equal {
				return false
			}
			for _, r := range had {
				if equal, known := r.holds(all, blocks); known {
					return !equal
				}
			}
		}
	}
	return !same
}

// wholeOf reads the file at remote for its digests: of all of it, and of each
// of its blocks.
func (f *FS) wholeOf(ctx context.Context, remote string) (*reading, int64, error) {
	ver, _, err := f.version(ctx, remote)
	if err != nil {
		return nil, 0, err
	}
	r := &reading{ver: ver, blocks: map[int64][sha256.Size]byte{}}
	h, bs := sha256.New(), f.cfg.BlockSize
	n := int64(0)
	for off := int64(0); off < ver.Size; off += bs {
		b, err := f.cfg.Client.ReadRangeOf(ctx, remote, off, min(bs, ver.Size-off), ver)
		if err != nil {
			return nil, 0, err
		}
		h.Write(b)
		r.blocks[n] = sha256.Sum256(b)
		n++
	}
	r.sum = h.Sum(nil)
	return r, n, nil
}

// keepOther keeps somebody else's version of the document p, which stands at
// d.to until the program that replaces it deletes it, beside the document. It
// is copied, so that the document's record goes back to its name with that
// delete, as after every such save (protocolsync, replacesave.go).
func (f *FS) keepOther(ctx context.Context, p string, d *departed) error {
	src, _ := f.remoteOf(d.to)
	if had := f.ledger.copyOf(p); had != nil && f.keeps(ctx, had, src, d.ver) {
		return nil // an earlier try of this save kept it, and said so
	}
	name, err := f.beside(p, func(dst string) error {
		_, err := f.cfg.Client.Copy(ctx, src, dst)
		return err
	})
	if err != nil {
		return err
	}
	f.ledger.keeps(p, &copied{of: d.ver, name: name, at: time.Now()})
	// Now, and not after the new file has the name: then that is the last save.
	f.tellOther(ctx, p, path.Base(name), true)
	f.notice(fmt.Sprintf("%s changed on the server while it was open here. Both are kept: %s is the version saved here, and the other one is now %s", p, p, name))
	return nil
}

// keeps reports whether the copy c is there and holds the version ver, which
// stands at remote.
func (f *FS) keeps(ctx context.Context, c *copied, remote string, ver cliclient.FileVersion) bool {
	at, _ := f.remoteOf(c.name)
	now, _, err := f.version(ctx, at)
	if err != nil || now.Size != ver.Size {
		return false
	}
	if c.of.SameForSure(ver) || now.SameBytes(ver) {
		return true
	}
	if ver.Size > compareMax {
		return c.of.Same(ver)
	}
	theirs, _, err := f.wholeOf(ctx, remote)
	if err != nil {
		return false
	}
	kept, _, err := f.wholeOf(ctx, at)
	return err == nil && bytes.Equal(kept.sum, theirs.sum)
}

// beside gives a second version of the document p a name next to it: put is
// called with one after the other until one is free.
func (f *FS) beside(p string, put func(dst string) error) (string, error) {
	at := time.Now()
	for n := 1; ; n++ {
		name := path.Join(path.Dir(p), localname.Conflict(path.Base(p), at, n))
		dst, _ := f.remoteOf(name)
		err := put(dst)
		if n < 50 && Classify(err) == ErrExists {
			continue
		}
		if err == nil {
			f.Forget(name)
		}
		return name, err
	}
}
