package realtime

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func drainFrames(t *testing.T, c *Client) []map[string]any {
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

func judgeAll(h *Hub, c *Client, reason string) {
	for _, m := range h.Members(false) {
		if m.Client != c {
			continue
		}
		var vs []Verdict
		for _, ms := range m.Memberships {
			vs = append(vs, Verdict{Membership: ms, Reason: reason})
		}
		h.Judge(c, vs)
	}
}

func TestJudge_SilencesARoomAndItsWatchesAndGivesThemBack(t *testing.T) {
	h := NewHub()
	h.coalesceMin, h.coalesceMax = time.Millisecond, time.Millisecond
	c, other := NewClient(1, "A", 64), NewClient(2, "B", 64)
	h.Connect(c)
	h.Connect(other)
	h.Subscribe(other, 5, "x", "docs://x")
	h.Subscribe(c, 5, "x", "docs://x")
	h.Watch(c, []WatchRoot{{5, "x", "docs://x"}, {5, "y", "docs://y"}})
	drainFrames(t, c)
	drainFrames(t, other)

	judgeAll(h, c, "forbidden")
	require.ElementsMatch(t, []map[string]any{
		{"type": "error", "path": "docs://x", "error": "forbidden"},
		{"type": "watching", "roots": []any{}, "errors": []any{
			map[string]any{"path": "docs://x", "error": "forbidden"},
			map[string]any{"path": "docs://y", "error": "forbidden"},
		}},
	}, drainFrames(t, c))
	require.Equal(t, []map[string]any{{"type": "presence", "path": "docs://x", "users": []any{}}}, drainFrames(t, other))
	require.Empty(t, h.WatchedRoots(5), "a lazy storage keeps no subtree current for somebody who may not read it")

	judgeAll(h, c, "forbidden")
	judgeAll(h, c, "not_found")
	require.Empty(t, drainFrames(t, c), "told once")
	h.EmitChange(5, "x", ChangeEvent{Action: "upload", Name: "secret.txt"})
	h.EmitChange(5, "y/z", ChangeEvent{Action: "upload", Name: "secret.txt"})
	h.SetFocus(c, "secret.txt")
	time.Sleep(20 * time.Millisecond)
	require.Empty(t, drainFrames(t, c))
	require.Len(t, h.Presence(5, "x"), 1)

	judgeAll(h, c, "")
	require.Eventually(t, func() bool { return len(c.Send) >= 5 }, 5*time.Second, time.Millisecond)
	trees := 0
	for _, m := range drainFrames(t, c) {
		require.NotContains(t, m, "name", "what was missed is not told, only that something may have been")
		if m["type"] == "tree_change" {
			require.Equal(t, true, m["overflow"])
			trees++
		}
	}
	require.Equal(t, 2, trees)
	require.Len(t, h.Presence(5, "x"), 2)
	h.EmitChange(5, "x", ChangeEvent{Action: "upload", Name: "b.txt"})
	require.Eventually(t, func() bool { return len(c.Send) >= 2 }, 5*time.Second, time.Millisecond)
}

// A burst that was waiting to go out when the folder was taken away does not.
func TestJudge_DropsWhatWasWaiting(t *testing.T) {
	h := NewHub()
	h.coalesceMin, h.coalesceMax = 50*time.Millisecond, 50*time.Millisecond
	c := NewClient(1, "A", 64)
	h.Connect(c)
	h.Subscribe(c, 5, "x", "docs://x")
	h.Watch(c, []WatchRoot{{5, "x", "docs://x"}})
	for range 3 {
		h.EmitChange(5, "x", ChangeEvent{Action: "upload", Name: "a.txt"})
	}
	judgeAll(h, c, "forbidden")
	drainFrames(t, c)
	time.Sleep(150 * time.Millisecond)
	require.Empty(t, drainFrames(t, c))
}

// A verdict about a folder the client has left meanwhile is about nothing.
func TestJudge_PassesOverWhatWasLeft(t *testing.T) {
	h := NewHub()
	c := NewClient(1, "A", 64)
	h.Connect(c)
	h.Subscribe(c, 5, "x", "docs://x")
	h.Watch(c, []WatchRoot{{5, "x", "docs://x"}})
	old := h.Members(false)[0].Memberships
	h.Subscribe(c, 5, "y", "docs://y")
	h.Watch(c, []WatchRoot{{5, "x", "docs://x"}})
	drainFrames(t, c)
	h.Judge(c, []Verdict{{old[0], "forbidden"}, {old[1], "forbidden"}})
	require.Empty(t, drainFrames(t, c))

	// Silenced, then walked to another folder: that one is heard.
	judgeAll(h, c, "forbidden")
	h.Subscribe(c, 5, "z", "docs://z")
	drainFrames(t, c)
	h.EmitChange(5, "z", ChangeEvent{Action: "upload", Name: "a.txt"})
	require.Len(t, drainFrames(t, c), 1)

	// Asked for again and let in: in the room, once.
	judgeAll(h, c, "forbidden")
	h.Subscribe(c, 5, "z", "docs://z")
	require.Len(t, h.Presence(5, "z"), 1)

	h.Unsubscribe(c)
	judged := h.Members(false)
	require.Empty(t, judged)
	require.Zero(t, h.Connected())
	h.Judge(c, []Verdict{{Membership{Path: "docs://z", StorageID: 5, Dir: "z", Refused: "forbidden"}, ""}})
	require.Empty(t, h.Presence(5, "z"), "a closed socket is not put back into a room")
}

// Only those who were sent the announcement are asked about ahead of the round.
func TestMembers_ToldAreAskedOnce(t *testing.T) {
	h := NewHub()
	h.accessDelay = time.Millisecond
	a, b := NewClient(1, "A", 1), NewClient(2, "B", 8)
	for _, c := range []*Client{a, b} {
		h.Connect(c)
		h.Subscribe(c, 5, "x", "docs://x") // fills a's queue of one
	}
	h.AccessChanged(1)
	select {
	case <-h.AccessNews():
	case <-time.After(5 * time.Second):
		t.Fatal("not signalled")
	}
	told := h.Members(true)
	require.Len(t, told, 1)
	require.Same(t, a, told[0].Client, "also when its queue was full")
	require.Empty(t, h.Members(true))
	h.AccessChanged(99)
	time.Sleep(20 * time.Millisecond)
	select {
	case <-h.AccessNews():
		t.Fatal("nobody was told")
	default:
	}
}
