package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/brf-tech/filex/backend/internal/leafname"
)

// Some storages find a file under more than one spelling of its name: a
// Windows disk, an SMB share and a macOS disk do not tell `Report` from
// `report`, Windows drops a dot or a space at the end and may keep a second,
// short name (`REPORT~1`), macOS does not tell a composed `ü` from a decomposed
// one. filex has one path for one file: the name as the storage holds it, which
// is the one a listing gives. Any other spelling names nothing.

// ErrOtherSpelling is the refusal of a path that would reach something held
// under another spelling. A question answers it as "not there" (NotThere); a
// write as a conflict, because the storage cannot hold both.
var ErrOtherSpelling = fmt.Errorf("%w: something is there under another spelling of this name", os.ErrExist)

// ErrHeldOtherwise is the answer to a question about such a path. It is an
// ErrNotFound, because the path names nothing; but the name is not free, and
// what the storage holds is not gone. Whoever is about to write there, or to
// forget what was there, asks Absent and not ErrNotFound.
var ErrHeldOtherwise = errors.New("storage: something is there under another spelling of this name")

// otherSpelling is both of them. as is the path as the storage holds it, "" when
// the storage does not say.
type otherSpelling struct {
	as    string
	asked bool // a question's answer, not a write's refusal
}

func (e *otherSpelling) Error() string {
	if e.asked {
		return ErrHeldOtherwise.Error()
	}
	return ErrOtherSpelling.Error()
}

func (e *otherSpelling) Unwrap() []error {
	if e.asked {
		return []error{ErrNotFound, ErrHeldOtherwise}
	}
	return []error{ErrOtherSpelling}
}

// NotThere is err as a question answers it.
func NotThere(err error) error {
	if o := (*otherSpelling)(nil); errors.As(err, &o) {
		return &otherSpelling{as: o.as, asked: true}
	}
	return err
}

// HeldAs reports whether err says that something is there under another spelling,
// and under which ("" when the storage does not say).
func HeldAs(err error) (as string, otherwise bool) {
	if o := (*otherSpelling)(nil); errors.As(err, &o) {
		return o.as, true
	}
	return "", errors.Is(err, ErrHeldOtherwise)
}

// Absent reports whether err says that nothing is there, under any spelling.
func Absent(err error) bool {
	return errors.Is(err, ErrNotFound) && !errors.Is(err, ErrHeldOtherwise)
}

// Gone reports whether err says that what was known by this path is not there
// any more: Absent, and not a path the storage refuses to name anything by
// (WindowsName, OnePath). ⚠ Whoever drops rows, or takes a delete or a move for
// done, asks this one: a Windows disk made the folder `Acme Ltd.` as `Acme Ltd`,
// and the refused name says nothing about the folder.
func Gone(err error) bool {
	return Absent(err) && !errors.Is(err, leafname.ErrRefused)
}

// unknownName is a HeldName's answer for another spelling it cannot give: no
// name has a NUL in it.
const unknownName = "\x00"

// UnknownName is it for a driver's own HeldName.
func UnknownName() string { return unknownName }

// HeldName answers under which name the folder dir holds what the storage finds
// for name there: name itself, another spelling, or "" when it finds nothing.
type HeldName func(ctx context.Context, dir, name string) (string, error)

// AsHeld reports whether every part of p that is there is spelled as the
// storage holds it; ErrOtherSpelling when one is not. From the first part that
// is not there on, p is the caller's to name.
func AsHeld(ctx context.Context, p string, held HeldName) error {
	dir := ""
	parts := strings.Split(strings.Trim(path.Clean("/"+p), "/"), "/")
	for i, name := range parts {
		if name == "" {
			return nil
		}
		as, err := held(ctx, dir, name)
		if err != nil {
			return err
		}
		if as == "" {
			return nil
		}
		if as == unknownName {
			return &otherSpelling{}
		}
		if as != name {
			return &otherSpelling{as: path.Join(dir, as, path.Join(parts[i+1:]...))}
		}
		dir = path.Join(dir, name)
	}
	return nil
}

