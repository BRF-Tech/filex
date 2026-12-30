package textot

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

type pair struct {
	Name       string
	A, B       json.RawMessage
	A2, B2     json.RawMessage
	Want       json.RawMessage
	Text, JSON string
	Op         json.RawMessage
}

type vectors struct {
	Length [][]any
	Apply  []struct {
		Name, Text, Want string
		Op               json.RawMessage
	}
	Misfit    []pair
	Parse     []pair
	Refuse    []string
	Transform []pair
	Compose   []pair
	Misfits   []pair
	Change    []struct {
		N, At, Del int
		Ins        string
		Want       json.RawMessage
	}
	Random struct {
		Seed          uint32
		Rounds, Every int
		SHA256        []string
	}
}

func load(t *testing.T) (v vectors) {
	t.Helper()
	raw, err := os.ReadFile("testdata/vectors.json")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &v))
	return v
}

func op(t *testing.T, raw json.RawMessage) Op {
	t.Helper()
	o, err := Parse(raw)
	require.NoError(t, err, "%s", raw)
	return o
}

func text(t *testing.T, o Op) string {
	t.Helper()
	b, err := o.MarshalJSON() // json.Marshal would escape <, > and & on top
	require.NoError(t, err)
	return string(b)
}

func same(t *testing.T, want json.RawMessage, got Op, name string) {
	t.Helper()
	require.JSONEq(t, string(want), text(t, got), name)
	require.True(t, op(t, want).Equal(got), name)
}

func TestVectors(t *testing.T) {
	v := load(t)
	for _, c := range v.Length {
		require.EqualValues(t, c[1], Len(c[0].(string)), "%q", c[0])
	}
	for _, c := range v.Apply {
		o := op(t, c.Op)
		got, err := o.Apply(c.Text)
		require.NoError(t, err, c.Name)
		require.Equal(t, c.Want, got, c.Name)
		require.Equal(t, Len(c.Text), o.BaseLen(), c.Name)
		require.Equal(t, Len(c.Want), o.TargetLen(), c.Name)
	}
	for _, c := range v.Misfit {
		_, err := op(t, c.Op).Apply(c.Text)
		require.ErrorIs(t, err, ErrLength, "%s", c.Op)
	}
	for _, c := range v.Parse {
		same(t, c.Want, op(t, json.RawMessage(c.JSON)), c.JSON)
	}
	for _, c := range v.Refuse {
		_, err := Parse([]byte(c))
		require.ErrorIs(t, err, ErrForm, c)
	}
	for _, c := range v.Transform {
		a2, b2, err := Transform(op(t, c.A), op(t, c.B))
		require.NoError(t, err, c.Name)
		same(t, c.A2, a2, c.Name)
		same(t, c.B2, b2, c.Name)
	}
	for _, c := range v.Compose {
		got, err := Compose(op(t, c.A), op(t, c.B))
		require.NoError(t, err, c.Name)
		same(t, c.Want, got, c.Name)
	}
	for _, c := range v.Misfits {
		_, err := Compose(op(t, c.A), op(t, c.B))
		require.ErrorIs(t, err, ErrLength)
		_, _, err = Transform(op(t, c.A), op(t, c.B))
		require.ErrorIs(t, err, ErrLength)
	}
	for _, c := range v.Change {
		got, err := Change(c.N, c.At, c.Del, c.Ins)
		require.NoError(t, err)
		same(t, c.Want, got, c.Ins)
	}
	_, err := Change(3, 2, 2, "")
	require.ErrorIs(t, err, ErrLength)
	_, err = Change(0, 0, 0, "\xff")
	require.ErrorIs(t, err, ErrForm)
}

// The draw of the random changes, the same in web/tests/lib/textOt.test.ts:
// mulberry32, and pieces of text that a browser and Go count differently.
type draw struct{ s uint32 }

func (d *draw) n(max int) int {
	d.s += 0x6D2B79F5
	t := d.s
	t = (t ^ t>>15) * (t | 1)
	t ^= t + (t^t>>7)*(t|61)
	return int((t ^ t>>14) % uint32(max))
}

var pieces = []string{"a", "bc", " ", "\r\n", "\n", "\u015f\u0130", "e\u0301", "\U0001F600", "\U0001F469\u200d\U0001F467", "\ufeff", "<&>\"\\"}

func (d *draw) change(length int) Op {
	var o Op
	if length < 30 {
		o.insert(pieces[d.n(len(pieces))] + pieces[d.n(len(pieces))])
	}
	for left := length; left > 0; {
		k := d.n(10)
		switch {
		case k < 6:
			n := 1 + d.n(min(left, 30))
			o.keep(n)
			left -= n
		case k < 8:
			if length < 400 {
				o.insert(pieces[d.n(len(pieces))])
			}
		default:
			n := 1 + d.n(min(left, 8))
			o.delete(n)
			left -= n
		}
	}
	return o
}

// Ten thousand random changes: every pair of them comes to one text whichever
// was first, one change made of two does what the two do, and all of it is byte
// for byte what the browser's half makes (the digests).
func TestTenThousandRandomChanges(t *testing.T) {
	v := load(t).Random
	d := &draw{s: v.Seed}
	h := sha256.New()
	now := ""
	var digests []string
	for i := 1; i <= v.Rounds; i++ {
		a, b := d.change(Len(now)), d.change(Len(now))
		a2, b2, err := Transform(a, b)
		require.NoError(t, err)
		both, err := Compose(a, b2)
		require.NoError(t, err)
		one := apply(t, b2, apply(t, a, now))
		require.Equal(t, one, apply(t, a2, apply(t, b, now)), "round %d", i)
		require.Equal(t, one, apply(t, both, now), "round %d", i)
		for _, o := range []Op{a, b, a2, b2, both} {
			back := op(t, json.RawMessage(text(t, o)))
			require.True(t, back.Equal(o), "round %d: one change has one spelling", i)
			line(h, text(t, o))
		}
		line(h, one)
		now = one
		if i%v.Every == 0 {
			digests = append(digests, hex.EncodeToString(h.Sum(nil)))
		}
	}
	require.Equal(t, v.SHA256, digests)
}

func line(h hash.Hash, s string) {
	_, _ = h.Write([]byte(s))
	_, _ = h.Write([]byte{'\n'})
}

func apply(t *testing.T, o Op, s string) string {
	t.Helper()
	out, err := o.Apply(s)
	require.NoError(t, err)
	return out
}
