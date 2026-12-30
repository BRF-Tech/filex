package thumb

import (
	"errors"
	"image"
	"image/color"
	"image/draw"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/gomonobold"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/text/unicode/norm"
)

// SkipNoGlyphs is the reason a text or archive thumbnail records when a line
// it would draw holds a letter no font here has a glyph for: Arabic, Hebrew,
// Thai, Devanagari and every other script beyond the embedded Go Mono's Latin,
// Greek and Cyrillic, and Korean, Chinese and Japanese where Noto Sans CJK is
// not installed (cjkfont.go; GitHub #199, task #543). Such a file keeps its
// type icon. Nothing is wrong with the file, so it gets no
// marker (notes.go); the repair tab lists it with the reason.
const SkipNoGlyphs = "no_glyphs"

// errNoGlyphs is drawLines' answer for such a line.
var errNoGlyphs = errors.New("thumb: a letter no font here can draw")

// A thumbnail made of lines of text: a text file's first lines (text.go), an
// archive's entry names (archive.go). Landscape, the shape of the cards and of
// the prints a folder shows, drawn in the Go fonts filex embeds, on a page
// that reads on a light theme and a dark one.
const (
	linesW      = 320
	linesH      = 240
	linesMargin = 14
	linesSize   = 13
	linesLead   = 16
)

var (
	linesPaper = color.RGBA{0xFB, 0xFB, 0xF8, 0xFF}
	linesInk   = color.RGBA{0x2A, 0x2E, 0x36, 0xFF}
	linesMuted = color.RGBA{0x7A, 0x80, 0x8A, 0xFF}
	linesRule  = color.RGBA{0xE2, 0xE4, 0xE8, 0xFF}
)

// textLine is one line to draw: bold for a heading or a folder, muted for a
// note under the list (how many more).
type textLine struct {
	Text  string
	Bold  bool
	Muted bool
}

var (
	fontsOnce             sync.Once
	regularFont, boldFont *opentype.Font
	fontsErr              error

	faceOptions = &opentype.FaceOptions{Size: linesSize, DPI: 72, Hinting: font.HintingFull}
)

// faces returns a regular and a bold face for ONE drawing.
//
// ⚠⚠ The parsed fonts are shared, the faces are not. "A Face is not safe to
// use concurrently" (golang.org/x/image/font/opentype): it keeps a glyph
// buffer of its own. Text and archive thumbnails are drawn on whichever
// goroutine finished the upload, so two are drawn at once all the time, and
// one package-wide Face raced on that buffer: a full e2e run on 2026-10-01
// died with "index out of range [3] with length 0" in sfnt.LoadGlyph under
// drawLines, and the panic took the whole server down. Parsing is the costly
// part and an opentype.Font is safe to share; a Face is a small struct, so
// every drawing gets its own pair and thumbnails still draw in parallel.
func faces() (font.Face, font.Face, error) {
	fontsOnce.Do(func() {
		if regularFont, fontsErr = opentype.Parse(gomono.TTF); fontsErr != nil {
			return
		}
		boldFont, fontsErr = opentype.Parse(gomonobold.TTF)
	})
	if fontsErr != nil {
		return nil, nil, fontsErr
	}
	regular, err := opentype.NewFace(regularFont, faceOptions)
	if err != nil {
		return nil, nil, err
	}
	bold, err := opentype.NewFace(boldFont, faceOptions)
	if err != nil {
		return nil, nil, err
	}
	return regular, bold, nil
}

