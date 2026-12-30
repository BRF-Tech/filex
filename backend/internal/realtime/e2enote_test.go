package realtime

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func e2eTestNote(ctr uint64) E2ENote {
	return E2ENote{
		Key: base64.RawURLEncoding.EncodeToString(make([]byte, 8)),
		SN:  base64.RawURLEncoding.EncodeToString(make([]byte, 16)),
		Ctr: ctr,
		CT:  base64.RawURLEncoding.EncodeToString(make([]byte, 272)),
	}
}

// e2eHub is a hub whose clock the test moves.
func e2eHub() (*Hub, func(time.Duration)) {
	h := NewHub()
	now := time.UnixMilli(1_800_000_000_000)
	h.now = func() time.Time { return now }
	return h, func(d time.Duration) { now = now.Add(d) }
}

func e2eFrames(t *testing.T, c *Client) []map[string]any {
	t.Helper()
	var out []map[string]any
	for {
		select {
		case raw := <-c.Send:
			var m map[string]any
			require.NoError(t, json.Unmarshal(raw, &m))
			out = append(out, m)
		default:
			return out
		}
	}
}

func TestE2ENote_ReachesTheOtherMembersStampedByTheServer(t *testing.T) {
	h, _ := e2eHub()
	ayse, mehmet, outsider := NewClient(1, "Ayse", 8), NewClient(2, "Mehmet", 8), NewClient(3, "Can", 8)
	mehmet.PresenceKey = "work-7"
	require.Empty(t, h.JoinE2E(ayse, 5, "projects/Muhasebe", "docs://projects/Muhasebe"))
	require.Empty(t, h.JoinE2E(mehmet, 5, "/projects/Muhasebe/", "docs://Muhasebe")) // a confined spelling
	require.Empty(t, h.JoinE2E(outsider, 5, "projects/Other", "docs://projects/Other"))

	joined := e2eFrames(t, mehmet)
	require.Len(t, joined, 1)
	require.Equal(t, "e2e.joined", joined[0]["type"])
	require.Equal(t, "docs://Muhasebe", joined[0]["path"])
	require.EqualValues(t, mehmet.ID, joined[0]["conn"])
	require.EqualValues(t, 1_800_000_000_000, joined[0]["now"])
	members := joined[0]["members"].([]any)
	require.Len(t, members, 1)
	require.EqualValues(t, ayse.ID, members[0].(map[string]any)["conn"])
	e2eFrames(t, ayse)
	e2eFrames(t, outsider)

	require.Empty(t, h.NoteE2E(mehmet, "docs://Muhasebe", e2eTestNote(1)))
	got := e2eFrames(t, ayse)
	require.Len(t, got, 1)
	require.Equal(t, "e2e.note", got[0]["type"])
	require.Equal(t, "docs://projects/Muhasebe", got[0]["path"], "each member's own spelling")
	require.Equal(t, map[string]any{"conn": float64(mehmet.ID), "user": float64(2), "uid": "2/work-7", "name": "Mehmet"}, got[0]["from"])
	require.Equal(t, e2eTestNote(1).CT, got[0]["ct"])
	require.EqualValues(t, 1, got[0]["ctr"])
	require.Empty(t, e2eFrames(t, mehmet), "a sender does not hear itself")
	require.Empty(t, e2eFrames(t, outsider))
}

func TestE2ENote_OnlyAMemberSends(t *testing.T) {
	h, _ := e2eHub()
	member, stranger := NewClient(1, "A", 8), NewClient(2, "B", 8)
	h.JoinE2E(member, 5, "x", "docs://x")
	e2eFrames(t, member)
	h.Subscribe(stranger, 5, "x", "docs://x") // in the folder's room, which is not the channel
	require.Equal(t, E2ENotMember, h.NoteE2E(stranger, "docs://x", e2eTestNote(1)))
	require.Empty(t, e2eFrames(t, member))

	h.JoinE2E(stranger, 5, "x", "docs://x")
	require.Empty(t, h.NoteE2E(stranger, "docs://x", e2eTestNote(1)))
	h.LeaveE2E(stranger, "docs://x")
	require.Equal(t, E2ENotMember, h.NoteE2E(stranger, "docs://x", e2eTestNote(2)))
}

