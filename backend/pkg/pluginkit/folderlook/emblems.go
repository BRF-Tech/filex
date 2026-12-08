package folderlook

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
)

// ── The emblems filex draws ─────────────────────────────────────────────
//
// A small set an app may name instead of uploading a picture. They are served
// by the same endpoint and drawn by the same mask as an uploaded SVG (one
// drawing path: packages/core lib/folderLook), and they pass the same gate
// (ValidateSVG; emblems_test pins it), so nothing about them is trusted more
// than a person's own file. Only the alpha counts: the explorer paints the
// shape in the colour that reads on the folder.
//
// ⚠ A name is a contract: a folder keeps the name it was given. Add names;
// never rename or remove one (an unknown name is drawn as no emblem, which
// would silently take a person's choice away).

const (
	svgHead = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">`
	svgTail = `</svg>`
	ink     = `fill="#000"`
	line    = `fill="none" stroke="#000" stroke-linecap="round" stroke-linejoin="round" stroke-width=`
)

var emblems = map[string]string{
	"star":      `<polygon ` + ink + ` points="12,2.5 14.9,8.6 21.5,9.3 16.6,13.8 18,20.5 12,17.1 6,20.5 7.4,13.8 2.5,9.3 9.1,8.6"/>`,
	"heart":     `<path ` + ink + ` d="M12 20.5C5.5 16 2.5 12.6 2.5 9 2.5 6.2 4.6 4 7.3 4c1.9 0 3.6 1.1 4.7 2.8C13.1 5.1 14.8 4 16.7 4c2.7 0 4.8 2.2 4.8 5 0 3.6-3 7-9.5 11.5z"/>`,
	"check":     `<polyline ` + line + `"3" points="4.5,12.5 9.5,17.5 19.5,6.5"/>`,
	"flag":      `<path ` + line + `"2" d="M5 3v18"/><path ` + ink + ` d="M5 4h13l-3 4.5 3 4.5H5z"/>`,
	"bookmark":  `<path ` + ink + ` d="M6 3h12v18l-6-4.5L6 21z"/>`,
	"bolt":      `<polygon ` + ink + ` points="13.5,2 4,13.5 11,13.5 10,22 20,9.5 13,9.5"/>`,
	"cloud":     `<path ` + ink + ` d="M7 19h10.5a4.5 4.5 0 0 0 .7-8.95A6 6 0 0 0 6.6 9.1 5 5 0 0 0 7 19z"/>`,
	"home":      `<path ` + ink + ` d="M3 11.5 12 4l9 7.5V20a1 1 0 0 1-1 1h-5v-6H9v6H4a1 1 0 0 1-1-1z"/>`,
	"briefcase": `<rect ` + ink + ` x="3" y="7" width="18" height="13" rx="2"/><path ` + line + `"2" d="M9 7V5a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2"/>`,
	"person":    `<circle ` + ink + ` cx="12" cy="8" r="4"/><path ` + ink + ` d="M4 21a8 8 0 0 1 16 0z"/>`,
	"people":    `<circle ` + ink + ` cx="9" cy="8" r="3.5"/><circle ` + ink + ` cx="17" cy="9" r="2.8"/><path ` + ink + ` d="M2 20a7 7 0 0 1 14 0z"/><path ` + ink + ` d="M17 20a7.5 7.5 0 0 0-2.3-5.4A5.5 5.5 0 0 1 22 20z"/>`,
	"calendar":  `<rect ` + line + `"2" x="3.5" y="5" width="17" height="15.5" rx="2"/><path ` + line + `"2" d="M3.5 10h17M8 3v4M16 3v4"/>`,
	"music":     `<path ` + line + `"2" d="M9 18V5l11-2v13"/><circle ` + ink + ` cx="6" cy="18" r="3"/><circle ` + ink + ` cx="17" cy="16" r="3"/>`,
	"photo":     `<rect ` + line + `"2" x="3" y="4" width="18" height="16" rx="2"/><circle ` + ink + ` cx="9" cy="9.5" r="1.8"/><path ` + ink + ` d="M4 18l5-5 3 3 3-4 5 6z"/>`,
	"film":      `<rect ` + line + `"2" x="3" y="4" width="18" height="16" rx="2"/><path ` + line + `"2" d="M7.5 4v16M16.5 4v16M3 12h4.5M16.5 12H21"/>`,
	"code":      `<polyline ` + line + `"2.5" points="8,7 3,12 8,17"/><polyline ` + line + `"2.5" points="16,7 21,12 16,17"/>`,
}

// emblemSums are the emblems' content addresses (EmblemSVG's bytes), so
// IconURL can name a version and the endpoint can serve it for a year.
var emblemSums = func() map[string]string {
	m := make(map[string]string, len(emblems))
	for name := range emblems {
		sum := sha256.Sum256([]byte(svgHead + emblems[name] + svgTail))
		m[name] = hex.EncodeToString(sum[:])[:12]
	}
	return m
}()

// IsEmblem reports whether filex draws an emblem of that name.
func IsEmblem(name string) bool {
	_, ok := emblems[name]
	return ok
}

// Emblems lists the names, sorted.
func Emblems() []string {
	out := make([]string, 0, len(emblems))
	for name := range emblems {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// EmblemSVG is an emblem's picture.
func EmblemSVG(name string) ([]byte, bool) {
	body, ok := emblems[name]
	if !ok {
		return nil, false
	}
	return []byte(svgHead + body + svgTail), true
}

// EmblemVersion is a short content address of an emblem's picture, for a
// served address that changes when the picture does ("" for no such emblem).
func EmblemVersion(name string) string { return emblemSums[name] }
