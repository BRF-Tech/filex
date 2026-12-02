package enginebin

import "strings"

// ── ImageMagick's policy patterns, read the way ImageMagick reads them ──
//
// The check at start (checkPolicyListing) decides whether a rule another
// policy file adds after filex's widens filex's: it needs to know which names
// a pattern matches. These follow ImageMagick 7.1.2-35's GlobExpression (the
// release the full image ships), read from its source and measured on that
// image (task #387).

// magickGlob answers whether ImageMagick's pattern matches name (case
// matters, as it does for coder, delegate and path rules):
//   - "*" is any run of characters, folder separators included;
//   - "?" is any one character;
//   - "[...]" is a class, up to the first "]"; a backslash in it takes the
//     next character as it is, "a-z" is a range;
//   - "{a,b}" is either alternative followed by the rest of the pattern;
//   - a backslash outside a class matches a backslash in 7.1.2 (the
//     character it escapes is compared against the backslash) and the
//     escaped character in 7.1.1: both are taken, so that a rule another file
//     adds is never read as matching less than ImageMagick may;
//   - a pattern with no "*", "?" or "{" that ends in "[...]" whose inside
//     could be a frame number or a size ("[0]", "[1-3]", "[xX]") matches
//     nothing: ImageMagick takes that part for a frame of the pattern and
//     gives up (GetPathComponent's subimage, measured on 7.1.2-35:
//     "[aA][uU][xX]" never matched "AUX"; 7.1.1 did not ask it of a class
//     right after another one). ImageMagick asks this at the start and after
//     every "*" and alternative, and so does magickGlob.
func magickGlob(pattern, name string) bool {
	return globMatch([]rune(pattern), []rune(name), 0)
}

// globMaxDepth bounds the recursion as ImageMagick's MagickMaxRecursionDepth
// does; a pattern that needs more matches nothing.
const globMaxDepth = 600

func globMatch(p, n []rune, depth int) bool {
	if depth >= globMaxDepth {
		return false
	}
	if len(p) == 0 || (len(p) == 1 && p[0] == '*') {
		return true
	}
	if !strings.ContainsAny(string(p), "{*?") && endsInFrame(p) {
		return false
	}
	for len(p) > 0 {
		if len(n) == 0 && p[0] != '*' && p[0] != '{' {
			break
		}
		switch p[0] {
		case '*':
			for len(p) > 0 && p[0] == '*' {
				p = p[1:]
			}
			for k := 0; k <= len(n); k++ {
				if globMatch(p, n[k:], depth+1) {
					return true
				}
			}
			return false
		case '?':
			p, n = p[1:], n[1:]
		case '[':
			end := indexRune(p[1:], ']')
			if end < 0 {
				return false
			}
			if !inClass(p[1:1+end], n[0]) {
				return false
			}
			p, n = p[2+end:], n[1:]
		case '{':
			end := braceEnd(p)
			if end < 0 {
				return false
			}
			rest := p[end+1:]
			for _, alt := range strings.Split(string(p[1:end]), ",") {
				if globMatch(append([]rune(alt), rest...), n, depth+1) {
					return true
				}
			}
			return false
		case '\\':
			if len(p) < 2 {
				return false
			}
			if n[0] != '\\' && n[0] != p[1] {
				return false
			}
			p, n = p[2:], n[1:]
		default:
			if p[0] != n[0] {
				return false
			}
			p, n = p[1:], n[1:]
		}
	}
	for len(p) > 0 && p[0] == '*' {
		p = p[1:]
	}
	return len(p) == 0 && len(n) == 0
}

// inClass: c is in the class whose inside is class.
func inClass(class []rune, c rune) bool {
	for i := 0; i < len(class); i++ {
		lo := class[i]
		if lo == '\\' && i+1 < len(class) {
			i++
			lo = class[i]
		}
		if i+2 < len(class) && class[i+1] == '-' {
			hi := class[i+2]
			i += 2
			if hi == '\\' && i+1 < len(class) {
				i++
				hi = class[i]
			}
			if c >= lo && c <= hi {
				return true
			}
			continue
		}
		if c == lo {
			return true
		}
	}
	return false
}