// drawLines draws lines top down, each cut to the page's width with an
// ellipsis, as many as fit. header, when not empty, is a strip across the
// top (an archive's kind and count).
//
// ⚠ A letter the font has no glyph for is NOT drawn as the font's empty box:
// drawLines answers errNoGlyphs and the file keeps its type icon (GitHub #199:
// a Korean, Chinese and Japanese text file came out as rows of boxes on the
// Home page, while the explorer's own cards, drawn by the browser, read
// fine). A picture of boxes says the file is something it is not. Only the
// part of a line that is drawn counts: a letter past the page's width, or
// below its last line, is not asked about.
//
// The letters Go Mono lacks are taken from Noto Sans CJK where it is
// installed (cjkfont.go).
func drawLines(header string, lines []textLine) (image.Image, error) {
	reg, bld, err := faces()
	if err != nil {
		return nil, err
	}
	// One buffer per drawing, like the faces: sfnt's lookups are safe to run
	// at once only with a buffer each.
	var buf sfnt.Buffer
	regular, bold := letters{regularFont, nil}, letters{boldFont, nil}
	if cjk := cjkFor(header, lines); cjk != nil {
		face, err := opentype.NewFace(cjk, faceOptions)
		if err != nil {
			return nil, err
		}
		regular.cjk, bold.cjk = cjk, cjk
		reg = &fallbackFace{Face: reg, cjk: face, font: regularFont}
		bld = &fallbackFace{Face: bld, cjk: face, font: boldFont}
	}
	img := image.NewRGBA(image.Rect(0, 0, linesW, linesH))
	draw.Draw(img, img.Bounds(), image.NewUniform(linesPaper), image.Point{}, draw.Src)
	y := linesMargin
	if header != "" {
		s := fit(bld, drawable(bold, &buf, header), linesW-2*linesMargin)
		if !legible(bold, &buf, s) {
			return nil, errNoGlyphs
		}
		draw.Draw(img, image.Rect(0, 0, linesW, linesMargin+linesLead+4), image.NewUniform(linesRule), image.Point{}, draw.Src)
		put(img, bld, linesMuted, linesMargin, y+linesSize-2, s)
		y += linesLead + 10
	}
	for _, ln := range lines {
		if y+linesLead > linesH-linesMargin/2 {
			break
		}
		face, f, ink := reg, regular, linesInk
		if ln.Bold {
			face, f = bld, bold
		}
		if ln.Muted {
			ink = linesMuted
		}
		s := fit(face, drawable(f, &buf, ln.Text), linesW-2*linesMargin)
		if !legible(f, &buf, s) {
			return nil, errNoGlyphs
		}
		put(img, face, ink, linesMargin, y+linesSize-2, s)
		y += linesLead
	}
	return img, nil
}

// drawable is s as the page draws it. Composed (NFC), so a letter written as
// a base and a combining accent - how a Mac names files, and so a ZIP made on
// one - is the one precomposed glyph the font has. Without the characters
// that are invisible by definition (format characters: a byte order mark, a
// zero-width space or joiner, a direction mark; variation selectors), which
// the font has no glyph for and were drawn as a box at the start of every
// text file saved with a byte order mark. A space the font lacks (a
// no-break or an ideographic one) is a plain space.
func drawable(f letters, buf *sfnt.Buffer, s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Cf, r), unicode.Is(unicode.Variation_Selector, r):
			return -1
		case unicode.Is(unicode.Zs, r) && !hasGlyph(f.own, buf, r):
			return ' '
		}
		return r
	}, norm.NFC.String(s))
}

// letters are the fonts one line is drawn in: filex's own, and Noto Sans CJK
// (nil where it is not installed, or the drawing needs none of it) for what
// that lacks.
type letters struct{ own, cjk *opentype.Font }

func (l letters) has(buf *sfnt.Buffer, r rune) bool {
	return hasGlyph(l.own, buf, r) || (l.cjk != nil && hasGlyph(l.cjk, buf, r))
}

// legible: the fonts have a glyph for every letter, combining mark and digit
// of s. A symbol it lacks (an emoji, a currency sign, a check mark) is still
// drawn as the font's box, as before: one missing symbol leaves the line
// readable, and a text file with an emoji in a heading keeps its thumbnail.
func legible(f letters, buf *sfnt.Buffer, s string) bool {
	for _, r := range s {
		if (unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsNumber(r)) && !f.has(buf, r) {
			return false
		}
	}
	return true
}

// hasGlyph: the font maps r to a glyph of its own; glyph 0 is the font's
// "missing" box.
func hasGlyph(f *opentype.Font, buf *sfnt.Buffer, r rune) bool {
	x, err := f.GlyphIndex(buf, r)
	return err == nil && x != 0
}

func put(dst draw.Image, face font.Face, ink color.Color, x, baseline int, s string) {
	d := &font.Drawer{Dst: dst, Src: image.NewUniform(ink), Face: face, Dot: fixed.P(x, baseline)}
	d.DrawString(s)
}

// fit cuts s to width pixels, ending in an ellipsis when it had to cut.
func fit(face font.Face, s string, width int) string {
	end, over := within(face, s, width)
	if !over {
		return s
	}
	// Past the edge nothing counts: a file of one line can be of any length,
	// and measuring it again for every letter taken off took seconds.
	s = s[:end]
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

// within is how much of s, measured as font.MeasureString does, is drawn
// before the width is passed; over is whether it is passed at all.
func within(face font.Face, s string, width int) (end int, over bool) {
	var at fixed.Int26_6
	prev := rune(-1)
	for i, r := range s {
		if prev >= 0 {
			at += face.Kern(prev, r)
		}
		a, _ := face.GlyphAdvance(r)
		at += a
		if at.Round() > width {
			return min(i+utf8.RuneLen(r), len(s)), true
		}
		prev = r
	}
	return len(s), false
}
