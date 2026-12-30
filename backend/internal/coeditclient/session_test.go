package coeditclient

import (
	"bytes"
	"context"
	"encoding/json"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/textot"
)

func within(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func join(t *testing.T, f *fake, folderKey []byte) *Session {
	t.Helper()
	s, err := Join(within(t), Options{Client: f.client(), Path: fakePath, FolderKey: folderKey, retry: time.Millisecond})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Leave(within(t)) })
	return s
}

func put(t *testing.T, s *Session, at, del int, ins string) {
	t.Helper()
	op, err := textot.Change(textot.Len(s.Text()), at, del, ins)
	require.NoError(t, err)
	require.NoError(t, s.AppendText(op))
}

// until takes what arrives until the caller's text is want.
func until(t *testing.T, s *Session, want string) {
	t.Helper()
	assert.Eventually(t, func() bool { s.Entries(); return s.Text() == want }, 10*time.Second, time.Millisecond)
	require.Equal(t, want, s.Text())
}

func ended(t *testing.T, s *Session) error {
	t.Helper()
	select {
	case <-s.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the session goes on")
	}
	return s.Err()
}

// recorded is a session's log as one side sealed it (web/tests/lib/
// coeditTextLog.test.ts).
type recorded struct {
	FolderKey []byte      `json:"folder_key"`
	SID       string      `json:"sid"`
	Doc       string      `json:"doc"`
	SealedKey string      `json:"sealed_key"`
	Base      []byte      `json:"base"`
	BaseText  string      `json:"base_text"`
	Entries   []wireEntry `json:"entries"`
	Text      string      `json:"text"`
}

func browserLog(t *testing.T) (*fake, recorded) {
	t.Helper()
	raw, err := os.ReadFile("testdata/browser-log.json")
	require.NoError(t, err)
	var v recorded
	require.NoError(t, json.Unmarshal(raw, &v))
	f := newFake(t, "")
	f.folder, f.sid, f.doc, f.sealed, f.base, f.entries = true, v.SID, v.Doc, v.SealedKey, v.Base, v.Entries
	return f, v
}

func TestJoin_ReadsWhatTheBrowserWrote(t *testing.T) {
	f, v := browserLog(t)
	s := join(t, f, v.FolderKey)
	require.Equal(t, v.Text, s.Text())
	// And goes on from there: the next entry names the browser's last.
	put(t, s, 0, 0, "go ")
	saved, err := s.Save(within(t))
	require.NoError(t, err)
	require.EqualValues(t, len(v.Entries)+2, saved.Through)
	require.NotContains(t, string(f.file), "go ", "an encrypted folder's file is never written in the clear")
	plain, err := e2edecrypt.DecryptContent(v.FolderKey, f.file)
	require.NoError(t, err)
	require.Equal(t, "go "+v.Text, string(plain))
}

// The log is refused at the first entry that is not what a member sealed, and
// the member neither writes nor saves after it.
func TestJoin_StopsAtALogNobodyWrote(t *testing.T) {
	const at = 4 // the second text entry
	flip := func(b []byte, i int) []byte { b = bytes.Clone(b); b[i] ^= 1; return b }
	for name, c := range map[string]struct {
		bend    func(log []wireEntry) []wireEntry
		seq     uint64
		problem Problem
	}{
		"altered":  {func(l []wireEntry) []wireEntry { l[at-1].CT = flip(l[at-1].CT, 20); return l }, at, Forged},
		"left out": {func(l []wireEntry) []wireEntry { return append(l[:at-1:at-1], l[at:]...) }, at + 1, Gap},
		"repeated": {func(l []wireEntry) []wireEntry { return append(l[:at:at], l[at-1:]...) }, at, Gap},
		"other place": {func(l []wireEntry) []wireEntry {
			l[at-1].Seq, l[at].Seq = at+1, at
			l[at-1], l[at] = l[at], l[at-1]
			return l
		}, at, Forged},
		"left out, the rest moved up": {func(l []wireEntry) []wireEntry {
			l = append(l[:at-1:at-1], l[at:]...)
			for i := range l {
				l[i].Seq = uint64(i + 1)
			}
			return l
		}, at, Forged},
		"passed off as another's": {func(l []wireEntry) []wireEntry { l[at-1].Client = "c1"; return l }, at, Forged},
		"another counter":         {func(l []wireEntry) []wireEntry { l[at-1].Ctr = 9; return l }, at, Forged},
		"another kind":            {func(l []wireEntry) []wireEntry { l[at-1].Kind = "changes"; return l }, at, UnknownKind},
		"emptied":                 {func(l []wireEntry) []wireEntry { l[at-1].CT = nil; return l }, at, Forged},
		"hidden as the relay's":   {func(l []wireEntry) []wireEntry { l[at-1].Kind, l[at-1].CT = kindSaved, nil; return l }, at + 1, Chain},
	} {
		t.Run(name, func(t *testing.T) {
			f, v := browserLog(t)
			log := c.bend(append([]wireEntry(nil), v.Entries...))
			f.bend = func(e wireEntry) []wireEntry {
				if e.Seq == 1 {
					return log
				}
				return nil
			}
			_, err := Join(within(t), Options{Client: f.client(), Path: fakePath, FolderKey: v.FolderKey, retry: time.Millisecond})
			require.Equal(t, &LogError{Seq: c.seq, Problem: c.problem}, err)
			require.Zero(t, f.appends)
			require.Zero(t, f.saves)
		})
	}
}