func TestE2ENote_LeavingDroppingAndDisconnectingEndIt(t *testing.T) {
	h, _ := e2eHub()
	sender, reader := NewClient(1, "A", 8), NewClient(2, "B", 8)
	join := func() {
		h.JoinE2E(sender, 5, "x", "docs://x")
		h.JoinE2E(reader, 5, "x", "docs://x")
		e2eFrames(t, reader)
	}
	join()
	h.DropE2E(reader, h.E2EMemberships(reader)[0], "forbidden")
	require.Empty(t, h.NoteE2E(sender, "docs://x", e2eTestNote(1)))
	require.Equal(t, []map[string]any{{"type": "e2e.left", "path": "docs://x", "error": "forbidden"}}, e2eFrames(t, reader))

	join()
	h.LeaveE2E(reader, "docs://x")
	require.Empty(t, h.NoteE2E(sender, "docs://x", e2eTestNote(2)))
	require.Empty(t, e2eFrames(t, reader))

	join()
	h.Unsubscribe(reader)
	require.Empty(t, h.NoteE2E(sender, "docs://x", e2eTestNote(3)))
	require.Empty(t, e2eFrames(t, reader))
	h.Unsubscribe(sender)
	require.Empty(t, h.e2e, "nothing is kept of a folder nobody is in")
}

// Changing folders on screen (rooms) does not touch the channel, and a member
// is in nobody's presence.
func TestE2ENote_IsNotARoom(t *testing.T) {
	h, _ := e2eHub()
	a, b := NewClient(1, "A", 8), NewClient(2, "B", 8)
	h.JoinE2E(a, 5, "x", "docs://x")
	h.JoinE2E(b, 5, "x", "docs://x")
	require.Empty(t, h.Presence(5, "x"))
	h.Subscribe(b, 5, "x/sub", "docs://x/sub")
	h.Subscribe(b, 5, "elsewhere", "docs://elsewhere")
	e2eFrames(t, b)
	require.Empty(t, h.NoteE2E(a, "docs://x", e2eTestNote(1)))
	require.Len(t, e2eFrames(t, b), 1)
}

func TestE2ENote_SizeAndShape(t *testing.T) {
	enc := base64.RawURLEncoding.EncodeToString
	for name, tc := range map[string]struct {
		change func(*E2ENote)
		want   string
	}{
		"4 KB":              {func(n *E2ENote) { n.CT = enc(make([]byte, 4096)) }, ""},
		"over 4 KB":         {func(n *E2ENote) { n.CT = enc(make([]byte, 4097)) }, E2ETooLarge},
		"no text":           {func(n *E2ENote) { n.CT = "" }, E2EMalformed},
		"not base64":        {func(n *E2ENote) { n.CT = "Plan.docx was saved" }, E2EMalformed},
		"a line break":      {func(n *E2ENote) { n.CT = n.CT[:4] + "\n" + n.CT[4:] }, E2EMalformed},
		"counter 0":         {func(n *E2ENote) { n.Ctr = 0 }, E2EMalformed},
		"counter over 2^53": {func(n *E2ENote) { n.Ctr = 1 << 53 }, E2EMalformed},
		"a key id of words": {func(n *E2ENote) { n.Key = "Muhasebe" }, E2EMalformed},
		"a short sn":        {func(n *E2ENote) { n.SN = enc(make([]byte, 15)) }, E2EMalformed},
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := e2eHub()
			a, b := NewClient(1, "A", 8), NewClient(2, "B", 8)
			h.JoinE2E(a, 5, "x", "docs://x")
			h.JoinE2E(b, 5, "x", "docs://x")
			e2eFrames(t, b)
			n := e2eTestNote(1)
			tc.change(&n)
			require.Equal(t, tc.want, h.NoteE2E(a, "docs://x", n))
			require.Equal(t, tc.want == "", len(e2eFrames(t, b)) == 1)
		})
	}
}

