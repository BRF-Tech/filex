package textot

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// diffMax bounds the work of Diff: with more differing lines than this, what
// lies between the first and the last difference is one replacement.
const diffMax = 1500

// Diff is a change that makes b of a. It keeps the lines the two have in
// common, and of a line that differs what is the same at its start and end:
// what somebody did in an editor, near enough, so that a change another person
// made elsewhere in the text stays where it is (Transform).
func Diff(a, b string) Op {
	from, to := split(a), split(b)
	start := 0
	for start < len(from) && start < len(to) && from[start] == to[start] {
		start++
	}
	end := 0
	for end < len(from)-start && end < len(to)-start && from[len(from)-1-end] == to[len(to)-1-end] {
		end++
	}
	var o Op
	kept := func(lines []string) {
		for _, l := range lines {
			o.keep(Len(l))
		}
	}
	kept(from[:start])
	x, y := from[start:len(from)-end], to[start:len(to)-end]
	i, j := 0, 0
	for _, m := range common(x, y) {
		o.replace(strings.Join(x[i:m.a], ""), strings.Join(y[j:m.b], ""))
		kept(x[m.a : m.a+m.n])
		i, j = m.a+m.n, m.b+m.n
	}
	o.replace(strings.Join(x[i:], ""), strings.Join(y[j:], ""))
	kept(from[len(from)-end:])
	return o
}

// Cost is how many characters the change puts in and takes out.
func (o Op) Cost() int {
	n := 0
	for _, p := range o {
		n += p.Delete + Len(p.Insert)
	}
	return n
}

// split cuts s after every line end.
func split(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// replace makes b of the piece a, but for the characters the two begin and end
// with.
func (o *Op) replace(a, b string) {
	head := 0
	for head < len(a) && head < len(b) {
		r, n := utf8.DecodeRuneInString(a[head:])
		if q, m := utf8.DecodeRuneInString(b[head:]); q != r || m != n {
			break
		}
		head += n
	}
	o.keep(Len(a[:head]))
	a, b = a[head:], b[head:]
	tail := 0
	for tail < len(a) && tail < len(b) {
		r, n := utf8.DecodeLastRuneInString(a[:len(a)-tail])
		if q, m := utf8.DecodeLastRuneInString(b[:len(b)-tail]); q != r || m != n {
			break
		}
		tail += n
	}
	o.insert(b[:len(b)-tail])
	o.delete(Len(a[:len(a)-tail]))
	o.keep(Len(a[len(a)-tail:]))
}

// match is n lines that are the same from line a of one and line b of the other.
type match struct{ a, b, n int }

// common is the longest common lines of x and y, in order (Myers' O(ND)
// difference); nil when they differ in more than diffMax.
func common(x, y []string) []match {
	if len(x) == 0 || len(y) == 0 {
		return nil
	}
	top := min(len(x)+len(y), diffMax)
	// reach[k+top] is how far into x a path on diagonal k got.
	reach := make([]int32, 2*top+2)
	var trace [][]int32
	for d := 0; d <= top; d++ {
		trace = append(trace, slices.Clone(reach[top-d:top+d+1]))
		for k := -d; k <= d; k += 2 {
			var i int
			if k == -d || (k != d && reach[top+k-1] < reach[top+k+1]) {
				i = int(reach[top+k+1])
			} else {
				i = int(reach[top+k-1]) + 1
			}
			j := i - k
			for i < len(x) && j < len(y) && x[i] == y[j] {
				i++
				j++
			}
			reach[top+k] = int32(i)
			if i >= len(x) && j >= len(y) {
				return walk(trace, len(x), len(y))
			}
		}
	}
	return nil
}

// walk goes the way back from the end and collects the matches on it.
func walk(trace [][]int32, i, j int) []match {
	var out []match
	for d := len(trace) - 1; d >= 0; d-- {
		// was(k) is reach before round d, whose diagonals are -d..d.
		was := func(k int) int {
			if k < -d || k > d {
				return -1
			}
			return int(trace[d][k+d])
		}
		k := i - j
		pi, pj := 0, 0
		if d > 0 {
			pk := k - 1
			if k == -d || (k != d && was(k-1) < was(k+1)) {
				pk = k + 1
			}
			pi = was(pk)
			pj = pi - pk
		}
		si, sj := pi, pj // after the one step off the diagonal
		if d > 0 {
			if i-j > pi-pj {
				si++
			} else {
				sj++
			}
		}
		if n := i - si; n > 0 {
			out = append(out, match{si, sj, n})
		}
		i, j = pi, pj
	}
	slices.Reverse(out)
	return out
}