// WindowsName refuses a path with a part no Windows disk holds under that name:
// it drops a dot or a space at the end, and reads `:` as a stream of a file and
// `*`, `?`, `<`, `>`, `"` as patterns. Refused as OnePath refuses a backslash.
func WindowsName(p string) error {
	for _, name := range strings.Split(strings.Trim(path.Clean("/"+p), "/"), "/") {
		if name != WindowsMade(name) || strings.ContainsAny(name, `<>:"|?*`) {
			return fmt.Errorf("%w: %w", &leafname.Error{Name: name, Reason: leafname.Host}, ErrNotFound)
		}
	}
	return nil
}

// WindowsMade is the name a Windows disk, or an SMB server like one, gives what
// is made under name: without the dots and spaces at its end.
func WindowsMade(name string) string { return strings.TrimRight(name, ". ") }

// WindowsMadePath is p with every part of it as WindowsMade gives it, and p
// itself when nothing would be left of a part.
func WindowsMadePath(p string) string {
	parts := strings.Split(p, "/")
	for i, name := range parts {
		if parts[i] = WindowsMade(name); parts[i] == "" && name != "" {
			return p
		}
	}
	return strings.Join(parts, "/")
}

// AsMade is the path under which drv holds what filex knows by p: p, or its
// WindowsMadePath when drv holds nothing under a name like p's.
func AsMade(ctx context.Context, drv Driver, p string) string {
	made := WindowsMadePath(p)
	if made == p || drv == nil {
		return p
	}
	if _, err := drv.Stat(ctx, p); !Remade(err) {
		return p
	}
	return made
}

// Remade reports whether err, the answer for a path that WindowsMadePath
// changes, allows that the storage holds the item under the changed one: it
// takes no such name (a Windows disk), or finds something by it and does not
// say what (an SMB share).
func Remade(err error) bool {
	as, otherwise := HeldAs(err)
	return otherwise && as == "" || leafname.Reason(err) == leafname.Host
}

// OtherSpellings are the spellings of name that a storage which folds names
// would find it by: the other letter case, the other normalisation form, and
// the letters a disk takes for one (`ß` for `ss`, `ﬁ` for `fi`). None for a name
// with none of them.
//
// ⚠ In a name with an ASCII letter only those are turned: every disk that folds
// case folds them, and one that folds nothing else would not find a name in
// which `ş` was turned too, and read as one that tells the cases apart.
//
// ⚠ Of the others only letters with exactly one other case are turned. `ı` and
// `İ` have none that a disk folds, and turning one would ask for a name nothing
// holds.
func OtherSpellings(name string) []string {
	var out []string
	turned := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r - 'a' + 'A'
		case r >= 'A' && r <= 'Z':
			return r - 'A' + 'a'
		}
		return r
	}, name)
	if turned == name {
		turned = strings.Map(func(r rune) rune {
			if o := unicode.SimpleFold(r); r >= 0x80 && o >= 0x80 && unicode.SimpleFold(o) == r {
				return o
			}
			return r
		}, name)
	}
	if turned != name {
		out = append(out, turned)
	}
	if c := norm.NFC.String(name); c != name {
		out = append(out, c)
	} else if d := norm.NFD.String(name); d != name {
		out = append(out, d)
	}
	if n := utf8.RuneCountInString(name); n != len(name) {
		if full := cases.Fold().String(name); utf8.RuneCountInString(full) != n {
			out = append(out, full)
		}
	}
	return out
}

var shortName = regexp.MustCompile(`~[0-9]`)

// MayBeAnother reports whether name can be another spelling of a name that
// OtherSpellings does not lead to: with a dot or a space at the end, or shaped
// as a short name. Only a listing tells.
func MayBeAnother(name string) bool {
	return name != WindowsMade(name) || shortName.MatchString(name)
}

// SameLetters reports whether a and b differ only in letter case and
// normalisation form.
func SameLetters(a, b string) bool {
	return strings.EqualFold(norm.NFC.String(a), norm.NFC.String(b))
}

// Letters is what SameLetters compares, as a key.
func Letters(name string) string {
	return strings.Map(func(r rune) rune {
		least := r
		for o := unicode.SimpleFold(r); o != r; o = unicode.SimpleFold(o) {
			least = min(least, o)
		}
		return least
	}, norm.NFC.String(name))
}

const (
	// listedFor is how long the names of a folder are believed.
	listedFor = 10 * time.Second
	// listedMost bounds the names kept; past it all of them are forgotten.
	listedMost = 200_000
)

