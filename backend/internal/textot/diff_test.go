package textot

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDiff(t *testing.T) {
	for _, c := range []struct {
		a, b string
		cost int
	}{
		{"", "", 0},
		{"same\n", "same\n", 0},
		{"", "new", 3},
		{"gone\n", "", 5},
		{"a\nb\nc\n", "a\nx\nb\nc\n", 2},
		{"a\nb\nc\nd\n", "a\nB\nc\nD\n", 4},
		{"çok güzel\n", "çok güzeldi\n", 2},
		{"é", "è", 2}, // they begin with the same byte
		{"no end", "no end\n", 1},
	} {
		o := Diff(c.a, c.b)
		got, err := o.Apply(c.a)
		require.NoError(t, err, "%q %q", c.a, c.b)
		require.Equal(t, c.b, got)
		require.Equal(t, c.cost, o.Cost(), "%q %q: %v", c.a, c.b, o)
	}
}

func TestDiff_AnyTwoTexts(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	words := []string{"a\n", "b\n", "ğ\n", "\n", "c d\n", "c e\n", "tail"}
	text := func() string {
		var b strings.Builder
		for range r.IntN(14) {
			b.WriteString(words[r.IntN(len(words))])
		}
		return b.String()
	}
	for range 20000 {
		a, b := text(), text()
		got, err := Diff(a, b).Apply(a)
		require.NoError(t, err, "%q %q", a, b)
		require.Equal(t, b, got)
	}
}

// What two people changed in different lines is all there, whoever is first.
func TestDiff_LeavesTheOthersLines(t *testing.T) {
	base := "one\ntwo\nthree\nfour\n"
	mine, theirs := Diff(base, "one\nTWO\nthree\nfour\nfive\n"), Diff(base, "zero\none\ntwo\nthree\n4\n")
	_, after, err := Transform(theirs, mine)
	require.NoError(t, err)
	got, err := theirs.Apply(base)
	require.NoError(t, err)
	got, err = after.Apply(got)
	require.NoError(t, err)
	require.Equal(t, "zero\none\nTWO\nthree\n4\nfive\n", got)
}

func TestDiff_TooDifferentIsOneReplacement(t *testing.T) {
	a, b := strings.Repeat("a\nx\n", 4000), strings.Repeat("b\ny\n", 4000)
	got, err := Diff("head\n"+a, "head\n"+b).Apply("head\n" + a)
	require.NoError(t, err)
	require.Equal(t, "head\n"+b, got)
}
