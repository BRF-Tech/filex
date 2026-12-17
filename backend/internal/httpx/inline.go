package httpx

import (
	"mime"
	"net/http"
	"path"
	"strings"
)

// ── Serving a file's own bytes from filex's origin ──────────────────────
//
// A person's file, or a copy an app exposes, is answered from the SAME origin
// as filex's own pages: the explorer's preview, a share's `?inline=1`, a
// shared folder's entries, an app link's exposed copies. A browser shows most
// of those as themselves (a PDF, a picture, sound, video, plain text); a few
// kinds it runs as a document of the origin that served them — HTML, SVG,
// XML/XHTML — and a document of filex's origin has filex's cookies and
// storage in reach. So every such body carries a policy that gives it an
// opaque origin and no scripts, wherever it is opened. ONE implementation,
// so every door answers the same.
//
// The protocol doors answer the same way: an object the S3 gateway serves
// (s3api, on /s3 and on a dedicated S3 host) and a file WebDAV serves (dav, a
// GET or a HEAD) carry these headers too, since a signed S3 address or a /dav
// address opened in a browser is a page of filex's origin like any other.
// A client of those protocols (rclone, restic, an SDK, Windows or macOS
// mapping a drive) reads the bytes and the Content-Type and ignores the
// policy, so the type stays the one recorded for the object. The one exception
// is opt-in and per storage: ServeActiveFile.

// InertCSP is the policy an active kind is served under: rendered, but as an
// inert document in an opaque origin — no script, no request anywhere, no
// form, nothing it could reach as the filex origin.
const InertCSP = "sandbox; default-src 'none'; img-src data:; media-src data:; font-src data:; style-src 'unsafe-inline'; form-action 'none'; base-uri 'none'"

// InertPolicy is the Content-Security-Policy a served file carries: "" for
// the kinds a browser shows as themselves, else a script-less sandbox.
//
// ⚠ A PDF stays unsandboxed on purpose: Chrome refuses to show a PDF in a
// sandboxed document, and the preview and the signing page exist to show one.
//
// ⚠ Only a type that parses cleanly as ONE media type is shown as itself. A
// browser reads a Content-Type holding several values ("image/png, text/html")
// by the last one it understands, so a recorded type a client chose (the S3
// gateway keeps what a PUT declared) could otherwise name a picture here and
// a page in the browser. Anything with a comma, and anything mime cannot
// parse, is answered inert.
func InertPolicy(contentType string) string {
	if strings.Contains(contentType, ",") {
		return InertCSP
	}
	mt, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return InertCSP
	}
	switch {
	case mt == "application/pdf", mt == "text/plain":
		return ""
	case strings.HasPrefix(mt, "image/") && mt != "image/svg+xml":
		return ""
	case strings.HasPrefix(mt, "video/"), strings.HasPrefix(mt, "audio/"):
		return ""
	}
	return InertCSP
}

// ServedType is the Content-Type a file's bytes are answered with: the type
// recorded for it, else the one its name implies, else opaque bytes. Never
// empty — net/http would otherwise guess one after the policy was decided.
func ServedType(recorded, name string) string {
	if t := strings.TrimSpace(recorded); t != "" {
		return t
	}
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return "application/octet-stream"
}

// ProtectServedFile sets the headers every served file body carries: its
// Content-Type (never sniffed) and, for an active kind, InertPolicy.
func ProtectServedFile(h http.Header, contentType string) {
	h.Set("Content-Type", contentType)
	h.Set("X-Content-Type-Options", "nosniff")
	if p := InertPolicy(contentType); p != "" {
		h.Set("Content-Security-Policy", p)
	}
}

// ServeActiveFile is ProtectServedFile without the policy: the Content-Type,
// never sniffed, and nothing that stops a page from running.
//
// ⚠⚠ ONE caller, on purpose: the S3 gateway, for an object of a public storage
// whose administrator turned on `public_active_content`
// (storage.PublicActiveContentKey, off by default), read on the dedicated S3
// host (FILEX_S3_DOMAIN) and never on filex's own address. Every other door
// serves a file with ProtectServedFile.
func ServeActiveFile(h http.Header, contentType string) {
	h.Set("Content-Type", contentType)
	h.Set("X-Content-Type-Options", "nosniff")
}

// ProtectServedResponse is ProtectServedFile for a body that a library
// answers on its own, choosing the Content-Type itself (x/net/webdav serves a
// GET through http.ServeContent): the writer it returns applies the same
// headers at the moment the status goes out, from the Content-Type the body
// is about to be sent with, which it leaves as it is. Only a success carries
// the file's bytes (200, 206); an error, a redirect, a 304 or an
// informational answer passes through untouched.
func ProtectServedResponse(w http.ResponseWriter) http.ResponseWriter {
	return &servedFileWriter{ResponseWriter: w}
}

type servedFileWriter struct {
	http.ResponseWriter
	decided bool
}

func (s *servedFileWriter) WriteHeader(code int) {
	if !s.decided && code >= http.StatusOK {
		s.decided = true
		if code == http.StatusOK || code == http.StatusPartialContent {
			protectChosenType(s.ResponseWriter.Header())
		}
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *servedFileWriter) Write(b []byte) (int, error) {
	if !s.decided {
		s.WriteHeader(http.StatusOK)
	}
	return s.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the connection's own writer.
func (s *servedFileWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// protectChosenType applies ProtectServedFile to the Content-Type already in
// h. With none, net/http would guess one from the first bytes - an HTML file
// would go out as a page - so the body gets the inert policy whatever it is.
func protectChosenType(h http.Header) {
	ct := h.Get("Content-Type")
	if strings.TrimSpace(ct) == "" {
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", InertCSP)
		return
	}
	ProtectServedFile(h, ct)
}