// Listed is a HeldName for a storage that has no question for it: the folder is
// listed, and the listing is kept for a few seconds. What this process itself
// makes or takes away is told to it (Made, Gone), so an upload of many files
// does not list their folder once for each.
//
// ⚠ A name changed by somebody else is known by its old spelling until the
// listing has aged.
type Listed struct {
	// Names are the names in the folder dir; ErrNotFound when it is not there.
	Names func(ctx context.Context, dir string) ([]string, error)
	// There asks the storage for p, under any spelling it takes.
	There func(ctx context.Context, p string) (bool, error)

	mu    sync.Mutex
	dirs  map[string]*listing
	count int
	now   func() time.Time // nil: time.Now
}

type listing struct {
	names map[string]struct{}
	at    time.Time
}

func (l *Listed) clock() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

// Held is the HeldName. For something held under another spelling than letter
// case or normalisation the answer is UnknownName.
func (l *Listed) Held(ctx context.Context, dir, name string) (string, error) {
	if known, has := l.known(dir, name); has {
		return name, nil
	} else if known {
		// Not among the names kept: nothing, another spelling, or a file
		// somebody else has made since. Only the last two are worth a listing.
		there, err := l.There(ctx, path.Join(dir, name))
		if err != nil || !there {
			return "", err
		}
	}
	asked := l.clock()
	names, err := l.Names(ctx, dir)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	if errors.Is(err, ErrUnavailable) {
		// Not asked again: the caller would wait a second time for a server
		// that has just used up all the time it is given.
		return "", err
	}
	if err != nil {
		// dir may be a file: then nothing is in it.
		if there, terr := l.There(ctx, path.Join(dir, name)); terr == nil && !there {
			return "", nil
		}
		return "", err
	}
	l.keep(dir, names, asked)
	for _, n := range names {
		if n == name {
			return name, nil
		}
	}
	there, err := l.There(ctx, path.Join(dir, name))
	if err != nil || !there {
		return "", err
	}
	for _, n := range names {
		if SameLetters(n, name) {
			return n, nil
		}
	}
	return unknownName, nil
}

func (l *Listed) known(dir, name string) (known, has bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	li := l.dirs[key(dir)]
	if li == nil || l.clock().Sub(li.at) >= listedFor {
		return false, false
	}
	_, has = li.names[name]
	return true, has
}

// Saw keeps a listing the driver has made for its own answer, asked at `asked`.
func (l *Listed) Saw(dir string, objs []Object, asked time.Time) {
	names := make([]string, len(objs))
	for i, o := range objs {
		names[i] = o.Name
	}
	l.keep(dir, names, asked)
}

func (l *Listed) keep(dir string, names []string, asked time.Time) {
	li := &listing{names: make(map[string]struct{}, len(names)), at: asked}
	for _, n := range names {
		li.names[n] = struct{}{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if was := l.dirs[key(dir)]; was != nil {
		l.count -= len(was.names)
	}
	if l.dirs == nil || l.count+len(names) > listedMost {
		l.dirs, l.count = map[string]*listing{}, 0
	}
	l.dirs[key(dir)] = li
	l.count += len(names)
}

// Made tells that p, and every folder above it, is there now as spelled.
func (l *Listed) Made(p string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for p = key(p); p != ""; p = key(path.Dir(p)) {
		if li := l.dirs[key(path.Dir(p))]; li != nil {
			if _, has := li.names[path.Base(p)]; !has {
				li.names[path.Base(p)] = struct{}{}
				l.count++
			}
		}
	}
}

// Gone tells that p, with everything under it, is no longer there.
func (l *Listed) Gone(p string) {
	p = key(p)
	l.mu.Lock()
	defer l.mu.Unlock()
	if li := l.dirs[key(path.Dir(p))]; li != nil {
		if _, has := li.names[path.Base(p)]; has {
			delete(li.names, path.Base(p))
			l.count--
		}
	}
	for dir, li := range l.dirs {
		if dir == p || strings.HasPrefix(dir, p+"/") {
			l.count -= len(li.names)
			delete(l.dirs, dir)
		}
	}
}

func key(p string) string { return strings.Trim(path.Clean("/"+p), "/") }
