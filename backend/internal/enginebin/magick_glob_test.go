package enginebin

import (
	"slices"
	"strings"
	"testing"
)

// magickGlob reads a pattern the way ImageMagick 7.1.2-35's GlobExpression
// does (its source; the "[xX]" case measured on the 0.62.1 image).
func TestMagickGlob(t *testing.T) {
	for _, c := range []struct {
		pattern, name string
		want          bool
	}{
		{"*", "", true},
		{"*", "/etc/passwd", true},
		{"", "anything", true},
		{"*/*", "a/b", true},
		{"*/*", "ab", false},
		{"*.png", "/etc/x.png", true},
		{"?:*", "C:x", true},
		{"?:*", "x", false},
		{"MSL", "MSL", true},
		{"MSL", "msl", false},
		{"{MVG,MSL}", "MSL", true},
		{"{MVG,MSL}", "MS", false},
		{"{fd,FD}:*", "FD:3", true},
		{"{fd,FD}:*", "fd", false},
		{"[fF][dD]:*", "Fd:3", true},
		{"[fF][dD]:*", "fx:3", false},
		{`*[\\]*`, `a\b`, true},
		{`*[\\]*`, "a/b", false},
		{`*[/\\]..[/\\:. ]*`, "/run/../x", true},
		{`*[/\\]..[/\\:. ]*`, `C:\run\..\x`, true},
		{`*[/\\]..[/\\:. ]*`, `C:\run\..:x`, true},
		{`*[/\\]..[/\\:. ]*`, "/srv/a..b/run/x", false},
		{`*[/\\]..[/\\:. ]*`, "/srv/..x/run/x", false},
		{`*[/\\]..`, "/run/..", true},
		{`*[/\\]..`, "/run/..x", false},
		{`..[/\\:. ]*`, "../x", true},
		{`..[/\\:. ]*`, "..x", false},
		{"..", "..", true},
		{"..", "a..b", false},
		{"[0-9¹²³]x", "5x", true},
		{"[0-9¹²³]x", "²x", true},
		{"[0-9¹²³]x", "ax", false},
		{"[cC][oO][mM][0-9¹²³]", "COM¹", true},
		{"[cC][oO][mM][0-9¹²³]", "com7", true},
		{"[cC][oO][mM][0-9¹²³]", "com10", false},
		{"[nN][uU][lL]", "Nul", true},
		{"[nN][uU][lL]", "Null", false},
		// A pattern with no "*", "?" or "{" that ends in what could be a
		// frame number or a size matches nothing: "[aA][uU][xX]" never
		// matched AUX. With a character no size holds, it does.
		{"[aA][uU][xX]", "AUX", false},
		{"[aA][uU][xX|]", "AUX", true},
		// "$" is a plain character, and a pattern ending in it is no frame.
		{"[cC][oO][nN][iI][nN]$", "CONIN$", true},
		{"[cC][oO][nN][iI][nN]$", "conin$", true},
		{"[cC][oO][nN][iI][nN]$", "CONIN", false},
		{"[cC][oO][nN][oO][uU][tT]$[.: ]*", "conout$.png", true},
		{"[cC][oO][nN][oO][uU][tT]$[.: ]*", "CONOUT$x", false},
		{"[aA][uU][xX|]", "aux", true},
		{"x[0]", "x0", false},
		{"x[1-3]", "x2", false},
		{`*[/\\][aA][uU][xX]`, "/run/AUX", false},
		{`*[/\\][aA][uU][xX|]`, "/run/AUX", true},
		{`*[/\\][aA][uU][xX|]`, `C:\run\aux`, true},
		{"*[aA][uU][xX]*", "AUX", true},
		// A backslash: a backslash in 7.1.2, the character in 7.1.1.
		{`a\b`, `a\`, true},
		{`a\b`, "ab", true},
		{`a\b`, "ax", false},
		{"[]", "]", false},
		{"[abc", "a", false},
		{"{a,b", "a", false},
	} {
		if got := magickGlob(c.pattern, c.name); got != c.want {
			t.Errorf("magickGlob(%q, %q) = %v, want %v", c.pattern, c.name, got, c.want)
		}
	}
}

func TestMagickGlobSamples(t *testing.T) {
	for _, c := range []struct {
		pattern string
		want    []string
	}{
		{"MSL", []string{"MSL"}},
		{"{MVG,MSL}", []string{"MVG", "MSL"}},
		{"{GIF,JPEG,PNG,WEBP}", []string{"GIF", "JPEG", "PNG", "WEBP"}},
		{"*", []string{"/"}},
		{"/etc/*", []string{"/etc//"}},
		{"[fF][dD]:*", []string{"fd:/", "fD:/", "Fd:/", "FD:/"}},
		{"[0-9]x", []string{"0x", "9x"}},
		{"[0-9¹²³].*", []string{"0./", "9./", "¹./", "²./", "³./"}},
		{`*[\\]*`, []string{`/\/`}},
		{`a\b`, []string{`a\`, "ab"}},
		{"[abc", []string{"[abc"}},
	} {
		got, complete := magickGlobSamples(c.pattern)
		if !complete || !slices.Equal(got, c.want) {
			t.Errorf("magickGlobSamples(%q) = %q (complete %v), want %q", c.pattern, got, complete, c.want)
		}
		for _, s := range got {
			if !magickGlob(c.pattern, s) && !strings.Contains(c.pattern, "[abc") {
				t.Errorf("magickGlobSamples(%q) answered %q, which the pattern does not match", c.pattern, s)
			}
		}
	}
	if _, complete := magickGlobSamples(strings.Repeat("[abcdefgh]", 6)); complete {
		t.Error("a pattern of 8^6 names was taken as judged in full")
	}
	// filex's own rules all fit.
	for _, r := range policyRules(t) {
		if _, complete := magickGlobSamples(r.Pattern); !complete {
			t.Errorf("filex's rule %q has too many samples to judge", r.Pattern)
		}
	}
}
