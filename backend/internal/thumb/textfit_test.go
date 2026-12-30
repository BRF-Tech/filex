package thumb

import (
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// slowFit is fit as it was: the whole rest measured again for every letter
// taken off.
func slowFit(face font.Face, s string, width int) string {
	if font.MeasureString(face, s).Round() <= width {
		return s
	}
	const ell = "…"
	for len(s) > 0 {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
		if font.MeasureString(face, s+ell).Round() <= width {
			return strings.TrimRight(s, " ") + ell
		}
	}
	return ell
}

func TestFit_CutsWhereItAlwaysDid(t *testing.T) {
	reg, bold, err := faces()
	if err != nil {
		t.Fatal(err)
	}
	for _, face := range []font.Face{reg, bold} {
		for _, s := range []string{"", "a", "short", strings.Repeat("x", 90), strings.Repeat("word and ", 40),
			strings.Repeat("ğüşıöç İ ", 30), strings.Repeat("e\u0301", 80), strings.Repeat("漢字", 60), strings.Repeat(" ", 200)} {
			for _, width := range []int{0, 1, 7, 50, linesW - 2*linesMargin, 100000} {
				if got, want := fit(face, s, width), slowFit(face, s, width); got != want {
					t.Errorf("%d px of %.20q: %q, was %q", width, s, got, want)
				}
			}
		}
	}
}

// countingFace counts how many letters are measured.
type countingFace struct {
	font.Face
	n *int
}

func (c countingFace) GlyphAdvance(r rune) (fixed.Int26_6, bool) {
	*c.n++
	return c.Face.GlyphAdvance(r)
}

func TestFit_ALongLineIsNotMeasuredToItsEnd(t *testing.T) {
	reg, _, err := faces()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	fit(countingFace{reg, &n}, strings.Repeat("0123456789 ", 100_000), linesW-2*linesMargin)
	if n > 20_000 {
		t.Fatalf("%d letters measured for one line of the page", n)
	}
}
