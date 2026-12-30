package mountsmb

import (
	"context"
	"errors"
	"os"
	"path"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/smbserve"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

// A save whose upload takes longer than the system waits.
//
// A program that saves through a new file renames the document out of the way,
// and the new file onto its name. mountfs waits for the new file's upload
// first, or the document would have no name on the server meanwhile. macOS gives
// up on an answer after 120 seconds: the program was told "timed out", and the
// document left its name all the same (filex-windows-lab run 52409917684).
// Refusing the rename instead would refuse every save of a document that is
// large for its line, because a program writes a new file at every try.
//
// So a rename or a delete that has to wait for an upload is done here at once
// and on the server when the upload has arrived. Until then the drive
// shows the names as the program left them, and the server has the document
// under its name with its earlier content. When the new version does not
// arrive, the document keeps that, and the person is told.

// defers reports whether this system does not wait as long as an upload takes.
func defers() bool { return runtime.GOOS == "darwin" }

// step is a rename that is still to be done on the server, or a delete when to
// is "". Its names are those after the steps before it.
type step struct{ from, to string }

type steps []step

// under is p's path in dir, "" for dir itself.
func under(p, dir string) (rest string, ok bool) {
	p, dir = norm.NFC.String(p), norm.NFC.String(dir)
	if p == dir {
		return "", true
	}
	if strings.HasPrefix(p, dir+"/") {
		return p[len(dir):], true
	}
	return "", false
}

// real is where the file shown at p is on the server; false when nothing is
// shown there.
func (q steps) real(p string) (string, bool) {
	for i := len(q) - 1; i >= 0; i-- {
		if q[i].to != "" {
			if rest, ok := under(p, q[i].to); ok {
				p = q[i].from + rest
				continue
			}
		}
		if _, ok := under(p, q[i].from); ok {
			return "", false
		}
	}
	return p, true
}

// shown is the name the file at p on the server has here; false when it has
// none.
func (q steps) shown(p string) (string, bool) {
	for _, s := range q {
		if rest, ok := under(p, s.from); ok {
			if s.to == "" {
				return "", false
			}
			p = s.to + rest
		} else if s.to != "" {
			if _, ok := under(p, s.to); ok {
				return "", false
			}
		}
	}
	return p, true
}

// touches reports whether a change of p has to wait for its turn.
func (q steps) touches(p string) bool {
	for _, s := range q {
		for _, at := range []string{s.from, s.to} {
			if at == "" {
				continue
			}
			_, in := under(p, at)
			_, around := under(at, p)
			if in || around {
				return true
			}
		}
	}
	return false
}

// later is the steps of one drive that wait for an upload.
type later struct {
	// gate is held shared by who uses names, and alone while a step is done.
	gate sync.RWMutex

	mu    sync.Mutex
	queue steps
	empty chan struct{} // closed when the last of them is done
	did   steps         // those that are done, while others wait
}

func (l *later) steps() steps {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append(steps(nil), l.queue...)
}

// add puts s last; first: nothing was waiting.
func (l *later) add(s step) (first bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.queue = append(l.queue, s)
	if len(l.queue) > 1 {
		return false
	}
	l.empty, l.did = make(chan struct{}), nil
	return true
}

// addIf puts s last when it has to wait for what is there.
func (l *later) addIf(s step) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.queue.touches(s.from) && (s.to == "" || !l.queue.touches(s.to)) {
		return false
	}
	l.queue = append(l.queue, s)
	return true
}

// drop takes the steps at the places in which out of the queue.
func (l *later) drop(which map[int]bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var left steps
	for i, s := range l.queue {
		if !which[i] {
			left = append(left, s)
		}
	}
	l.queue = left
	if len(left) == 0 {
		close(l.empty)
	}
}

// change does s on the server, at once or later.
func (d *drive) change(s step, do func() error) error {
	real, ok := d.later.steps().real(s.from)
	if !ok {
		return os.ErrNotExist
	}
	named := func() {
		if s.to != "" {
			d.work.Go(func() { d.fs.MeantFor("/"+real, "/"+s.to) })
		}
	}
	if d.later.addIf(s) {
		named()
		return nil
	}
	if d.defers {
		ctx, cancel := context.WithTimeout(context.Background(), d.little())
		err := d.fs.Settle(ctx, "/"+s.from, s.to)
		cancel()
		var up *mountfs.Uploading
		if errors.As(err, &up) {
			if d.later.add(s) {
				d.work.Go(d.catchUp)
			}
			named()
			if doc := s.document(up.Path); doc != "" {
				d.fs.Tell("still_uploading", srvtext.Vars{"path": "/" + doc})
			}
			return nil
		}
		if err != nil {
			return failure(err)
		}
		if d.later.addIf(s) {
			named()
			return nil
		}
	}
	d.later.gate.RLock()
	defer d.later.gate.RUnlock()
	return failure(do())
}

// document is what a person calls the file whose upload s waits for: a new copy
// has a name only its program knows.
func (s step) document(uploading string) string {
	if _, own := under(strings.TrimPrefix(uploading, "/"), s.from); own {
		return s.to
	}
	return s.from
}

