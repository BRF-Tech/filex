// Package textot is one change of a text and what two changes made at the same
// time become: the rule filex's text editors keep the same text by (#630). The
// browser's half is packages/core lib/textOt; both are held to
// testdata/vectors.json, and have to answer every case the same way.
//
// A change goes through the whole text from its start and says, piece by
// piece, what is kept, put in and taken out. As JSON it is an array:
//
//	[12, "new", -3, 40]   keep 12 characters, put in "new", take out 3, keep 40
//
// ⚠ A character is a Unicode code point: not a byte (Go) and not a UTF-16 unit
// (JavaScript). "😀" is 1, "é" written as e and an accent is 2, a line end
// written as CR LF is 2. Nothing is normalised.
//
// A change covers its text exactly: one that ends early or goes past the end is
// refused, because it was made against another text.
//
// When two changes put something in at the same place, the text of the one that
// is first in the session's log stands first (Transform's a).
package textot

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"unicode/utf8"
)

// Part is one piece of a change; exactly one of its fields is set.
type Part struct {
	Keep   int
	Delete int
	Insert string
}

// Op is a change of a whole text. Make one with Change, Parse, Compose or
// Transform: they join neighbouring pieces and put an insertion before a
// deletion at the same place, so one change has one spelling.
type Op []Part

var (
	// ErrForm: not a change as this package writes them.
	ErrForm = errors.New("textot: not a change of a text")
	// ErrLength: the change was made against a text of another length.
	ErrLength = errors.New("textot: the change does not fit the text")
)

// maxLen is the largest count a browser holds exactly.
const maxLen = 1<<53 - 1

// Len is a text's length in characters.
func Len(s string) int { return utf8.RuneCountInString(s) }

// Change is the change that takes del characters out of a text of n characters
// at the place at, and puts ins there.
func Change(n, at, del int, ins string) (Op, error) {
	if at < 0 || del < 0 || at > n || del > n-at {
		return nil, ErrLength
	}
	if !utf8.ValidString(ins) {
		return nil, ErrForm
	}
	var o Op
	o.keep(at)
	o.insert(ins)
	o.delete(del)
	o.keep(n - at - del)
	return o, nil
}

func (o *Op) keep(n int) {
	if n == 0 {
		return
	}
	if l := len(*o); l > 0 && (*o)[l-1].Keep > 0 {
		(*o)[l-1].Keep += n
		return
	}
	*o = append(*o, Part{Keep: n})
}

func (o *Op) delete(n int) {
	if n == 0 {
		return
	}
	if l := len(*o); l > 0 && (*o)[l-1].Delete > 0 {
		(*o)[l-1].Delete += n
		return
	}
	*o = append(*o, Part{Delete: n})
}

func (o *Op) insert(s string) {
	if s == "" {
		return
	}
	at := len(*o)
	if at > 0 && (*o)[at-1].Delete > 0 {
		at-- // before the deletion it stands beside
	}
	if at > 0 && (*o)[at-1].Insert != "" {
		(*o)[at-1].Insert += s
		return
	}
	*o = append(*o, Part{})
	copy((*o)[at+1:], (*o)[at:])
	(*o)[at] = Part{Insert: s}
}

// BaseLen is the length of the text the change was made against.
func (o Op) BaseLen() int {
	n := 0
	for _, p := range o {
		n += p.Keep + p.Delete
	}
	return n
}

// TargetLen is the length of the text it makes.
func (o Op) TargetLen() int {
	n := 0
	for _, p := range o {
		n += p.Keep + Len(p.Insert)
	}
	return n
}

// Noop reports whether the change leaves its text as it is.
func (o Op) Noop() bool { return len(o) == 0 || (len(o) == 1 && o[0].Keep > 0) }

// Equal reports whether two changes are the same.
func (o Op) Equal(p Op) bool {
	if len(o) != len(p) {
		return false
	}
	for i := range o {
		if o[i] != p[i] {
			return false
		}
	}
	return true
}

// Apply makes the change in text.
func (o Op) Apply(text string) (string, error) {
	var b strings.Builder
	b.Grow(len(text))
	for _, p := range o {
		if p.Insert != "" {
			b.WriteString(p.Insert)
			continue
		}
		i, ok := offset(text, p.Keep+p.Delete)
		if !ok {
			return "", ErrLength
		}
		if p.Keep > 0 {
			b.WriteString(text[:i])
		}
		text = text[i:]
	}
	if text != "" {
		return "", ErrLength
	}
	return b.String(), nil
}

// offset is where the first n characters of s end.
func offset(s string, n int) (int, bool) {
	i := 0
	for ; n > 0; n-- {
		if i >= len(s) {
			return 0, false
		}
		_, w := utf8.DecodeRuneInString(s[i:])
		i += w
	}
	return i, true
}

// reader hands out a change's pieces, whole or in part.
type reader struct {
	op   Op
	i    int
	left Part
}

func read(o Op) *reader {
	r := &reader{op: o}
	r.next()
	return r
}

func (r *reader) next() {
	r.left = Part{}
	if r.i < len(r.op) {
		r.left = r.op[r.i]
		r.i++
	}
}

func (r *reader) done() bool { return r.left == Part{} }