// What only somebody with the key could put in the log.
func TestReader_RefusesAMembersOwnTricks(t *testing.T) {
	keys, err := deriveKeys(bytes.Repeat([]byte{1}, 32), "s")
	require.NoError(t, err)
	seal := func(seq, ctr uint64, prev string, body any) wireEntry {
		h := header{sid: "s", seq: seq, client: "c1", ctr: ctr, kind: kindText}
		ct, err := sealEntry(keys.log, h, prev, body)
		require.NoError(t, err)
		return wireEntry{Seq: seq, Kind: kindText, Client: "c1", Ctr: ctr, CT: ct}
	}
	first := seal(1, 5, "", textot.Op{{Insert: "a"}})
	read := func(second wireEntry) error {
		r := newLogReader(keys.log, "s")
		_, err := r.read(first)
		require.NoError(t, err)
		_, err = r.read(second)
		if err != nil {
			_, again := r.read(seal(2, 6, digest(first.CT), textot.Op{{Keep: 1}}))
			require.Equal(t, err, again, "nothing is read after a refusal")
		}
		return err
	}
	require.NoError(t, read(seal(2, 6, digest(first.CT), textot.Op{{Keep: 1}})))
	require.Equal(t, &LogError{2, Replay}, read(seal(2, 5, digest(first.CT), textot.Op{{Keep: 1}})))
	require.Equal(t, &LogError{2, Chain}, read(seal(2, 6, "", textot.Op{{Keep: 1}})))
}

func TestSession_AChangeThatDoesNotFitEndsIt(t *testing.T) {
	f := newFake(t, "abc")
	s := join(t, f, nil)
	keys, err := deriveKeys(f.key, f.sid)
	require.NoError(t, err)
	f.mu.Lock()
	seq := uint64(len(f.entries) + 1)
	ct, err := sealEntry(keys.log, header{f.sid, seq, "c7", 1, kindText}, "", textot.Op{{Keep: 9}})
	require.NoError(t, err)
	f.add(wireEntry{Kind: kindText, Client: "c7", Ctr: 1, CT: ct})
	f.mu.Unlock()
	require.Equal(t, &LogError{seq, Unfit}, ended(t, s))
	require.Error(t, s.AppendText(textot.Op{{Keep: 3}, {Insert: "x"}}))
	_, err = s.Save(within(t))
	require.Error(t, err)
	require.Equal(t, "abc", s.Text(), "what was there is still there")
}

func TestSession_AnOrdinaryFolder(t *testing.T) {
	text := "\ufeffone\r\ntwo \U0001F600\r\n"
	f := newFake(t, text)
	f.notReady = 2
	a := join(t, f, nil)
	require.Equal(t, text, a.Text())
	b := join(t, f, nil)
	require.Equal(t, text, b.Text(), "the others get the base, not the file")
	put(t, a, 1, 3, "ONE")
	put(t, b, textot.Len(text), 0, "three")
	want := "\ufeffONE\r\ntwo \U0001F600\r\nthree"
	until(t, a, want)
	until(t, b, want)
	saved, err := b.Save(within(t))
	require.NoError(t, err)
	require.Equal(t, fakePath, saved.Path)
	require.Equal(t, want, string(f.file))
	require.NoError(t, a.Leave(within(t)))
	require.ErrorIs(t, a.Err(), ErrLeft)
	var kinds []string
	require.Eventually(t, func() bool {
		for _, e := range b.Entries() {
			kinds = append(kinds, e.Kind)
		}
		return strings.HasSuffix(strings.Join(kinds, " "), "saved leave")
	}, 10*time.Second, time.Millisecond, "%v", kinds)
}