// catchUp does the steps on the server, one after the other, each when what it
// waits for has arrived.
func (d *drive) catchUp() {
	ctx := context.Background()
	for {
		q := d.later.steps()
		if len(q) == 0 {
			return
		}
		s := q[0]
		_ = d.fs.Settle(ctx, "/"+s.from, "")
		q = d.later.steps() // the program has gone on meanwhile
		// The document leaves its name only when the next one is there to take it
		if s.to != "" {
			if k, src := q.next(s.from); k > 0 {
				if err := d.fs.Arrive(ctx, "/"+src); err != nil {
					d.giveUp(k, src, err)
					continue
				}
			}
		}
		d.later.gate.Lock()
		var err error
		if s.to == "" {
			err = d.fs.RemoveOnClose(ctx, "/"+s.from) // which tells of its failure
		} else {
			err = d.fs.Rename(ctx, "/"+s.from, "/"+s.to)
		}
		if err == nil || s.to == "" {
			d.later.done()
			d.later.gate.Unlock()
			continue
		}
		d.later.gate.Unlock()
		if k, src := q.next(s.from); k > 0 {
			d.giveUp(k, src, err)
		} else {
			d.putBack(s, err)
		}
	}
}

// next is the step that gives another file the name the first step takes from
// one, and where that file is now.
func (q steps) next(name string) (k int, src string) {
	for k := 1; k < len(q); k++ {
		if q[k].to == name {
			if src, ok := q[:k].real(q[k].from); ok {
				return k, src
			}
		}
	}
	return 0, ""
}

// done takes the first step off the queue.
func (l *later) done() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.did = append(l.did, l.queue[0])
	l.queue = l.queue[1:]
	if len(l.queue) == 0 {
		close(l.empty)
	}
}

// giveUp leaves the document of the first step under its name: what was to
// follow it, with step k from src, did not arrive.
func (d *drive) giveUp(k int, src string, why error) {
	q := d.later.steps()
	d.later.drop(q.without(q[0].to, 0, k))
	d.notReplaced(q[0].from, src, why)
}

// putBack ends the first step, which failed. A document that has left its name
// for it gets the name back.
func (d *drive) putBack(s step, why error) {
	q, aside := d.later.steps(), ""
	d.later.mu.Lock()
	for _, did := range d.later.did {
		if did.from == s.to {
			aside = did.to
		}
	}
	d.later.mu.Unlock()
	if aside != "" {
		d.later.gate.Lock()
		if err := d.fs.Rename(context.Background(), "/"+aside, "/"+s.to); err != nil {
			why = errors.Join(why, err)
			aside = ""
		}
		d.later.gate.Unlock()
	}
	d.later.drop(q.without(aside, 0))
	d.notReplaced(s.to, s.from, why)
}

// without are the places at, and that of the delete of aside.
func (q steps) without(aside string, at ...int) map[int]bool {
	out := map[int]bool{}
	for _, i := range at {
		out[i] = true
	}
	for i, s := range q {
		if aside != "" && s.to == "" && s.from == aside {
			out[i] = true
		}
	}
	return out
}

func (d *drive) notReplaced(doc, as string, why error) {
	d.fs.Tell("not_replaced", srvtext.Vars{"path": "/" + doc, "as": "/" + as, "error": why.Error()})
	for _, p := range []string{doc, as} {
		d.tell(p)
	}
}

// at runs do with where the file shown at p is.
func (d *drive) at(p string, do func(real string) error) error {
	d.later.gate.RLock()
	defer d.later.gate.RUnlock()
	real, ok := d.later.steps().real(p)
	if !ok {
		return os.ErrNotExist
	}
	return failure(do("/" + real))
}

// anew is at for a file or folder to be made at p. A name that a document on
// the server still has is free when the steps are done.
func (d *drive) anew(p string, do func(real string) error) error {
	d.later.mu.Lock()
	q, empty := append(steps(nil), d.later.queue...), d.later.empty
	d.later.mu.Unlock()
	real, ok := q.real(p)
	if ok {
		_, ok = q.shown(real)
	}
	if !ok {
		select {
		case <-empty:
		case <-time.After(d.patience):
			return smbserve.ErrInUse
		}
	}
	return d.at(p, do)
}

// list is the folder p, by the names shown.
func (d *drive) list(p string) (list []*cliclient.Stat, err error) {
	err = d.at(p, func(real string) error {
		ctx, q := context.Background(), d.later.steps()
		all, err := d.fs.ReadDir(ctx, real)
		if err != nil || len(q) == 0 {
			list = all
			return err
		}
		dir := strings.Trim(real, "/")
		add := func(st *cliclient.Stat, name string) {
			if path.Dir("/"+name) == path.Clean("/"+p) {
				as := *st
				as.Name = path.Base(name)
				list = append(list, &as)
			}
		}
		for _, st := range all {
			if name, ok := q.shown(strings.Trim(path.Join(dir, path.Base(st.Name)), "/")); ok {
				add(st, name)
			}
		}
		for _, s := range q { // from other folders
			if s.to == "" || path.Dir("/"+s.to) != path.Clean("/"+p) {
				continue
			}
			from, ok := q.real(s.to)
			if !ok || path.Dir("/"+from) == path.Clean("/"+dir) {
				continue
			}
			if st, err := d.fs.Stat(ctx, "/"+from); err == nil {
				add(st, s.to)
			}
		}
		return nil
	})
	return list, err
}
