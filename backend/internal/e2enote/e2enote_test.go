package e2enote

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type vectors struct {
	FolderKey      string `json:"folder_key"`
	KeyID          string `json:"key_id"`
	OtherFolderKey string `json:"other_folder_key"`
	OtherKeyID     string `json:"other_key_id"`
	SN             string `json:"sn"`
	Notes          []struct {
		Name    string  `json:"name"`
		Ctr     uint64  `json:"ctr"`
		Note    Note    `json:"note"`
		Browser written `json:"browser"`
		Go      written `json:"go"`
	} `json:"notes"`
}

type written struct {
	Plain string `json:"plain"`
	CT    string `json:"ct"`
}

func readVectors(t *testing.T) (v vectors, key, other []byte) {
	t.Helper()
	raw, err := os.ReadFile("testdata/note-vectors.json")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &v))
	key, err = hex.DecodeString(v.FolderKey)
	require.NoError(t, err)
	other, err = hex.DecodeString(v.OtherFolderKey)
	require.NoError(t, err)
	require.NotEmpty(t, v.Notes)
	return v, key, other
}

// testChannel is a channel whose clock the test moves.
func testChannel(t *testing.T, key []byte, at int64) (*Channel, func(time.Duration)) {
	t.Helper()
	c, err := New(key)
	require.NoError(t, err)
	now := time.UnixMilli(at)
	c.now = func() time.Time { return now }
	return c, func(d time.Duration) { now = now.Add(d) }
}

var testKey = bytes.Repeat([]byte{7}, 32)

const testNow = 1_800_000_000_000

// What the browser sealed opens here, and what is sealed here is, byte for
// byte, what the browser's own test opens (web/tests/lib/e2enote.test.ts).
func TestVectors(t *testing.T) {
	v, key, other := readVectors(t)
	id, err := KeyID(key)
	require.NoError(t, err)
	require.Equal(t, v.KeyID, id)
	id, err = KeyID(other)
	require.NoError(t, err)
	require.Equal(t, v.OtherKeyID, id)
	sn, ok := unb64(v.SN)
	require.True(t, ok)

	fromBrowser, _ := testChannel(t, key, v.Notes[0].Note.At)
	fromGo, _ := testChannel(t, key, v.Notes[0].Note.At)
	aead, err := noteAEAD(key, sn)
	require.NoError(t, err)
	for _, n := range v.Notes {
		got, _, err := fromBrowser.Open(1, Sealed{Key: v.KeyID, SN: v.SN, Ctr: n.Ctr, CT: n.Browser.CT})
		require.NoError(t, err, n.Name)
		require.Equal(t, n.Note, got, n.Name)
		got, _, err = fromGo.Open(1, Sealed{Key: v.KeyID, SN: v.SN, Ctr: n.Ctr, CT: n.Go.CT})
		require.NoError(t, err, n.Name)
		require.Equal(t, n.Note, got, n.Name)

		plain, err := json.Marshal(n.Note)
		require.NoError(t, err)
		require.Equal(t, n.Go.Plain, string(plain), n.Name)
		plain, err = pad(plain)
		require.NoError(t, err)
		require.Equal(t, n.Go.CT, b64(sealWith(aead, sn, n.Ctr, plain)), n.Name)
	}
}

func TestOpen_ReplayGoingBackAndSkipping(t *testing.T) {
	a, _ := testChannel(t, testKey, testNow)
	b, _ := testChannel(t, testKey, testNow)
	var s [6]Sealed
	for i := range s {
		var err error
		s[i], err = a.Seal(Note{Action: Editing, Path: "Plan.docx"})
		require.NoError(t, err)
		require.EqualValues(t, i+1, s[i].Ctr)
	}
	// Somebody who joins late does not start at 1, and that is not a loss.
	n, missed, err := b.Open(1, s[1])
	require.NoError(t, err)
	require.False(t, missed)
	require.Equal(t, Note{Action: Editing, Path: "Plan.docx", At: testNow}, n)

	_, _, err = b.Open(1, s[1])
	require.ErrorIs(t, err, ErrReplay, "the same note again")
	_, _, err = b.Open(1, s[0])
	require.ErrorIs(t, err, ErrReplay, "an earlier one")
	_, missed, err = b.Open(1, s[2])
	require.NoError(t, err)
	require.False(t, missed)
	_, missed, err = b.Open(1, s[4])
	require.NoError(t, err)
	require.True(t, missed, "one did not arrive")
	_, _, err = b.Open(1, s[3])
	require.ErrorIs(t, err, ErrReplay, "and coming late does not count")
	_, _, err = b.Open(2, s[5])
	require.ErrorIs(t, err, ErrReplay, "another connection cannot go on in its name")
	_, missed, err = b.Open(1, s[5])
	require.NoError(t, err)
	require.False(t, missed)
}

func TestOpen_Age(t *testing.T) {
	a, _ := testChannel(t, testKey, testNow)
	seal := func() Sealed {
		s, err := a.Seal(Note{Action: Saved, Path: "x"})
		require.NoError(t, err)
		return s
	}
	first, second, third, fourth := seal(), seal(), seal(), seal()

	b, later := testChannel(t, testKey, testNow)
	later(2 * time.Minute)
	_, _, err := b.Open(1, first)
	require.NoError(t, err, "two minutes is not older than two minutes")
	later(time.Millisecond)
	_, missed, err := b.Open(1, third)
	require.ErrorIs(t, err, ErrStale)
	require.True(t, missed, "one that is too old still says another is missing")
	_, _, err = b.Open(1, second)
	require.ErrorIs(t, err, ErrReplay)
	later(-5 * time.Minute)
	_, _, err = b.Open(1, fourth)
	require.ErrorIs(t, err, ErrStale, "from the future: it could be played back until then")
}