// braceEnd is the index of the "}" that closes the "{" at p[0], a backslash
// taking the next character; -1 when there is none.
func braceEnd(p []rune) int {
	for i := 1; i < len(p); i++ {
		switch p[i] {
		case '\\':
			i++
		case '}':
			return i
		}
	}
	return -1
}

func indexRune(p []rune, r rune) int {
	for i, c := range p {
		if c == r {
			return i
		}
	}
	return -1
}

// endsInFrame: p ends in "[...]" that ImageMagick would take for a frame
// number or a size (IsSceneGeometry, IsGeometry): its inside is made only of
// what those read - digits, "x", the size flags, signs, separators - and
// holds a digit or one of the flags. Anything else inside ("[nN]", "[xX|]",
// "[0-9¹²³]") is not a size.
func endsInFrame(p []rune) bool {
	if len(p) <= 2 || p[len(p)-1] != ']' {
		return false
	}
	open := -1
	for i := len(p) - 2; i >= 0; i-- {
		if p[i] == '[' {
			open = i
			break
		}
	}
	if open < 0 {
		return false
	}
	inside := p[open+1 : len(p)-1]
	if len(inside) == 0 {
		return false
	}
	sized := false
	for _, c := range inside {
		switch {
		case c >= '0' && c <= '9', strings.ContainsRune("xX%!<>#^@:.", c):
			sized = true
		case strings.ContainsRune("+-,/eE() \t", c):
		default:
			return false
		}
	}
	return sized
}

// globSamplesMax bounds the names magickGlobSamples answers for one pattern.
const globSamplesMax = 512

// magickGlobSamples answers names pattern matches, one for each choice the
// pattern offers: "*" and "?" stand for "/" (a folder separator: filex's
// path rules refuse every name with one outside the run's folder), every
// member and both ends of a range of a class, every alternative, both
// readings of a backslash. The samples of filex's own rules are the names it
// refuses (its coders, "fd:", the device names); the samples of a rule
// another file adds are the names that rule reaches.
//
// complete is false when the pattern offers more than globSamplesMax names
// (or would take too long to walk): the caller cannot judge the rule by them.
func magickGlobSamples(pattern string) (samples []string, complete bool) {
	var out []string
	seen := map[string]bool{}
	steps := 0
	complete = true
	var walk func(p []rune, prefix string)
	walk = func(p []rune, prefix string) {
		steps++
		if len(out) >= globSamplesMax || steps > 64*globSamplesMax {
			complete = false
			return
		}
		if len(p) == 0 {
			if !seen[prefix] {
				seen[prefix] = true
				out = append(out, prefix)
			}
			return
		}
		switch p[0] {
		case '*', '?':
			walk(p[1:], prefix+"/")
			return
		case '[':
			if end := indexRune(p[1:], ']'); end >= 0 {
				for _, c := range classMembers(p[1 : 1+end]) {
					walk(p[2+end:], prefix+string(c))
				}
				return
			}
		case '{':
			if end := braceEnd(p); end >= 0 {
				for _, alt := range strings.Split(string(p[1:end]), ",") {
					walk(append([]rune(alt), p[end+1:]...), prefix)
				}
				return
			}
		case '\\':
			if len(p) > 1 {
				walk(p[2:], prefix+`\`)
				walk(p[2:], prefix+string(p[1]))
				return
			}
		}
		walk(p[1:], prefix+string(p[0]))
	}
	walk([]rune(pattern), "")
	return out, complete
}

// classMembers: the characters a class names, a range by its two ends.
func classMembers(class []rune) []rune {
	var out []rune
	for i := 0; i < len(class); i++ {
		if class[i] == '\\' && i+1 < len(class) {
			i++
		}
		out = append(out, class[i])
		if i+2 < len(class) && class[i+1] == '-' {
			i += 2
			if class[i] == '\\' && i+1 < len(class) {
				i++
			}
			out = append(out, class[i])
		}
	}
	return out
}
