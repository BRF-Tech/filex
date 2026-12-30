package smbserve

import (
	"testing"

	"github.com/brf-tech/filex/backend/internal/localname"
)

// Windows takes i and I for one letter, and ı and İ for none but themselves.
func TestNamesAreFoldedAsWindowsDoes(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"Report.TXT", "rEPORT.txt", true},
		{"ÇĞÖŞÜ ß.txt", "çğöşü ß.TXT", true},
		{"ДОКУМЕНТ", "документ", true},
		{"İş", "iş", false},
		{"Isı", "ısı", false},
		{"ışık", "IŞIK", false},
		{"\u212a", "k", false}, // The Kelvin sign
	} {
		if got := localname.Lower(c.a) == localname.Lower(c.b); got != c.same {
			t.Errorf("%q and %q: the same is %v", c.a, c.b, got)
		}
		if got := matchPattern(c.a, c.b); got != c.same {
			t.Errorf("%q asked for with %q: found is %v", c.b, c.a, got)
		}
	}
}

// "iş.txt" was found as "İŞ.txt": it was read, saved over, replaced by a rename
// and deleted in the place of a file that is not there.
func TestAnotherTurkishLetterIsAnotherFile(t *testing.T) {
	h := newHarness(t)
	h.share.put("İŞ.txt", "theirs")
	h.share.put("new.txt", "mine")
	m := h.mount(t)
	if b, err := m.ReadFile("iŞ.txt"); err == nil {
		t.Errorf("read %q", b)
	}
	if err := m.Remove("iŞ.txt"); err == nil {
		t.Error("deleted")
	}
	if err := m.Rename("new.txt", "iş.txt"); err != nil {
		t.Error(err)
	}
	if err := m.WriteFile("iş.txt", []byte("mine again"), 0o600); err != nil {
		t.Error(err)
	}
	for name, want := range map[string]string{"İŞ.txt": "theirs", "iş.txt": "mine again"} {
		if got, _ := h.share.get(name); got != want {
			t.Errorf("%s holds %q, not %q", name, got, want)
		}
	}
	if b, err := m.ReadFile("İş.TXT"); err != nil || string(b) != "theirs" {
		t.Errorf("in another case: %q, %v", b, err)
	}
}
