package thumb

import (
	"bytes"
	"context"
	"image"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/image/font/opentype"
)

// Task #544: on a server that has Noto Sans CJK (the full image), Chinese,
// Japanese and Korean lines are drawn. testdata/cjk is the first three fonts
// of the real collection, cut to the letters used here.
const cjkSubset = "testdata/cjk/NotoSansCJK-subset.ttc"

// setCJK makes this machine one with, or without, the CJK font.
func setCJK(t *testing.T, fonts []*opentype.Font) {
	t.Helper()
	old := cjkLoad
	cjkLoad = func() []*opentype.Font { return fonts }
	t.Cleanup(func() { cjkLoad = old })
}

func subset(t *testing.T) []*opentype.Font {
	t.Helper()
	fonts := openCJK([]string{"testdata/cjk/not-there.ttc", cjkSubset})
	require.Len(t, fonts, cjkFonts)
	return fonts
}

func TestCJK_LinesAndNamesAreDrawn(t *testing.T) {
	setCJK(t, subset(t))
	f := newArchiveFixture(t, nil)
	for name, body := range map[string]string{
		"issue199.txt": "FILEX TEST 12345\n한국어 테스트\n대한민국 서울특별시\nEnglish ABCDEF\n日本語テスト\n中文测试\n",
		"korean.md":    "# 회의록\n\n안건 1\n",
		"chinese.txt":  "会议记录\n",
	} {
		n := f.put(name, []byte(body))
		n.Mime = "text/plain; charset=utf-8"
		require.NoError(t, f.p.GenerateThumb(context.Background(), n), name)
		require.Equal(t, "ready", f.row(n.ID).State, name)
	}
	zip := f.put("belgeler.zip", zipOf(t, []string{"README.md", "회의록.txt"}, false))
	require.NoError(t, f.p.GenerateThumb(context.Background(), zip))
	require.Equal(t, "ready", f.row(zip.ID).State)
}

// The letters themselves, not boxes: two different ones differ, and one Han
// letter takes the shape of the language around it.
func TestCJK_TheLettersOfTheLanguage(t *testing.T) {
	setCJK(t, subset(t))
	pix := func(s string) []byte {
		t.Helper()
		img, err := drawLines("", []textLine{{Text: s}})
		require.NoError(t, err, s)
		return img.(*image.RGBA).Pix
	}
	require.False(t, bytes.Equal(pix("中"), pix("文")))
	require.False(t, bytes.Equal(pix("한"), pix("국")))

	fonts := cjkLoad()
	for text, want := range map[string]*opentype.Font{
		"直":     fonts[cjkSimplified],
		"直テ":    fonts[cjkJapanese],
		"直한":    fonts[cjkKorean],
		"한テ":    fonts[cjkJapanese],
		"Latin": nil,
	} {
		require.Same(t, want, cjkFor("", []textLine{{Text: text}}), text)
	}
	glyph := func(f *opentype.Font) []byte {
		setCJK(t, []*opentype.Font{f, f, f})
		return pix("直")
	}
	require.False(t, bytes.Equal(glyph(fonts[cjkSimplified]), glyph(fonts[cjkJapanese])))
}

// A script neither font has is still skipped, once: the row says the CJK font
// was asked, so a listing does not draw it over and over. A row skipped
// before the font was there is drawn.
func TestCJK_ARowSkippedWithoutTheFontIsDrawnOnce(t *testing.T) {
	f := newArchiveFixture(t, nil)
	n := f.put("arabic.txt", []byte("محضر الاجتماع\n"))
	n.Mime = "text/plain; charset=utf-8"
	later := time.Now().Add(time.Hour)
	assess := func() Verdict { return f.p.Assess(n, f.row(n.ID), later) }

	setCJK(t, nil)
	require.ErrorIs(t, f.p.GenerateThumb(context.Background(), n), ErrSkipped)
	require.Equal(t, "no_glyphs", f.row(n.ID).Error)
	require.Equal(t, Leave, assess(), "no font: nothing changed")

	setCJK(t, subset(t))
	require.Equal(t, Render, assess(), "the font arrived")
	require.ErrorIs(t, f.p.GenerateThumb(context.Background(), n), ErrSkipped)
	require.Equal(t, "no_glyphs:cjk", f.row(n.ID).Error)
	require.True(t, IsNoGlyphs(f.row(n.ID).Error))
	require.Empty(t, NoteForReason(f.row(n.ID).Error))
	require.Equal(t, Leave, assess(), "asked already")
}

// Uploads are drawn side by side on one shared font (textdraw_test.go).
func TestCJK_DrawnSideBySide(t *testing.T) {
	setCJK(t, subset(t))
	want, err := drawLines("", []textLine{{Text: "한국어 日本語テスト 中文"}})
	require.NoError(t, err)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 20 {
				got, err := drawLines("", []textLine{{Text: "한국어 日本語テスト 中文"}})
				if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
					t.Error("drawn differently beside another", err)
					return
				}
			}
		})
	}
	wg.Wait()
}
