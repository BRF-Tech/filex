package holdoff

import "testing"

// Whatever this computer can do, holding a shutdown off and letting go of it
// neither hangs nor stops anybody.
func TestHold(t *testing.T) {
	h := New(func() {})
	for _, why := range []string{"two files are being uploaded", "one file is being uploaded", ""} {
		if err := h.Set(why); err != nil {
			t.Logf("not here: %v", err)
		}
	}
	h.Close()
	h.Close()
	if err := h.Set("after the end"); err != nil {
		t.Error(err)
	}
	h = New(nil) // a second one, after the first
	h.Close()
}
