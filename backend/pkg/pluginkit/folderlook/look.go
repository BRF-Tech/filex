// Package folderlook is the part of filex's folder appearance (filex 0.66,
// GitHub #157) an app can use as it is: what a colour and an icon may be,
// the emblems filex draws, and the gate an uploaded SVG icon passes. The
// server judges every write with these same functions
// (internal/folderlook.Apply), so an app that checks a value here before it
// queues a job tells the person at once what filex would refuse.
//
// It depends on the standard library only.
package folderlook

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

// SVGPrefix marks an icon that is an uploaded picture: `svg:<sha256>`.
const SVGPrefix = "svg:"

var (
	colorRE = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	shaRE   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// NormalizeColor answers a colour as it is kept: `#rrggbb`, lower-case. ""
// is "no colour" and is fine; anything else - a name, `rgb()`, three digits,
// alpha - is refused (ok false). The explorer checks the value again before
// it reaches a style (packages/core lib/folderLook).
func NormalizeColor(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", true
	}
	if !colorRE.MatchString(s) {
		return "", false
	}
	return strings.ToLower(s), true
}

// IconKind is what an icon value names.
type IconKind int

const (
	IconNone IconKind = iota
	IconEmblem
	IconSVG
)

// ParseIcon reads a stored or requested icon: "" (none), an emblem's name, or
// `svg:<sha256>`. ok is false for anything else, an emblem filex does not
// have included.
func ParseIcon(s string) (IconKind, string, bool) {
	s = strings.TrimSpace(s)
	switch {
	case s == "":
		return IconNone, "", true
	case strings.HasPrefix(s, SVGPrefix):
		sha := strings.TrimPrefix(s, SVGPrefix)
		if !shaRE.MatchString(sha) {
			return IconNone, "", false
		}
		return IconSVG, sha, true
	case IsEmblem(s):
		return IconEmblem, s, true
	}
	return IconNone, "", false
}

// HashSVG is the content address of an uploaded icon.
func HashSVG(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
