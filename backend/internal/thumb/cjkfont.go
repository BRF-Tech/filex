package thumb

import (
	"image"
	"log/slog"
	"os"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// The letters of Chinese, Japanese and Korean text, for the thumbnails made of
// lines (textdraw.go), come from Noto Sans CJK where the machine has it. The
// full container image does, for Ghostscript and poppler; embedding a face
// would add megabytes to every binary for them (task #544).
//
// ⚠ The collection is 19 MB and is never read whole: it stays open and sfnt
// reads the tables and the glyphs it needs. Its Fonts are shared, each drawing
// brings its own buffer and faces (see faces).

// cjkFontPaths is where the systems filex runs on install it: Alpine (the full
// image), Debian and Ubuntu, Fedora, Arch. Fixed places, no search.
var cjkFontPaths = []string{
	"/usr/share/fonts/noto/NotoSansCJK-Regular.ttc",
	"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
	"/usr/share/fonts/google-noto-cjk/NotoSansCJK-Regular.ttc",
	"/usr/share/fonts/google-noto-sans-cjk-fonts/NotoSansCJK-Regular.ttc",
	"/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.ttc",
}

// The collection's fonts, in its order. One code point of Han is drawn
// differently in each, so the text picks (cjkFor).
const (
	cjkJapanese = iota
	cjkKorean
	cjkSimplified
	cjkFonts
)

// cjkLoad opens the installed collection once; nil without one.
var cjkLoad = sync.OnceValue(func() []*opentype.Font { return openCJK(cjkFontPaths) })

func openCJK(paths []string) []*opentype.Font {
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		fonts, err := parseCJK(f)
		if err == nil {
			return fonts // f stays open: the fonts read from it.
		}
		_ = f.Close()
		slog.Warn("thumb: the CJK font could not be read", slog.String("path", p), slog.String("err", err.Error()))
	}
	return nil
}

func parseCJK(f *os.File) ([]*opentype.Font, error) {
	c, err := opentype.ParseCollectionReaderAt(f)
	if err != nil {
		return nil, err
	}
	out := make([]*opentype.Font, cjkFonts)
	for i := range out {
		// A file with fewer fonts (one language's) draws everything in its last.
		if out[i], err = c.Font(min(i, c.NumFonts()-1)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// cjkFor is the font for the letters of these lines that filex's own font
// lacks: Japanese when there is kana, Korean when there is Hangul, else
// Chinese. nil when none of them is there, or no font is.
func cjkFor(header string, lines []textLine) *opentype.Font {
	var all strings.Builder
	all.WriteString(header)
	for _, ln := range lines {
		all.WriteString(ln.Text)
	}
	which, needed := cjkSimplified, false
	for _, r := range all.String() {
		switch {
		case unicode.In(r, unicode.Hiragana, unicode.Katakana):
			which, needed = cjkJapanese, true
		case unicode.Is(unicode.Hangul, r):
			needed = true
			if which != cjkJapanese {
				which = cjkKorean
			}
		case unicode.In(r, unicode.Han, unicode.Bopomofo):
			needed = true
		}
	}
	if !needed {
		return nil
	}
	if fonts := cjkLoad(); fonts != nil {
		return fonts[which]
	}
	return nil
}

// noGlyphsTried is what a row records, after SkipNoGlyphs, when Noto Sans CJK
// was here and the text still held a letter neither font has. A row without it
// was skipped by a server that had no such font, or by a version that did not
// ask: it is drawn again once there is one (glyphsArrived).
const noGlyphsTried = SkipNoGlyphs + ":cjk"

func noGlyphsReason() string {
	if cjkLoad() != nil {
		return noGlyphsTried
	}
	return SkipNoGlyphs
}

// IsNoGlyphs reports whether a reason is SkipNoGlyphs, as recorded with or
// without the CJK font.
func IsNoGlyphs(reason string) bool { return reason == SkipNoGlyphs || reason == noGlyphsTried }

func glyphsArrived(reason string) bool { return reason == SkipNoGlyphs && cjkLoad() != nil }

// fallbackFace draws a letter in filex's own font, and one that lacks in the
// CJK font. For one drawing, like every Face.
type fallbackFace struct {
	font.Face // filex's own
	cjk       font.Face
	font      *opentype.Font // what Face is made of
	buf       sfnt.Buffer
}

func (f *fallbackFace) of(r rune) font.Face {
	if hasGlyph(f.font, &f.buf, r) {
		return f.Face
	}
	if _, ok := f.cjk.GlyphAdvance(r); ok {
		return f.cjk
	}
	return f.Face
}

func (f *fallbackFace) Glyph(dot fixed.Point26_6, r rune) (image.Rectangle, image.Image, image.Point, fixed.Int26_6, bool) {
	return f.of(r).Glyph(dot, r)
}

func (f *fallbackFace) GlyphAdvance(r rune) (fixed.Int26_6, bool) { return f.of(r).GlyphAdvance(r) }

func (f *fallbackFace) GlyphBounds(r rune) (fixed.Rectangle26_6, fixed.Int26_6, bool) {
	return f.of(r).GlyphBounds(r)
}

// Kern: Go Mono has none, and a pair across two fonts has none.
func (f *fallbackFace) Kern(rune, rune) fixed.Int26_6 { return 0 }
