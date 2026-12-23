package thumb

import (
	"bytes"
	"context"
	"image"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// GitHub #199 (task #543): a text file in Korean, Chinese and Japanese came
// out of the server as rows of boxes. The text and archive thumbnails are
// drawn in Go Mono, which has Latin, Greek and Cyrillic and nothing of those
// scripts: every letter it lacks was drawn as its empty "missing" glyph. Such
// a file now keeps its type icon, skipped as no_glyphs, and nothing of it is
// cached. These tests are a server without Noto Sans CJK, whatever the machine
// that runs them has; cjkfont_test.go is one with it.

func TestText_ScriptTheFontLacksKeepsTheTypeIcon(t *testing.T) {
	setCJK(t, nil)
	for name, body := range map[string]string{
		// The issue's own file: two lines the font draws, four it cannot.
		"issue199.txt": "FILEX TEST 12345\n한국어 테스트\n대한민국 서울특별시\nEnglish ABCDEF\n日本語テスト\n中文测试\n",
		"korean.md":    "# 회의록\n\n안건 1\n",
		"chinese.txt":  "会议记录\n",
		"japanese.txt": "議事録\nテスト\n",
		"arabic.txt":   "محضر الاجتماع\n",
		"hebrew.txt":   "פרוטוקול\n",
		"thai.txt":     "บันทึกการประชุม\n",
		"hindi.txt":    "बैठक\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := newArchiveFixture(t, nil)
			n := f.put(name, []byte(body))
			n.Mime = "text/plain; charset=utf-8"
			require.ErrorIs(t, f.p.GenerateThumb(context.Background(), n), ErrSkipped)
			row := f.row(n.ID)
			require.Equal(t, "skipped", row.State)
			require.Equal(t, "no_glyphs", row.Error, "the wire code the repair tab reads")
			_, err := os.Stat(f.p.CachePath(n.ID))
			require.True(t, os.IsNotExist(err), "no picture of boxes is cached: %v", err)
			require.Empty(t, NoteForReason(row.Error), "nothing is wrong with the file: no marker on it")
		})
	}
}

// What the font draws keeps its picture: Latin with its accents, Turkish,
// Greek and Cyrillic. A symbol it lacks (an emoji, the lira sign, a check
// mark) does not cost a file its thumbnail. And only what is drawn is asked
// about: a letter past the page's width, or below its last line, is not.
func TestText_LegibleLinesAreDrawn(t *testing.T) {
	var deep strings.Builder
	for i := 0; i < 15; i++ {
		deep.WriteString("line\n")
	}
	deep.WriteString("한국어\n")
	for name, body := range map[string]string{
		"latin.txt":   "Ödeme planı: şubat, çarşamba, İstanbul\nCafé naïve façade\nΑθήνα Москва\n",
		"symbols.md":  "# Release 🚀\nPrice 100 ₺ ✓ done\n",
		"wide.txt":    strings.Repeat("a", 80) + "한국어\n",
		"deep.txt":    deep.String(),
		"invalid.txt": "caf\xe9 au lait\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := newArchiveFixture(t, nil)
			n := f.put(name, []byte(body))
			n.Mime = "text/plain; charset=utf-8"
			require.NoError(t, f.p.GenerateThumb(context.Background(), n))
			row := f.row(n.ID)
			require.Equal(t, "ready", row.State, row.Error)
		})
	}
}

// An archive's names are drawn the same way: a name in a script the font
// lacks keeps the archive's type icon. A name a Mac wrote (a base letter and
// a combining accent) is drawn as the composed letter the font has.
func TestArchive_NamesTheFontLacks(t *testing.T) {
	setCJK(t, nil)
	f := newArchiveFixture(t, nil)
	n := f.put("belgeler.zip", zipOf(t, []string{"README.md", "회의록.txt", "docs/a.md"}, false))
	require.ErrorIs(t, f.p.GenerateThumb(context.Background(), n), ErrSkipped)
	row := f.row(n.ID)
	require.Equal(t, "skipped", row.State)
	require.Equal(t, "no_glyphs", row.Error, "the wire code the repair tab reads")

	acute := string(rune(0x0301))
	mac := f.put("mac.zip", zipOf(t, []string{"Re" + acute + "sume" + acute + ".pdf", "notes.txt"}, false))
	require.NoError(t, f.p.GenerateThumb(context.Background(), mac))
	require.Equal(t, "ready", f.row(mac.ID).State, f.row(mac.ID).Error)
}

// Characters that are invisible by definition are not drawn: a byte order
// mark at the start of a file saved by Windows Notepad, a zero-width space,
// a variation selector. They were drawn as the font's box. A letter written
// as a base and a combining accent is drawn as the composed letter, and a
// space the font lacks as a space.
func TestDrawLines_InvisiblesAndDecomposedLetters(t *testing.T) {
	bom := string(rune(0xFEFF))
	zwsp := string(rune(0x200B))
	vs16 := string(rune(0xFE0F))
	acute := string(rune(0x0301))
	ideo := string(rune(0x3000))
	pix := func(s string) []byte {
		t.Helper()
		img, err := drawLines("", []textLine{{Text: s}})
		require.NoError(t, err, s)
		return img.(*image.RGBA).Pix
	}
	for _, c := range []struct{ name, got, want string }{
		{"byte order mark", bom + "Minutes", "Minutes"},
		{"zero-width space", "Min" + zwsp + "utes", "Minutes"},
		{"variation selector", "Done ©" + vs16, "Done ©"},
		{"decomposed letters", "Re" + acute + "sume" + acute + ".pdf", "Résumé.pdf"},
		{"ideographic space", "a" + ideo + "b", "a b"},
	} {
		t.Run(c.name, func(t *testing.T) {
			require.True(t, bytes.Equal(pix(c.got), pix(c.want)), "%q is not drawn as %q", c.got, c.want)
		})
	}
}
