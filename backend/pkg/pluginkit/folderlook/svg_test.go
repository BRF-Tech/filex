package folderlook

import (
	"errors"
	"strings"
	"testing"
)

const okHead = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">`

func svgCode(t *testing.T, src string) string {
	t.Helper()
	err := ValidateSVG([]byte(src))
	if err == nil {
		return ""
	}
	var se *SVGError
	if !errors.As(err, &se) {
		t.Fatalf("not an *SVGError: %v", err)
	}
	return se.Code
}

// The allowlist REFUSES: every way markup can run, style or reach out is a
// file that is turned away whole, with the code that says why. Nothing is
// cleaned and kept (the maintainer's decision, 2026-12-08, task #424).
func TestValidateSVG_RefusesWhatAnIconCannotBe(t *testing.T) {
	cases := []struct {
		name, src, code string
	}{
		{"script element", okHead + `<script>alert(1)</script></svg>`, SVGElement},
		{"script in another namespace", okHead + `<h:script xmlns:h="http://www.w3.org/1999/xhtml">alert(1)</h:script></svg>`, SVGElement},
		{"onload on the root", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" onload="alert(1)"><path d="M0 0h1"/></svg>`, SVGAttribute},
		{"onclick on a shape", okHead + `<rect width="4" height="4" onclick="alert(1)"/></svg>`, SVGAttribute},
		{"foreignObject", okHead + `<foreignObject width="10" height="10"><div xmlns="http://www.w3.org/1999/xhtml">x</div></foreignObject></svg>`, SVGElement},
		{"use with href", okHead + `<use href="#a"/></svg>`, SVGElement},
		{"use with xlink:href", `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 24 24"><use xlink:href="https://evil.example/x.svg#a"/></svg>`, SVGElement},
		{"xlink:href on an allowed shape", `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 24 24"><path xlink:href="javascript:alert(1)" d="M0 0h1"/></svg>`, SVGAttribute},
		{"href on an allowed shape", okHead + `<path href="https://evil.example/" d="M0 0h1"/></svg>`, SVGAttribute},
		{"DOCTYPE", `<!DOCTYPE svg PUBLIC "-//W3C//DTD SVG 1.1//EN" "http://www.w3.org/Graphics/SVG/1.1/DTD/svg11.dtd">` + okHead + `</svg>`, SVGDoctype},
		{"ENTITY (billion laughs / XXE)", `<!DOCTYPE svg [<!ENTITY x SYSTEM "file:///etc/passwd">]>` + okHead + `<title>&x;</title></svg>`, SVGDoctype},
		{"style element", okHead + `<style>path{fill:url(https://evil.example/)}</style></svg>`, SVGElement},
		{"style attribute", okHead + `<path style="fill:red" d="M0 0h1"/></svg>`, SVGAttribute},
		{"data URI in a paint", okHead + `<path fill="url(data:image/svg+xml;base64,PHN2Zz4=)" d="M0 0h1"/></svg>`, SVGReference},
		{"url() to elsewhere", okHead + `<path fill="url(https://evil.example/p.svg#g)" d="M0 0h1"/></svg>`, SVGReference},
		{"javascript: in a value", okHead + `<path id="javascript:alert(1)" d="M0 0h1"/></svg>`, SVGReference},
		{"an escaped url( in a value", okHead + `<path fill="u\72l(x)" d="M0 0h1"/></svg>`, SVGReference},
		{"a character reference that spells url(", okHead + `<path fill="&#117;rl(https://evil.example/)" d="M0 0h1"/></svg>`, SVGReference},
		{"image", okHead + `<image href="https://evil.example/a.png" width="4" height="4"/></svg>`, SVGElement},
		{"a gradient (a paint server is a reference)", okHead + `<linearGradient id="g"/></svg>`, SVGElement},
		{"animation", okHead + `<path d="M0 0h1"><animate attributeName="d" to="M0 0h2"/></path></svg>`, SVGElement},
		{"xml-stylesheet", `<?xml-stylesheet href="https://evil.example/s.css"?>` + okHead + `</svg>`, SVGInstruction},
		{"a foreign namespace declared", `<svg xmlns="http://www.w3.org/2000/svg" xmlns:inkscape="http://www.inkscape.org/namespaces/inkscape" viewBox="0 0 24 24"></svg>`, SVGAttribute},
		{"no namespace", `<svg viewBox="0 0 24 24"><path d="M0 0h1"/></svg>`, SVGNotSVG},
		{"not an svg at all", `<html xmlns="http://www.w3.org/1999/xhtml"><body/></html>`, SVGNotSVG},
		{"no viewBox", `<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24"><path d="M0 0h1"/></svg>`, SVGNoViewBox},
		{"an empty viewBox", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 0 0"></svg>`, SVGNoViewBox},
		{"two roots", okHead + `</svg>` + okHead + `</svg>`, SVGMalformed},
		{"a duplicated attribute", okHead + `<path d="M0 0h1" d="M0 0h2"/></svg>`, SVGMalformed},
		{"unclosed", okHead + `<path d="M0 0h1">`, SVGMalformed},
		{"another encoding", `<?xml version="1.0" encoding="ISO-8859-1"?>` + okHead + `</svg>`, SVGMalformed},
		{"empty", "   ", SVGEmpty},
		{"over 16 KiB", okHead + `<title>` + strings.Repeat("a", MaxSVGBytes) + `</title></svg>`, SVGTooLarge},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := svgCode(t, c.src); got != c.code {
				t.Fatalf("code = %q, want %q", got, c.code)
			}
		})
	}
}

