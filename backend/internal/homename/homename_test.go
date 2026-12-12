package homename

import "testing"

const uid = "1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"

func TestLocal(t *testing.T) {
	for _, c := range []struct{ label, goos, want string }{
		{"Ali Veli", "linux", "Ali Veli"},
		{"  Ayşe  ", "windows", "Ayşe"},
		{"ali@example.com", "windows", "ali@example.com"},
		{"a/b\\c", "linux", "a_b_c"},
		{"tab\there", "linux", "tab_here"},
		{"Who? Me: yes", "windows", "Who_ Me_ yes"},
		{"CON", "windows", "_CON"},
		{"trailing.", "windows", "trailing_"},
		{"..", "linux", ""},
		{"   ", "linux", ""},
		{"", "darwin", ""},
	} {
		if got := Local(c.label, c.goos); got != c.want {
			t.Errorf("Local(%q, %s) = %q, want %q", c.label, c.goos, got, c.want)
		}
	}
}

func TestMarked(t *testing.T) {
	if got := Marked("Ali", uid, "windows"); got != "Ali (1a2b3c4d)" {
		t.Fatalf("Marked = %q", got)
	}
	if got := Marked("", uid, "linux"); got != "" {
		t.Fatalf("Marked of no name = %q", got)
	}
	long := ""
	for i := 0; i < 300; i++ {
		long += "x"
	}
	got := Marked(long, uid, "linux")
	if len(got) > 255 || got[len(got)-len(" (1a2b3c4d)"):] != " (1a2b3c4d)" {
		t.Fatalf("a long name keeps its mark and fits: %d bytes, %q", len(got), got[len(got)-12:])
	}
}

func TestIsUID(t *testing.T) {
	for name, want := range map[string]bool{
		uid:                                    true,
		"1A2B3C4D-5E6F-4A7B-8C9D-0E1F2A3B4C5D": true,
		"1a2b3c4d5e6f4a7b8c9d0e1f2a3b4c5d":     false,
		"1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5g": false,
		"Ali":                                  false,
		"":                                     false,
	} {
		if IsUID(name) != want {
			t.Errorf("IsUID(%q) = %v", name, !want)
		}
	}
}

func TestNewAndLabel(t *testing.T) {
	n := New("docs://users/"+uid+"/", "Alice", map[string]string{
		"docs://users/other": "  Ayşe ",
		"docs://users/none":  " ",
		"not a wire path":    "x",
	})
	if got := n.Label("docs://users/" + uid); got != "Alice" {
		t.Fatalf("own folder: %q", got)
	}
	if got := n.Label("docs:///users/other/"); got != "Ayşe" {
		t.Fatalf("another's folder: %q", got)
	}
	if n.Label("docs://users/none") != "" || len(n) != 2 {
		t.Fatalf("an empty label is left out: %v", n)
	}
	if New("docs://users/"+uid, "", nil).Label("docs://users/"+uid) != "" {
		t.Fatal("an own folder with no label is not named")
	}
	var none Names
	if none.Label("docs://users/"+uid) != "" {
		t.Fatal("no names name nothing")
	}
}
