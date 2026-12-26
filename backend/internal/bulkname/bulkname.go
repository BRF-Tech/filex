// Package bulkname works out the new names of a bulk rename: one rule over a
// list of items, in the order they were given.
//
// It only makes names. Whether a name is allowed, free and the caller's to
// give is asked by the door (handlers, the rename-preview and rename-batch
// verbs), with the same questions a single rename answers.
package bulkname

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// The modes of a Rule.
const (
	// ModeNumber gives every item the same name and a running number:
	// "Holiday 001.jpg", "Holiday 002.jpg".
	ModeNumber = "number"
	// ModeReplace replaces a text in the names that have it.
	ModeReplace = "replace"
	// ModeDate adds a date before or after the name.
	ModeDate = "date"
)

// The dates ModeDate adds.
const (
	// DateModified is the item's own modification date.
	DateModified = "modified"
	// DateToday is the day the rename is made.
	DateToday = "today"
)

// How ModeDate writes a date, and where.
const (
	FormatISO     = "iso"     // 2006-01-02
	FormatCompact = "compact" // 20060102
	FormatDayDot  = "dmy"     // 02.01.2006

	BeforeName = "before"
	AfterName  = "after"
)

// maxDigits is the widest number a person may ask for.
const maxDigits = 9

// maxText is the longest text (in characters) a rule may hold: longer than any
// name can be.
const maxText = 255

// maxName is the longest name (in bytes) this package gives: an object store
// holds a key of 1,024, and every disk less. A text put in many times over
// would otherwise make names of any length out of a short rule.
const maxName = 1024

// maxStart keeps start + the number of items far from overflow.
const maxStart = 1_000_000_000

// Rule is what a person chose in the dialog. Only the fields of its Mode are
// read.
type Rule struct {
	Mode string `json:"mode"`

	// ModeNumber: the name (may be empty: the number alone), the first number
	// and the least digits it is written with (0: three).
	Name   string `json:"name,omitempty"`
	Start  int    `json:"start,omitempty"`
	Digits int    `json:"digits,omitempty"`

	// ModeReplace: every occurrence of Find becomes Replace.
	Find      string `json:"find,omitempty"`
	Replace   string `json:"replace,omitempty"`
	MatchCase bool   `json:"match_case,omitempty"`
	// Extension lets ModeReplace change a file's extension too. The other
	// modes never touch it.
	Extension bool `json:"extension,omitempty"`

	// ModeDate: which date, where and how it is written.
	Date     string `json:"date,omitempty"`
	Position string `json:"position,omitempty"`
	Format   string `json:"format,omitempty"`
}

// Item is one item to be named.
type Item struct {
	Name string
	// Dir: a folder has no extension, whatever its name looks like.
	Dir bool
	// Modified is its modification time; zero when it is not known.
	Modified time.Time
	// Skip: the item is not to be named (it is gone, or not the caller's to
	// rename). It keeps its place, so the numbers of the others do not move.
	Skip bool
}

// ErrRule is a rule that cannot be carried out for any item.
var ErrRule = errors.New("bulkname: the rule is not usable")

// ErrNoDate is an item whose modification date is not known.
var ErrNoDate = errors.New("bulkname: the item has no modification date")

// ErrTooLong is an item whose new name would be longer than any storage takes.
// Named.Name is its beginning, to be shown.
var ErrTooLong = errors.New("bulkname: the new name is too long")