// skip takes n characters off the piece in hand.
func (r *reader) skip(n int) {
	switch {
	case r.left.Keep > 0:
		r.left.Keep -= n
	case r.left.Delete > 0:
		r.left.Delete -= n
	default:
		i, _ := offset(r.left.Insert, n)
		r.left.Insert = r.left.Insert[i:]
	}
	if r.done() {
		r.next()
	}
}

// Compose is a and then b, as one change.
func Compose(a, b Op) (Op, error) {
	var out Op
	x, y := read(a), read(b)
	for !x.done() || !y.done() {
		switch {
		case x.left.Delete > 0:
			out.delete(x.left.Delete)
			x.next()
			continue
		case y.left.Insert != "":
			out.insert(y.left.Insert)
			y.next()
			continue
		case x.done() || y.done():
			return nil, ErrLength
		}
		have := x.left.Keep
		if x.left.Insert != "" {
			have = Len(x.left.Insert)
		}
		n := min(have, y.left.Keep+y.left.Delete)
		switch {
		case x.left.Insert != "" && y.left.Keep > 0:
			i, _ := offset(x.left.Insert, n)
			out.insert(x.left.Insert[:i])
		case x.left.Insert != "": // put in and taken out again
		case y.left.Keep > 0:
			out.keep(n)
		default:
			out.delete(n)
		}
		x.skip(n)
		y.skip(n)
	}
	return out, nil
}

// Transform takes two changes of the same text, a the one that is first in the
// log, and answers each as it is made after the other: a and then b2 give the
// text b and then a2 give.
func Transform(a, b Op) (a2, b2 Op, err error) {
	x, y := read(a), read(b)
	for !x.done() || !y.done() {
		switch {
		case x.left.Insert != "":
			a2.insert(x.left.Insert)
			b2.keep(Len(x.left.Insert))
			x.next()
			continue
		case y.left.Insert != "":
			a2.keep(Len(y.left.Insert))
			b2.insert(y.left.Insert)
			y.next()
			continue
		case x.done() || y.done():
			return nil, nil, ErrLength
		}
		n := min(x.left.Keep+x.left.Delete, y.left.Keep+y.left.Delete)
		switch {
		case x.left.Keep > 0 && y.left.Keep > 0:
			a2.keep(n)
			b2.keep(n)
		case x.left.Delete > 0 && y.left.Keep > 0:
			a2.delete(n)
		case y.left.Delete > 0 && x.left.Keep > 0:
			b2.delete(n)
		}
		x.skip(n)
		y.skip(n)
	}
	return a2, b2, nil
}

// MarshalJSON writes the array.
func (o Op) MarshalJSON() ([]byte, error) {
	parts := make([]any, len(o))
	for i, p := range o {
		switch {
		case p.Keep > 0:
			parts[i] = p.Keep
		case p.Delete > 0:
			parts[i] = -p.Delete
		default:
			parts[i] = p.Insert
		}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(parts); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

// UnmarshalJSON is Parse.
func (o *Op) UnmarshalJSON(raw []byte) error {
	p, err := Parse(raw)
	if err == nil {
		*o = p
	}
	return err
}

// Parse reads the array. What a browser would read otherwise than Go does is
// refused: half a surrogate pair, a number that is not whole or too large.
func Parse(raw []byte) (Op, error) {
	var parts []json.RawMessage
	if !utf8.Valid(raw) || json.Unmarshal(raw, &parts) != nil || parts == nil {
		return nil, ErrForm
	}
	out := Op{}
	total := 0
	for _, p := range parts {
		if len(p) > 0 && p[0] == '"' {
			var s string
			if json.Unmarshal(p, &s) != nil || s == "" || halfPair(p) {
				return nil, ErrForm
			}
			out.insert(s)
			total += Len(s)
		} else {
			var f float64
			if bytes.Equal(p, []byte("null")) || json.Unmarshal(p, &f) != nil || f != math.Trunc(f) || f == 0 || math.Abs(f) > maxLen {
				return nil, ErrForm
			}
			n := int(f)
			if n > 0 {
				out.keep(n)
				total += n
			} else {
				out.delete(-n)
				total -= n
			}
		}
		if total > maxLen {
			return nil, ErrForm
		}
	}
	return out, nil
}

// halfPair reports whether a JSON string escapes one half of a surrogate pair
// without the other. encoding/json reads it as U+FFFD, a browser keeps it.
func halfPair(lit []byte) bool {
	unit := func(i int) (rune, bool) {
		if i+6 > len(lit) || lit[i] != '\\' || lit[i+1] != 'u' {
			return 0, false
		}
		var r rune
		for _, c := range lit[i+2 : i+6] {
			r <<= 4
			switch {
			case c >= '0' && c <= '9':
				r |= rune(c - '0')
			case c >= 'a' && c <= 'f':
				r |= rune(c-'a') + 10
			case c >= 'A' && c <= 'F':
				r |= rune(c-'A') + 10
			}
		}
		return r, true
	}
	for i := 0; i < len(lit); i++ {
		if lit[i] != '\\' {
			continue
		}
		u, ok := unit(i)
		switch {
		case !ok:
			i++
		case u >= 0xDC00 && u <= 0xDFFF:
			return true
		case u >= 0xD800 && u <= 0xDBFF:
			low, ok := unit(i + 6)
			if !ok || low < 0xDC00 || low > 0xDFFF {
				return true
			}
			i += 11
		default:
			i += 5
		}
	}
	return false
}
