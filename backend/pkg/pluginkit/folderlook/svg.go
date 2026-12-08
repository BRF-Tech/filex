package folderlook

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ── The gate an uploaded SVG passes ─────────────────────────────────────
//
// A person may give a folder their own icon as an SVG file. It is drawn in
// every listing of everybody who sees the folder (the team's appearance), so
// the file is judged by a STRICT ALLOWLIST that REFUSES: a file with anything
// outside the list is rejected with a code that says what, and nothing is
// ever cleaned up and kept. A cleaner has to understand every way markup can
// hide a reference, and whatever it lets through is then trusted forever; a
// list of the few shapes an icon is made of needs no such understanding.
//
// What passes is a silhouette: shapes, paint and geometry. No script, no
// style (element or attribute), no event handler, no reference to anything
// (`use`, `href`, `xlink:href`, `url(…)`, `data:`, a scheme), no embedded
// picture, no foreign markup, no DOCTYPE or entity, no processing instruction
// but the XML declaration. And it is never drawn as markup: the explorer
// paints it as a CSS mask from a same-origin URL served with a sandboxing CSP
// (handlers/folder_looks.go), so even a file that slipped through would be a
// picture, never a document.
//
// The parser is encoding/xml in strict mode: it resolves no external entity
// and no DTD (a DOCTYPE arrives as a directive token and is refused before
// anything else is read), reads only UTF-8, and knows only the five
// predefined entities.

// MaxSVGBytes is the largest icon file accepted. An icon is a few shapes;
// the limit keeps a listing's pictures small and the parser's work bounded.
const MaxSVGBytes = 16 << 10

// maxSVGDepth bounds nesting (groups in groups).
const maxSVGDepth = 32

// The refusal codes, one per kind of problem. SVGError.Detail names the
// element, attribute or value.
const (
	SVGEmpty       = "svg_empty"
	SVGTooLarge    = "svg_too_large"
	SVGMalformed   = "svg_malformed"
	SVGDoctype     = "svg_doctype"
	SVGInstruction = "svg_instruction"
	SVGNotSVG      = "svg_not_svg"
	SVGElement     = "svg_element"
	SVGAttribute   = "svg_attribute"
	SVGReference   = "svg_reference"
	SVGNoViewBox   = "svg_no_viewbox"
	SVGTooDeep     = "svg_too_deep"
)

// SVGError is one refusal: Code is the machine-readable reason, Detail what
// it was found on.
type SVGError struct {
	Code   string
	Detail string
}

func (e *SVGError) Error() string {
	if e.Detail == "" {
		return e.Code
	}
	return e.Code + ": " + e.Detail
}

const (
	nsSVG   = "http://www.w3.org/2000/svg"
	nsXLink = "http://www.w3.org/1999/xlink"
)

// allowedElements: the shapes an icon is made of, a group, and a title.
var allowedElements = map[string]bool{
	"svg": true, "g": true, "path": true, "circle": true, "ellipse": true,
	"rect": true, "line": true, "polyline": true, "polygon": true, "title": true,
}

// allowedAttrs: geometry, paint and transforms, and four inert labels icon
// sets carry on every file (`id`, `class`, `aria-hidden`, `role`,
// `focusable`, `version`): without a style or a reference they do nothing,
// and refusing them would refuse most icons people have.
var allowedAttrs = map[string]bool{
	// geometry
	"viewBox": true, "preserveAspectRatio": true, "width": true, "height": true,
	"x": true, "y": true, "x1": true, "y1": true, "x2": true, "y2": true,
	"cx": true, "cy": true, "r": true, "rx": true, "ry": true,
	"d": true, "points": true, "pathLength": true, "transform": true,
	// paint
	"fill": true, "fill-opacity": true, "fill-rule": true, "clip-rule": true,
	"stroke": true, "stroke-width": true, "stroke-linecap": true,
	"stroke-linejoin": true, "stroke-miterlimit": true, "stroke-dasharray": true,
	"stroke-dashoffset": true, "stroke-opacity": true, "opacity": true,
	// inert labels
	"id": true, "class": true, "aria-hidden": true, "role": true,
	"focusable": true, "version": true,
}