func TestSession_AnEncryptedFolder(t *testing.T) {
	key, old := bytes.Repeat([]byte{3}, 32), bytes.Repeat([]byte{4}, 32)
	enc, err := e2edecrypt.EncryptContent(key, []byte("secret plan"), deterministic{})
	require.NoError(t, err)
	f := newFake(t, string(enc))
	f.folder = true
	a := join(t, f, key)
	put(t, a, 0, 0, "top ")
	b, err := Join(within(t), Options{Client: f.client(), Path: fakePath, FolderKey: old, PreviousKey: key, retry: time.Millisecond})
	require.NoError(t, err, "a folder that is changing keys")
	until(t, b, "top secret plan")
	require.NoError(t, b.Leave(within(t)))
	f.mu.Lock()
	for _, e := range f.entries {
		require.NotContains(t, string(e.CT), "top")
	}
	require.NotContains(t, string(f.base), "secret")
	f.mu.Unlock()

	_, err = Join(within(t), Options{Client: f.client(), Path: fakePath, FolderKey: old, retry: time.Millisecond})
	require.ErrorIs(t, err, ErrWrongKey)
	_, err = Join(within(t), Options{Client: f.client(), Path: fakePath, retry: time.Millisecond})
	require.ErrorIs(t, err, ErrLocked)
	require.Equal(t, bytes.Repeat([]byte{3}, 32), key, "the caller's key is the caller's")
}

type deterministic struct{}

func (deterministic) Read(p []byte) (int, error) { return len(p), nil }

// ⚠ A server that says an encrypted folder's file is an ordinary one would be
// handed its text with a key it made itself.
func TestJoin_AFolderKeyIsNeverAnsweredWithAServersKey(t *testing.T) {
	f := newFake(t, "ciphertext")
	_, err := Join(within(t), Options{Client: f.client(), Path: fakePath, FolderKey: bytes.Repeat([]byte{3}, 32), retry: time.Millisecond})
	require.ErrorIs(t, err, ErrNotEncrypted)
	require.Nil(t, f.base)
	require.Equal(t, kindLeave, f.entries[len(f.entries)-1].Kind, "and leaves, for the others to come in")
}

func TestJoin_NotAText(t *testing.T) {
	f := newFake(t, "\xfe\xff\x00a")
	_, err := Join(within(t), Options{Client: f.client(), Path: fakePath, retry: time.Millisecond})
	require.ErrorIs(t, err, ErrNotText)
	require.Nil(t, f.base)
}

func TestSession_WhoMayOnlyReadWatches(t *testing.T) {
	f := newFake(t, "abc")
	a := join(t, f, nil)
	f.viewer = true
	b := join(t, f, nil)
	require.False(t, b.Me().CanEdit)
	put(t, a, 3, 0, "d")
	until(t, b, "abcd")
	require.ErrorIs(t, b.AppendText(textot.Op{{Keep: 4}, {Insert: "x"}}), ErrReadOnly)
	_, err := b.Save(within(t))
	require.ErrorIs(t, err, ErrReadOnly)
}

// The connection goes, answers are lost and the server is busy: every change is
// in the text once.
func TestSession_NothingIsLostOrDoubled(t *testing.T) {
	f := newFake(t, "")
	f.lose = func(n int) bool { return n%3 == 0 }
	f.refuse = func(n int) (int, string) {
		if n%5 == 0 {
			return 503, "coedit_busy"
		}
		return 0, ""
	}
	s := join(t, f, nil)
	want := ""
	for i := range 30 {
		w := string(rune('a' + i%26))
		put(t, s, len(want), 0, w)
		want += w
		if i%7 == 0 {
			f.drop(nil)
		}
		time.Sleep(2 * time.Millisecond)
	}
	_, err := s.Save(within(t))
	require.NoError(t, err)
	require.Equal(t, want, string(f.file))
}