func TestE2ENote_TenASecondPerConnection(t *testing.T) {
	h, advance := e2eHub()
	a, b, c := NewClient(1, "A", 8), NewClient(2, "B", 64), NewClient(1, "A", 8)
	for _, cl := range []*Client{a, b, c} {
		h.JoinE2E(cl, 5, "x", "docs://x")
		h.JoinE2E(cl, 5, "y", "docs://y")
	}
	send := func(cl *Client, path string, n int) (sent int) {
		for i := range n {
			if h.NoteE2E(cl, path, e2eTestNote(uint64(i+1))) == "" {
				sent++
			}
		}
		return sent
	}
	require.Equal(t, 6, send(a, "docs://x", 6))
	require.Equal(t, 4, send(a, "docs://y", 20), "the allowance is the connection's, not a folder's")
	require.Equal(t, E2ERateLimited, h.NoteE2E(a, "docs://x", e2eTestNote(99)))
	require.Equal(t, 10, send(c, "docs://x", 11), "another connection of the same person has its own")
	advance(500 * time.Millisecond)
	require.Equal(t, 5, send(a, "docs://x", 20))
	advance(time.Hour)
	require.Equal(t, 10, send(a, "docs://x", 20), "a long silence saves nothing up")
}

// A member that does not read its socket misses notes; nobody waits for it.
func TestE2ENote_AFullQueueHoldsNobodyUp(t *testing.T) {
	h, _ := e2eHub()
	sender, stalled, reader := NewClient(1, "A", 64), NewClient(2, "B", 1), NewClient(3, "C", 64)
	for _, c := range []*Client{sender, stalled, reader} {
		h.JoinE2E(c, 5, "x", "docs://x") // fills the stalled one's queue of one
	}
	e2eFrames(t, reader)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 10 {
			h.NoteE2E(sender, "docs://x", e2eTestNote(uint64(i+1)))
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a stalled member blocked the sender")
	}
	require.Len(t, e2eFrames(t, reader), 10)
}

func TestE2EJoin_BoundsAndRespelling(t *testing.T) {
	h, _ := e2eHub()
	c := NewClient(1, "A", 256)
	for i := range E2EMaxFolders {
		require.Empty(t, h.JoinE2E(c, 5, strings.Repeat("a", i+1), "docs://"+strings.Repeat("a", i+1)))
	}
	require.Equal(t, E2ETooMany, h.JoinE2E(c, 5, "more", "docs://more"))
	require.Empty(t, h.JoinE2E(c, 5, "a", "docs://a"), "asking again for one it has is not one more")

	// The storage's name means another storage now: one spelling, one folder.
	require.Empty(t, h.JoinE2E(c, 6, "a", "docs://a"))
	for _, m := range h.E2EMemberships(c) {
		if m.Path == "docs://a" {
			require.EqualValues(t, 6, m.StorageID)
		}
	}
	require.Len(t, h.E2EMemberships(c), E2EMaxFolders)
}

// Whoever is told their access changed has their memberships asked again, also
// when the frame itself found a full queue.
func TestAccessNews_IsSignalledToTheConnectionsTold(t *testing.T) {
	h, _ := e2eHub()
	h.accessDelay = time.Millisecond
	named, other := NewClient(1, "A", 1), NewClient(2, "B", 1)
	named.Send <- []byte("{}")
	h.Connect(named)
	h.Connect(other)
	h.AccessChanged(1)
	select {
	case <-named.AccessNews():
	case <-time.After(5 * time.Second):
		t.Fatal("not signalled")
	}
	select {
	case <-other.AccessNews():
		t.Fatal("somebody else's change")
	default:
	}
}