func TestValidateSVG_TooDeep(t *testing.T) {
	src := okHead + strings.Repeat("<g>", maxSVGDepth) + strings.Repeat("</g>", maxSVGDepth) + `</svg>`
	if got := svgCode(t, src); got != SVGTooDeep {
		t.Fatalf("code = %q, want %q", got, SVGTooDeep)
	}
}

// The icons people actually have pass: a plain export, one with the XML
// declaration, a comment and a title, and the shape the common icon sets
// (stroke icons with `class`, `aria-hidden`, the xlink declaration) ship.
func TestValidateSVG_AcceptsPlainIcons(t *testing.T) {
	for name, src := range map[string]string{
		"plain":         okHead + `<path d="M12 2l3 7h7l-6 4 2 7-6-4-6 4 2-7-6-4h7z"/></svg>`,
		"declaration":   `<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<!-- made by hand -->` + okHead + `<title>Star</title><g transform="translate(1 1)" opacity=".8"><circle cx="11" cy="11" r="4"/></g></svg>`,
		"icon set":      `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" class="icon icon-star" aria-hidden="true" focusable="false" version="1.1"><polygon points="12 2 15 9 22 9 16 13 18 20 12 16 6 20 8 13 2 9 9 9"/><line x1="1" y1="1" x2="2" y2="2"/><polyline points="1,1 2,2"/><ellipse cx="3" cy="3" rx="1" ry="2"/><rect x="1" y="1" width="2" height="2" rx=".5" fill-rule="evenodd" clip-rule="evenodd"/></svg>`,
		"comma viewBox": `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0,0,48,48"><path d="M0 0h1"/></svg>`,
	} {
		t.Run(name, func(t *testing.T) {
			if err := ValidateSVG([]byte(src)); err != nil {
				t.Fatalf("refused: %v", err)
			}
		})
	}
}

// Every emblem filex draws passes the same gate as a person's file: nothing
// is trusted more because filex wrote it.
func TestEmblems_PassTheGate(t *testing.T) {
	names := Emblems()
	if len(names) < 16 {
		t.Fatalf("emblems: %d, want at least 16", len(names))
	}
	for _, n := range names {
		b, ok := EmblemSVG(n)
		if !ok {
			t.Fatalf("%s: no picture", n)
		}
		if err := ValidateSVG(b); err != nil {
			t.Errorf("%s: %v", n, err)
		}
		if EmblemVersion(n) == "" {
			t.Errorf("%s: no version", n)
		}
	}
	if _, ok := EmblemSVG("nope"); ok {
		t.Fatal("an unknown emblem has a picture")
	}
}

func TestNormalizeColor(t *testing.T) {
	for in, want := range map[string]string{"": "", "#3B82F6": "#3b82f6", " #a1b2c3 ": "#a1b2c3"} {
		got, ok := NormalizeColor(in)
		if !ok || got != want {
			t.Errorf("%q → %q %v, want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"red", "#abc", "#abcdef80", "rgb(1,2,3)", "3b82f6", "#ggggggg", "#12345g", `#123456"`} {
		if _, ok := NormalizeColor(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestParseIcon(t *testing.T) {
	sha := strings.Repeat("ab", 32)
	cases := []struct {
		in   string
		kind IconKind
		ok   bool
	}{
		{"", IconNone, true},
		{"star", IconEmblem, true},
		{"svg:" + sha, IconSVG, true},
		{"svg:" + strings.ToUpper(sha), IconNone, false},
		{"svg:abc", IconNone, false},
		{"rocket", IconNone, false},
		{"<svg/>", IconNone, false},
	}
	for _, c := range cases {
		kind, _, ok := ParseIcon(c.in)
		if kind != c.kind || ok != c.ok {
			t.Errorf("%q → %v %v, want %v %v", c.in, kind, ok, c.kind, c.ok)
		}
	}
}