func TestSession_HowItEnds(t *testing.T) {
	f := newFake(t, "abc")
	s := join(t, f, nil)
	f.drop(map[string]any{"type": "rekey", "until_ms": 5000})
	var got []Entry
	require.Eventually(t, func() bool { got = append(got, s.Entries()...); return len(got) > 0 }, 10*time.Second, time.Millisecond)
	require.Equal(t, "rekey", got[0].Kind)
	require.EqualValues(t, 5000, got[0].Until.UnixMilli())

	s2 := join(t, f, nil)
	f.drop(map[string]any{"type": "ended", "reason": "revoked"})
	require.Equal(t, &EndedError{"revoked"}, ended(t, s2))
	leaves := len(f.entries)
	require.NoError(t, s2.Leave(within(t)))
	require.Len(t, f.entries, leaves, "who was taken out has nothing to leave")

	s3 := join(t, f, nil)
	f.refuse = func(int) (int, string) { return 409, "coedit_log_full" }
	put(t, s3, 0, 0, "x")
	require.Equal(t, "coedit_log_full", code(ended(t, s3)))
	require.Equal(t, "xabc", s3.Text())
}

func TestSave_ALaterSaveIsThereAlready(t *testing.T) {
	f := newFake(t, "abc")
	s := join(t, f, nil)
	f.saved = 100
	got, err := s.Save(within(t))
	require.NoError(t, err)
	require.True(t, got.Later)
	require.Zero(t, f.saves)
}

func TestStatusOf(t *testing.T) {
	f := newFake(t, "")
	got, err := StatusOf(within(t), f.client(), fakePath)
	require.NoError(t, err)
	require.Equal(t, Status{Active: true, App: "filex-text", Unsaved: true, SavedAt: 5, SavedBy: "Bob",
		Members: []Member{{User: "u", Name: "Alice", CanEdit: true}}}, got)
}

// Four people write in one place at once, each reading the others when it
// happens to: all come to one text, which holds every word once.
func TestSession_FourAtOnce(t *testing.T) {
	f := newFake(t, "\U0001F600\r\n")
	const people, words = 4, 40
	all := make([]*Session, people)
	for i := range all {
		all[i] = join(t, f, nil)
	}
	var wg sync.WaitGroup
	for i, s := range all {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewPCG(630, uint64(i)))
			for w := range words {
				n := textot.Len(s.Text())
				op, err := textot.Change(n, r.IntN(n+1), 0, "<"+string(rune('a'+i))+string(rune('0'+w/10))+string(rune('0'+w%10))+">")
				if err == nil {
					err = s.AppendText(op)
				}
				assert.NoError(t, err)
				if r.IntN(3) == 0 {
					s.Entries()
				}
				time.Sleep(time.Duration(r.IntN(1500)) * time.Microsecond)
			}
			_, err := s.Save(within(t))
			assert.NoError(t, err)
		}()
	}
	wg.Wait()
	_, err := all[0].Save(within(t))
	require.NoError(t, err)
	want := string(f.file)
	require.Equal(t, 3+people*words*5, textot.Len(want))
	for _, s := range all {
		until(t, s, want)
	}
}

// What Go seals, for the browser's test to open. Written again with
// FILEX_WRITE_LOG=1.
func TestGoLog(t *testing.T) {
	const name = "testdata/go-log.json"
	if os.Getenv("FILEX_WRITE_LOG") != "" {
		key := bytes.Repeat([]byte{8}, 32)
		base := "\ufeffcaf\u0065\u0301 <&>\r\n"
		enc, err := e2edecrypt.EncryptContent(key, []byte(base), deterministic{})
		require.NoError(t, err)
		f := newFake(t, string(enc))
		f.folder = true
		a, b := join(t, f, key), (*Session)(nil)
		put(t, a, 1, 0, "\U0001F469\u200d\U0001F467 ")
		_, err = a.Save(within(t))
		require.NoError(t, err)
		b = join(t, f, key)
		put(t, b, 0, 1, "")
		_, err = b.Save(within(t))
		require.NoError(t, err)
		until(t, a, b.Text())
		put(t, a, 3, 1, "\"\\\u2028")
		_, err = a.Save(within(t))
		require.NoError(t, err)
		f.mu.Lock()
		raw, err := json.MarshalIndent(recorded{key, f.sid, f.doc, f.sealed, f.base, base, f.entries, a.Text()}, "", " ")
		f.mu.Unlock()
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(name, append(raw, '\n'), 0o644))
	}
	raw, err := os.ReadFile(name)
	require.NoError(t, err)
	var v recorded
	require.NoError(t, json.Unmarshal(raw, &v))
	f := newFake(t, "")
	f.clients = 50 // nobody of the log
	f.folder, f.sid, f.doc, f.sealed, f.base, f.entries = true, v.SID, v.Doc, v.SealedKey, v.Base, v.Entries
	require.Equal(t, v.Text, join(t, f, v.FolderKey).Text())
}