// Check reports whether the rule can be carried out.
func (r Rule) Check() error {
	for _, text := range []string{r.Name, r.Find, r.Replace} {
		if utf8.RuneCountInString(text) > maxText {
			return fmt.Errorf("%w: a text of more than %d characters", ErrRule, maxText)
		}
	}
	switch r.Mode {
	case ModeNumber:
		if r.Start < 0 || r.Start > maxStart || r.Digits < 0 || r.Digits > maxDigits {
			return fmt.Errorf("%w: the number is out of range", ErrRule)
		}
	case ModeReplace:
		if r.Find == "" {
			return fmt.Errorf("%w: no text to find", ErrRule)
		}
	case ModeDate:
		if r.Date != DateModified && r.Date != DateToday {
			return fmt.Errorf("%w: unknown date %q", ErrRule, r.Date)
		}
		if _, ok := layouts[r.Format]; !ok {
			return fmt.Errorf("%w: unknown date format %q", ErrRule, r.Format)
		}
		if r.Position != BeforeName && r.Position != AfterName {
			return fmt.Errorf("%w: unknown position %q", ErrRule, r.Position)
		}
	default:
		return fmt.Errorf("%w: unknown mode %q", ErrRule, r.Mode)
	}
	return nil
}

var layouts = map[string]string{
	FormatISO:     "2006-01-02",
	FormatCompact: "20060102",
	FormatDayDot:  "02.01.2006",
}

// Named is one item's outcome: its new name (the old one when the rule leaves
// it alone), or why it has none.
type Named struct {
	Name string
	Err  error
}

// Apply is the new name of every item, in order. now is read in loc for
// DateToday, and loc is the zone an item's own date is written in.
func (r Rule) Apply(items []Item, now time.Time, loc *time.Location) ([]Named, error) {
	if err := r.Check(); err != nil {
		return nil, err
	}
	if loc == nil {
		loc = time.UTC
	}
	var find *regexp.Regexp
	if r.Mode == ModeReplace {
		pattern := regexp.QuoteMeta(r.Find)
		if !r.MatchCase {
			pattern = "(?i)" + pattern
		}
		var err error
		if find, err = regexp.Compile(pattern); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrRule, err)
		}
	}
	digits := r.Digits
	if digits == 0 {
		digits = 3
	}
	out := make([]Named, len(items))
	for i, it := range items {
		if it.Skip {
			out[i] = Named{Name: it.Name}
			continue
		}
		stem, ext := it.Name, ""
		if !it.Dir {
			stem, ext = Split(it.Name)
		}
		switch r.Mode {
		case ModeNumber:
			stem = strings.TrimSpace(fmt.Sprintf("%s %0*d", strings.TrimSpace(r.Name), digits, r.Start+i))
		case ModeReplace:
			if r.Extension {
				stem, ext = it.Name, ""
			}
			stem = find.ReplaceAllLiteralString(stem, r.Replace)
		case ModeDate:
			at := now
			if r.Date == DateModified {
				if it.Modified.IsZero() {
					out[i] = Named{Name: it.Name, Err: ErrNoDate}
					continue
				}
				at = it.Modified
			}
			day := at.In(loc).Format(layouts[r.Format])
			if r.Position == BeforeName {
				stem = day + " " + stem
			} else {
				stem += " " + day
			}
		}
		if strings.TrimSpace(stem) == "" {
			// The whole name went: ".jpg" would be a hidden file, not a photo
			// with no name.
			out[i] = Named{Name: ""}
			continue
		}
		out[i] = Named{Name: strings.TrimSpace(stem + ext)}
		if len(out[i].Name) > maxName {
			out[i] = Named{Name: strings.ToValidUTF8(out[i].Name[:maxText], ""), Err: ErrTooLong}
		}
	}
	return out, nil
}

// maxExt is the longest text after the last dot that still reads as an
// extension.
const maxExt = 16

// Split parts a file's name from its extension (the dot included): "a.jpg" is
// "a" and ".jpg", "a.tar.gz" is "a" and ".tar.gz". A name with no extension -
// ".env", "Makefile", "v1. final notes" - is all name.
func Split(name string) (stem, ext string) {
	ext = path.Ext(name)
	if len(ext) < 2 || len(ext) > maxExt || len(ext) == len(name) || strings.ContainsAny(ext, " \t") {
		return name, ""
	}
	stem = strings.TrimSuffix(name, ext)
	if tar := path.Ext(stem); strings.EqualFold(tar, ".tar") && len(tar) < len(stem) {
		return strings.TrimSuffix(stem, tar), tar + ext
	}
	return stem, ext
}