// A computer whose clock is wrong is put right by the server's.
func TestJoined_ServerClockAndNewConnection(t *testing.T) {
	a, _ := testChannel(t, testKey, testNow-3*3600_000)
	b, _ := testChannel(t, testKey, testNow+40*60_000)
	require.NoError(t, a.Joined(testNow))
	require.NoError(t, b.Joined(testNow+50))
	one, err := a.Seal(Note{Action: Saved, Path: "x", Version: "v7"})
	require.NoError(t, err)
	n, _, err := b.Open(1, one)
	require.NoError(t, err)
	require.EqualValues(t, testNow, n.At)

	require.NoError(t, a.Joined(testNow))
	two, err := a.Seal(Note{Action: Closed, Path: "x"})
	require.NoError(t, err)
	require.NotEqual(t, one.SN, two.SN, "a connection's own random bytes")
	require.EqualValues(t, 1, two.Ctr)
	_, missed, err := b.Open(2, two)
	require.NoError(t, err)
	require.False(t, missed)

	require.NoError(t, b.Joined(testNow+100))
	_, _, err = b.Open(1, one)
	require.ErrorIs(t, err, ErrReplay, "what was read stays read after a reconnect")
}

func TestOpen_AnotherFolderKeyAndDamage(t *testing.T) {
	a, _ := testChannel(t, testKey, testNow)
	s, err := a.Seal(Note{Action: Rekeyed})
	require.NoError(t, err)
	other, _ := testChannel(t, bytes.Repeat([]byte{8}, 32), testNow)
	_, _, err = other.Open(1, s)
	require.ErrorIs(t, err, ErrOtherKey)
	lied := s
	lied.Key = other.KeyID()
	_, _, err = other.Open(1, lied)
	require.ErrorIs(t, err, ErrForged, "the id is not trusted, the seal is")

	b, _ := testChannel(t, testKey, testNow)
	for name, change := range map[string]func(*Sealed){
		"another counter":    func(s *Sealed) { s.Ctr++ },
		"another sn":         func(s *Sealed) { s.SN = b64(make([]byte, 16)) },
		"a changed byte":     func(s *Sealed) { s.CT = flipFirst(s.CT) },
		"cut short":          func(s *Sealed) { s.CT = s.CT[:40] },
		"nothing":            func(s *Sealed) { s.CT = "" },
		"counter 0":          func(s *Sealed) { s.Ctr = 0 },
		"another sn spelled": func(s *Sealed) { s.SN = s.SN + "=" },
	} {
		bad := s
		change(&bad)
		_, _, err := b.Open(1, bad)
		require.ErrorIs(t, err, ErrForged, name)
	}
	_, _, err = b.Open(1, s)
	require.NoError(t, err, "a forgery does not use up the real note's place")
}

func flipFirst(s string) string {
	if s[0] == 'A' {
		return "B" + s[1:]
	}
	return "A" + s[1:]
}

func TestSeal_LengthSaysNothingOfTheName(t *testing.T) {
	a, _ := testChannel(t, testKey, testNow)
	size := func(path string) int {
		s, err := a.Seal(Note{Action: Saved, Path: path})
		require.NoError(t, err)
		ct, ok := unb64(s.CT)
		require.True(t, ok)
		return len(ct)
	}
	require.Equal(t, 256+16, size("a"))
	require.Equal(t, 256+16, size("Fazla mesai listesi 2026.xlsx"))
	require.Equal(t, 512+16, size(strings.Repeat("a", 250)))
	require.Equal(t, 15*256+16, size(strings.Repeat("a", 3750)), "the longest that fits in 4 KB")
	_, err := a.Seal(Note{Action: Saved, Path: strings.Repeat("a", 3900)})
	require.ErrorIs(t, err, ErrTooLong)
	_, err = a.Seal(Note{Action: "hello"})
	require.ErrorIs(t, err, ErrAction)
}

func TestClose_WipesTheKey(t *testing.T) {
	a, _ := testChannel(t, testKey, testNow)
	s, err := a.Seal(Note{Action: Closed})
	require.NoError(t, err)
	held := a.key
	a.Close()
	require.Equal(t, make([]byte, 32), held)
	require.Equal(t, bytes.Repeat([]byte{7}, 32), testKey, "the caller's own copy is the caller's")
	_, err = a.Seal(Note{Action: Closed})
	require.ErrorIs(t, err, ErrClosed)
	_, _, err = a.Open(1, s)
	require.ErrorIs(t, err, ErrClosed)
	require.ErrorIs(t, a.Joined(testNow), ErrClosed)
}

// A channel that stays open for days does not remember every connection there
// ever was, and forgetting one lets none of its notes back in.
func TestOpen_ForgetsSilentSenders(t *testing.T) {
	b, later := testChannel(t, testKey, testNow)
	a, laterA := testChannel(t, testKey, testNow)
	var first Sealed
	for i := range 50 {
		require.NoError(t, a.Joined(b.serverNow()))
		s, err := a.Seal(Note{Action: Closed})
		require.NoError(t, err)
		if i == 0 {
			first = s
		}
		_, _, err = b.Open(int64(i), s)
		require.NoError(t, err)
		later(time.Minute)
		laterA(time.Minute)
	}
	require.LessOrEqual(t, len(b.seen), 6)
	_, _, err := b.Open(0, first)
	require.ErrorIs(t, err, ErrStale)
}
