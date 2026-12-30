package coeditclient

import (
	"errors"

	"github.com/brf-tech/filex/backend/internal/textot"
)

// doc is a text and the changes since, made in it when somebody asks: a log of
// thousands of changes to a large text is not that many copies of it.
type doc struct {
	text  string
	since textot.Op // nil: none
}

// foldAt is how many pieces the changes may come to before they are made.
const foldAt = 4096

func (d *doc) add(op textot.Op) error {
	if d.since == nil {
		if op.BaseLen() != textot.Len(d.text) {
			return textot.ErrLength
		}
		d.since = op
	} else {
		both, err := textot.Compose(d.since, op)
		if err != nil {
			return err
		}
		d.since = both
	}
	if len(d.since) > foldAt {
		d.fold()
	}
	return nil
}

func (d *doc) fold() {
	if d.since == nil {
		return
	}
	if t, err := d.since.Apply(d.text); err == nil { // add checked its length
		d.text, d.since = t, nil
	}
}

func (d *doc) String() string {
	d.fold()
	return d.text
}

func (d *doc) len() int {
	if d.since != nil {
		return d.since.TargetLen()
	}
	return textot.Len(d.text)
}

// texts keeps the three texts a member has apart: the one everybody has (the
// log's), the one the caller sees, and what lies between them.
//
//	log text + sent + waiting  =  seen text + the changes in unseen
type texts struct {
	log     doc
	sent    textot.Op // sealed and on its way, nil for none
	waiting textot.Op // to be sent after it
	seen    doc
	unseen  []Entry
}

var errNotMine = errors.New("coeditclient: an entry in this member's name that it did not write")

// remote makes another member's change, just read from the log.
func (t *texts) remote(e Entry) error {
	if err := t.log.add(e.Op); err != nil {
		return err
	}
	var err error
	for _, mine := range []*textot.Op{&t.sent, &t.waiting} {
		if *mine == nil {
			continue
		}
		// What is in the log stands first.
		if e.Op, *mine, err = textot.Transform(e.Op, *mine); err != nil {
			return err
		}
		if mine.Noop() { // the other did the same
			*mine = nil
		}
	}
	t.unseen = append(t.unseen, e)
	return nil
}

// landed says this member's own change is in the log now.
func (t *texts) landed(op textot.Op) error {
	if t.sent == nil || !t.sent.Equal(op) {
		return errNotMine
	}
	t.sent = nil
	return t.log.add(op)
}

// local makes the caller's change of the text it sees.
func (t *texts) local(op textot.Op) error {
	if op.BaseLen() != t.seen.len() {
		return textot.ErrLength
	}
	if op.Noop() {
		return nil
	}
	mine := op
	unseen := append([]Entry(nil), t.unseen...)
	var err error
	for i := range unseen {
		if unseen[i].Op == nil {
			continue
		}
		if unseen[i].Op, mine, err = textot.Transform(unseen[i].Op, mine); err != nil {
			return err
		}
	}
	waiting := mine
	if t.waiting != nil {
		if waiting, err = textot.Compose(t.waiting, mine); err != nil {
			return err
		}
	}
	if err := t.seen.add(op); err != nil {
		return err
	}
	t.unseen, t.waiting = unseen, waiting
	return nil
}

// see hands over what arrived and moves the caller's text past it.
func (t *texts) see() []Entry {
	out := t.unseen
	t.unseen = nil
	for _, e := range out {
		if e.Op != nil {
			_ = t.seen.add(e.Op) // fits: remote and local kept it so
		}
	}
	return out
}

// toSend is the change to seal now, nil when there is none.
func (t *texts) toSend() textot.Op {
	if t.sent == nil {
		t.sent, t.waiting = t.waiting, nil
	}
	return t.sent
}

func (t *texts) allLanded() bool { return t.sent == nil && t.waiting == nil }
