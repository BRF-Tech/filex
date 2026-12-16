package homename

import "testing"

func TestKeep(t *testing.T) {
	const home = "docs://users/01234567-aaaa-bbbb-cccc-0123456789ab"
	const twin = "docs://users/abcdef12-aaaa-bbbb-cccc-0123456789ab"
	n := New(home, "Ada/Lovelace", nil)
	free := func(string) bool { return true }
	if got := n.Keep(home, "windows", free); got != "Ada_Lovelace" {
		t.Fatal(got)
	}
	if got := n.Keep(twin, "windows", free); got != "" {
		t.Fatal(got)
	}
	n[twin] = "ada_lovelace"
	if got := n.Keep(home, "windows", free); got != "Ada_Lovelace (01234567)" {
		t.Fatal(got)
	}
	if got := n.Keep(home, "windows", func(string) bool { return false }); got != "" {
		t.Fatal(got)
	}
}

// Choose is the one rule the engine, Files On-Demand and Keep share: the
// owner's name, the name marked with the uid when it is shared or refused,
// the uid ("") when both are refused.
func TestChoose(t *testing.T) {
	const uid = "01234567-aaaa-bbbb-cccc-0123456789ab"
	all := func(string) bool { return true }
	if got := Choose("Ada", uid, "linux", false, all); got != "Ada" {
		t.Fatal(got)
	}
	if got := Choose("Ada", uid, "linux", true, all); got != "Ada (01234567)" {
		t.Fatal(got)
	}
	var asked []string
	got := Choose("Ada", uid, "linux", false, func(n string) bool {
		asked = append(asked, n)
		return n != "Ada"
	})
	if got != "Ada (01234567)" || len(asked) != 2 {
		t.Fatal(got, asked)
	}
	if got := Choose("Ada", uid, "linux", false, func(string) bool { return false }); got != "" {
		t.Fatal(got)
	}
	if got := Choose("  ", uid, "linux", false, func(n string) bool { t.Fatalf("asked about %q", n); return true }); got != "" {
		t.Fatal(got)
	}
}
