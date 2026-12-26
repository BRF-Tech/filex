package bulkname

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func names(t *testing.T, r Rule, now time.Time, loc *time.Location, items ...Item) []string {
	t.Helper()
	got, err := r.Apply(items, now, loc)
	require.NoError(t, err)
	out := make([]string, len(got))
	for i, g := range got {
		out[i] = g.Name
		if g.Err != nil {
			out[i] = "! " + g.Err.Error()
		}
	}
	return out
}

func TestNumber_RunsInTheOrderGiven_AndKeepsTheExtension(t *testing.T) {
	got := names(t, Rule{Mode: ModeNumber, Name: " Tatil ", Start: 1}, time.Now(), nil,
		Item{Name: "IMG_9.JPG"}, Item{Name: "IMG_1.jpg"}, Item{Name: "yedek.tar.gz"}, Item{Name: "v1.2", Dir: true}, Item{Name: "README"})
	assert.Equal(t, []string{"Tatil 001.JPG", "Tatil 002.jpg", "Tatil 003.tar.gz", "Tatil 004", "Tatil 005"}, got)
}

func TestNumber_OutgrowsItsDigits(t *testing.T) {
	got := names(t, Rule{Mode: ModeNumber, Start: 9, Digits: 1}, time.Now(), nil, Item{Name: "a.txt"}, Item{Name: "b.txt"})
	assert.Equal(t, []string{"9.txt", "10.txt"}, got)
}

func TestReplace_LeavesTheExtensionUnlessAsked(t *testing.T) {
	items := []Item{{Name: "jpg-Rapor.jpg"}, {Name: "rapor RAPOR.txt"}, {Name: "notes.txt"}}
	assert.Equal(t, []string{"png-Rapor.jpg", "rapor RAPOR.txt", "notes.txt"},
		names(t, Rule{Mode: ModeReplace, Find: "jpg", Replace: "png"}, time.Now(), nil, items...))
	assert.Equal(t, []string{"png-Rapor.png", "rapor RAPOR.txt", "notes.txt"},
		names(t, Rule{Mode: ModeReplace, Find: "jpg", Replace: "png", Extension: true}, time.Now(), nil, items...))
	assert.Equal(t, []string{"jpg-Özet.jpg", "Özet Özet.txt", "notes.txt"},
		names(t, Rule{Mode: ModeReplace, Find: "rapor", Replace: "Özet"}, time.Now(), nil, items...))
	assert.Equal(t, []string{"jpg-Rapor.jpg", "x RAPOR.txt", "notes.txt"},
		names(t, Rule{Mode: ModeReplace, Find: "rapor", Replace: "x", MatchCase: true}, time.Now(), nil, items...))
}

// The text is a text: neither side is a pattern.
func TestReplace_IsNotAPattern(t *testing.T) {
	assert.Equal(t, []string{"a$1b.txt"},
		names(t, Rule{Mode: ModeReplace, Find: ".*(", Replace: "$1"}, time.Now(), nil, Item{Name: "a.*(b.txt"}))
}

// A name that loses all its text is no name, not a hidden file.
func TestReplace_ThatEatsTheWholeName_LeavesNone(t *testing.T) {
	assert.Equal(t, []string{""}, names(t, Rule{Mode: ModeReplace, Find: "photo"}, time.Now(), nil, Item{Name: "photo.jpg"}))
}

// A short rule does not make names of any length.
func TestCheck_AndApply_KeepNamesShort(t *testing.T) {
	long := strings.Repeat("ö", maxText)
	for _, r := range []Rule{{Mode: ModeNumber, Name: long + "x"}, {Mode: ModeReplace, Find: long + "x"}, {Mode: ModeReplace, Find: "a", Replace: long + "x"}} {
		assert.ErrorIs(t, r.Check(), ErrRule)
	}
	assert.NoError(t, Rule{Mode: ModeReplace, Find: "a", Replace: long}.Check())

	got, err := Rule{Mode: ModeReplace, Find: "a", Replace: long}.Apply([]Item{{Name: strings.Repeat("a", 200)}, {Name: "a"}}, time.Now(), nil)
	require.NoError(t, err)
	assert.ErrorIs(t, got[0].Err, ErrTooLong)
	assert.LessOrEqual(t, len(got[0].Name), maxText)
	assert.True(t, utf8.ValidString(got[0].Name))
	assert.NoError(t, got[1].Err)
	assert.Equal(t, long, got[1].Name)
}

func TestNumber_ASkippedItemKeepsItsPlace(t *testing.T) {
	got := names(t, Rule{Mode: ModeNumber, Name: "N", Start: 1}, time.Now(), nil,
		Item{Name: "a.txt"}, Item{Name: "gone.txt", Skip: true}, Item{Name: "c.txt"})
	assert.Equal(t, []string{"N 001.txt", "gone.txt", "N 003.txt"}, got)
}

func TestDate_IsTheReadersDay(t *testing.T) {
	ist := time.FixedZone("+03", 3*3600)
	late := time.Date(2026, 12, 23, 22, 30, 0, 0, time.UTC)
	assert.Equal(t, []string{"2026-12-24 a.txt"},
		names(t, Rule{Mode: ModeDate, Date: DateModified, Position: BeforeName, Format: FormatISO}, time.Now(), ist, Item{Name: "a.txt", Modified: late}))
	assert.Equal(t, []string{"a 24.12.2026.txt"},
		names(t, Rule{Mode: ModeDate, Date: DateToday, Position: AfterName, Format: FormatDayDot}, late, ist, Item{Name: "a.txt"}))
	assert.Equal(t, []string{"! " + ErrNoDate.Error()},
		names(t, Rule{Mode: ModeDate, Date: DateModified, Position: AfterName, Format: FormatCompact}, late, ist, Item{Name: "a.txt"}))
}

func TestSplit(t *testing.T) {
	for in, want := range map[string][2]string{
		"a.jpg": {"a", ".jpg"}, ".env": {".env", ""}, "Makefile": {"Makefile", ""}, "x.": {"x.", ""},
		"a.tar.gz": {"a", ".tar.gz"}, ".tar.gz": {".tar", ".gz"}, "v1. final notes": {"v1. final notes", ""}, "a.b.c": {"a.b", ".c"},
	} {
		stem, ext := Split(in)
		assert.Equal(t, want, [2]string{stem, ext}, in)
	}
}

func TestCheck_RefusesWhatItCannotDo(t *testing.T) {
	for _, r := range []Rule{
		{}, {Mode: "regex"}, {Mode: ModeReplace}, {Mode: ModeNumber, Digits: 10}, {Mode: ModeNumber, Start: -1},
		{Mode: ModeDate, Date: "taken", Position: BeforeName, Format: FormatISO}, {Mode: ModeDate, Date: DateToday, Position: "middle", Format: FormatISO},
		{Mode: ModeDate, Date: DateToday, Position: BeforeName, Format: "Jan"},
	} {
		assert.ErrorIs(t, r.Check(), ErrRule, "%+v", r)
	}
}
