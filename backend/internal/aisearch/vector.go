package aisearch

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

// chunkVersion is part of the profile: change how text is cut, prefixed or
// quantised, and every file is indexed again.
const chunkVersion = "1"

// chunkRunes is how long a passage is, chunkOverlap how much of the one
// before it repeats: a sentence cut by the end of a passage is whole in the
// next.
const (
	chunkRunes   = 1600
	chunkOverlap = 200
)

// Passage is a piece of a file's text and where it stands in it, in bytes.
type Passage struct {
	Text       string
	Start, End int
}

// Passages cuts the first maxRunes characters of text into pieces of about
// chunkRunes, each ended at a space where one is near.
func Passages(text string, maxRunes int) []Passage {
	// at[i] is the byte where rune i begins; at[len] the end.
	at := make([]int, 0, min(len(text), maxRunes)+1)
	for i := range text {
		if len(at) == maxRunes {
			break
		}
		at = append(at, i)
	}
	n := len(at)
	end := len(text)
	if n == maxRunes && n > 0 {
		_, w := utf8.DecodeRuneInString(text[at[n-1]:])
		end = at[n-1] + w
	}
	at = append(at, end)

	var out []Passage
	for from := 0; from < n; {
		to := min(from+chunkRunes, n)
		if to < n {
			for back := to; back > to-chunkOverlap; back-- {
				if r, _ := utf8.DecodeRuneInString(text[at[back]:]); unicode.IsSpace(r) {
					to = back
					break
				}
			}
		}
		if s := text[at[from]:at[to]]; strings.TrimSpace(s) != "" {
			out = append(out, Passage{Text: strings.ToValidUTF8(s, " "), Start: at[from], End: at[to]})
		}
		if to == n {
			break
		}
		from = to - chunkOverlap
	}
	return out
}

// forDocument and forQuery add the words some models were trained to expect
// before a text to be found and before a question.
func forDocument(model, text string) string {
	return prefix(model, "search_document: ", "passage: ") + text
}
func forQuery(model, text string) string { return prefix(model, "search_query: ", "query: ") + text }

func prefix(model, nomic, e5 string) string {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "nomic-embed-text"):
		return nomic
	case strings.Contains(m, "e5-") || strings.HasSuffix(m, "e5"):
		return e5
	}
	return ""
}

// quantise rounds each number of v to a signed byte, scaled by the largest. nil
// for a vector with no direction (all zeros, not finite).
func quantise(v []float32) []byte {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	norm := math.Sqrt(sum)
	if norm == 0 || math.IsNaN(norm) || math.IsInf(norm, 0) {
		return nil
	}
	// Scaled by the largest number, not by the length: in a thousand
	// dimensions every number of a unit vector is small, and rounding it to
	// 1/127 would leave a handful of steps.
	var top float64
	for _, x := range v {
		top = math.Max(top, math.Abs(float64(x)))
	}
	out := make([]byte, len(v))
	for i, x := range v {
		out[i] = byte(int8(math.Round(float64(x) / top * 127)))
	}
	return out
}

// similarity is the cosine of the angle between two quantised vectors, -1 to
// 1; ok is false when they cannot be compared (two lengths).
func similarity(a, b []byte) (float64, bool) {
	if len(a) != len(b) || len(a) == 0 {
		return 0, false
	}
	var dot, na, nb int64
	for i := range a {
		x, y := int64(int8(a[i])), int64(int8(b[i]))
		dot += x * y
		na += x * x
		nb += y * y
	}
	if na == 0 || nb == 0 {
		return 0, false
	}
	return float64(dot) / (math.Sqrt(float64(na)) * math.Sqrt(float64(nb))), true
}