// ValidateSVG judges an uploaded icon. nil means it may be kept as it is;
// otherwise the error is an *SVGError.
func ValidateSVG(b []byte) error {
	if len(bytes.TrimSpace(b)) == 0 {
		return &SVGError{Code: SVGEmpty}
	}
	if len(b) > MaxSVGBytes {
		return &SVGError{Code: SVGTooLarge, Detail: fmt.Sprintf("%d bytes, the limit is %d", len(b), MaxSVGBytes)}
	}
	if !utf8.Valid(b) {
		return &SVGError{Code: SVGMalformed, Detail: "not UTF-8"}
	}
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Strict = true
	d.Entity = nil
	d.CharsetReader = func(label string, _ io.Reader) (io.Reader, error) {
		return nil, &SVGError{Code: SVGMalformed, Detail: "encoding " + label + "; only UTF-8 is read"}
	}

	depth, roots, first := 0, 0, true
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var se *SVGError
			if errors.As(err, &se) {
				return se
			}
			return &SVGError{Code: SVGMalformed, Detail: err.Error()}
		}
		switch t := tok.(type) {
		case xml.ProcInst:
			// Only the declaration, and only where it belongs: first.
			if t.Target != "xml" || !first {
				return &SVGError{Code: SVGInstruction, Detail: "<?" + t.Target + "?>"}
			}
		case xml.Directive:
			return &SVGError{Code: SVGDoctype, Detail: "<!" + firstWord(string(t)) + ">"}
		case xml.Comment:
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(t)) > 0 {
				return &SVGError{Code: SVGMalformed, Detail: "text outside <svg>"}
			}
		case xml.StartElement:
			if depth == 0 {
				if roots > 0 {
					return &SVGError{Code: SVGMalformed, Detail: "more than one root element"}
				}
				roots++
				if t.Name.Local != "svg" || t.Name.Space != nsSVG {
					return &SVGError{Code: SVGNotSVG, Detail: "the root must be <svg xmlns=\"" + nsSVG + "\">"}
				}
				if err := checkViewBox(t); err != nil {
					return err
				}
			}
			depth++
			if depth > maxSVGDepth {
				return &SVGError{Code: SVGTooDeep, Detail: strconv.Itoa(maxSVGDepth) + " levels"}
			}
			if t.Name.Space != nsSVG || !allowedElements[t.Name.Local] {
				return &SVGError{Code: SVGElement, Detail: "<" + qualified(t.Name) + ">"}
			}
			if err := checkAttrs(t); err != nil {
				return err
			}
		case xml.EndElement:
			depth--
		}
		first = false
	}
	if roots == 0 {
		return &SVGError{Code: SVGNotSVG, Detail: "no <svg> element"}
	}
	return nil
}

func checkAttrs(t xml.StartElement) error {
	seen := make(map[xml.Name]bool, len(t.Attr))
	for _, a := range t.Attr {
		if seen[a.Name] {
			return &SVGError{Code: SVGMalformed, Detail: qualified(a.Name) + " given twice"}
		}
		seen[a.Name] = true
		switch {
		case a.Name.Space == "" && a.Name.Local == "xmlns":
			// The default namespace: SVG's, which is what the element
			// already resolved to.
			if a.Value != nsSVG {
				return &SVGError{Code: SVGNotSVG, Detail: "xmlns=\"" + a.Value + "\""}
			}
			continue
		case a.Name.Space == "xmlns":
			// A declared prefix. xlink's is on most exported files and
			// harmless by itself (every xlink:* attribute is refused
			// below); any other brings markup in from elsewhere.
			if a.Name.Local == "xlink" && a.Value == nsXLink {
				continue
			}
			return &SVGError{Code: SVGAttribute, Detail: "xmlns:" + a.Name.Local}
		case a.Name.Space != "":
			return &SVGError{Code: SVGAttribute, Detail: qualified(a.Name)}
		}
		if !allowedAttrs[a.Name.Local] {
			return &SVGError{Code: SVGAttribute, Detail: a.Name.Local}
		}
		if refersElsewhere(a.Value) {
			return &SVGError{Code: SVGReference, Detail: a.Name.Local + "=\"" + clip(a.Value) + "\""}
		}
	}
	return nil
}

// refersElsewhere: a value that names something to fetch or run. No allowed
// attribute takes one; a paint server (`url(#g)`) needs an element that is
// not allowed either, so `url(` is refused outright.
func refersElsewhere(v string) bool {
	s := strings.ToLower(strings.Join(strings.Fields(v), ""))
	for _, bad := range []string{"url(", "javascript:", "data:", "vbscript:", "://", "expression(", "@import", "\\"} {
		if strings.Contains(s, bad) {
			return true
		}
	}
	return false
}

func checkViewBox(t xml.StartElement) error {
	for _, a := range t.Attr {
		if a.Name.Space != "" || a.Name.Local != "viewBox" {
			continue
		}
		f := strings.FieldsFunc(a.Value, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' })
		if len(f) != 4 {
			break
		}
		var n [4]float64
		for i, s := range f {
			v, err := strconv.ParseFloat(s, 64)
			if err != nil {
				return &SVGError{Code: SVGNoViewBox, Detail: "viewBox=\"" + clip(a.Value) + "\""}
			}
			n[i] = v
		}
		if n[2] <= 0 || n[3] <= 0 {
			return &SVGError{Code: SVGNoViewBox, Detail: "viewBox=\"" + clip(a.Value) + "\""}
		}
		return nil
	}
	return &SVGError{Code: SVGNoViewBox, Detail: "the root <svg> needs a viewBox (\"0 0 24 24\")"}
}

func qualified(n xml.Name) string {
	switch n.Space {
	case "":
		return n.Local
	case nsSVG:
		return n.Local
	case nsXLink:
		return "xlink:" + n.Local
	}
	return n.Space + ":" + n.Local
}

func firstWord(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, " \t\r\n["); i > 0 {
		return s[:i]
	}
	return clip(s)
}

func clip(s string) string {
	if len(s) > 40 {
		return s[:40] + "…"
	}
	return s
}
