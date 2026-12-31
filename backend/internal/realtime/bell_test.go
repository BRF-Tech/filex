package realtime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// quietBell asserts nothing reached c within a moment longer than the
// gathering delay.
func quietBell(t *testing.T, h *Hub, c *Client) {
	t.Helper()
	time.Sleep(h.bellDelay + 60*time.Millisecond)
	assert.Empty(t, c.Send, "%s heard a frame meant for somebody else", c.Name)
}

// A notification to one person reaches every socket of THAT person, in a room
// or not, and nobody else, and the frame says nothing but that there is one.
func TestHub_BellChangedReachesOnlyTheAddressee(t *testing.T) {
	h := NewHub()
	h.bellDelay = 10 * time.Millisecond
	ayseTab := NewClient(1, "Ayşe", 4)
	ayseDesktop := NewClient(1, "Ayşe", 4)
	cem := NewClient(2, "Cem", 4)
	for _, c := range []*Client{ayseTab, ayseDesktop, cem} {
		h.Connect(c)
	}
	h.Subscribe(ayseTab, 1, "reports", "main://reports")
	drainAll(ayseTab)

	h.BellChanged(1)

	for _, c := range []*Client{ayseTab, ayseDesktop} {
		assert.Equal(t, map[string]any{"type": "bell.changed"}, waitFrame(t, c), "nothing but the type")
	}
	quietBell(t, h, cem)
}

// A burst is one frame per socket. In a burst that also tells everybody, the
// person named hears the plain frame (theirs is asked at once), the others the
// "all" one.
func TestHub_BellChangedBurstIsOneFrame(t *testing.T) {
	h := NewHub()
	h.bellDelay = 40 * time.Millisecond
	a := NewClient(1, "Ayşe", 8)
	b := NewClient(2, "Cem", 8)
	h.Connect(a)
	h.Connect(b)

	timer := func() *time.Timer {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.bell.timer
	}
	h.BellChanged(1)
	first := timer()
	h.BellChanged(1)
	h.BellChangedEverywhere()
	h.BellChanged(1)
	// A timer left over from this burst would cut the next one short.
	assert.Same(t, first, timer(), "one timer a burst")

	assert.Equal(t, map[string]any{"type": "bell.changed"}, waitFrame(t, a))
	assert.Equal(t, map[string]any{"type": "bell.changed", "scope": "all"}, waitFrame(t, b))
	quietBell(t, h, a)
	quietBell(t, h, b)

	// The next one after the burst is a burst of its own.
	h.BellChanged(2)
	assert.Equal(t, map[string]any{"type": "bell.changed"}, waitFrame(t, b))
	quietBell(t, h, a)
}

// Nobody named, nobody told; a socket that is not reading misses the frame
// rather than holding the others up; a closed one hears nothing.
func TestHub_BellChangedNeverBlocksAndNeedsAName(t *testing.T) {
	h := NewHub()
	h.bellDelay = 5 * time.Millisecond
	anon := NewClient(0, "anon", 4)
	stalled := NewClient(1, "Ayşe", 1)
	stalled.Send <- []byte(`{"type":"pong"}`)
	reader := NewClient(1, "Ayşe", 4)
	gone := NewClient(1, "Ayşe", 4)
	for _, c := range []*Client{anon, stalled, reader, gone} {
		h.Connect(c)
	}
	h.Unsubscribe(gone)

	h.BellChanged()
	h.BellChanged(0)
	h.mu.Lock()
	armed := h.bell.timer != nil
	h.mu.Unlock()
	assert.False(t, armed)

	done := make(chan struct{})
	go func() {
		h.BellChanged(1)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("BellChanged blocked")
	}
	assert.Equal(t, "bell.changed", waitFrame(t, reader)["type"])
	assert.Len(t, stalled.Send, 1, "the stalled reader still holds only what it had")
	assert.Empty(t, gone.Send)
	quietBell(t, h, anon)
}
