package handlers

/* A refused file is SAID, never shown as the document.

   The explorer's Download is a navigation (window.open), and so are the
   viewer's "Open in a new tab" and an address somebody pasted: whatever the
   server answers is what the browser draws. A refusal used to be drawn as it
   travels - `{"error":"forbidden"}` on a white page, where the person expected
   their file. A browser that navigates now gets filex's error page with the
   refusal's own sentence; every program keeps the JSON envelope
   (docs/API-ERRORS.md), byte for byte. */

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/templates"
)

// refusalsAsPage hands serve a writer that turns a JSON refusal into the error
// page when the request is a browser's navigation. Anything else - the file, a
// redirect, the wait page - passes straight through.
func refusalsAsPage(w http.ResponseWriter, r *http.Request, rend *templates.Renderer, serve func(http.ResponseWriter)) {
	if !wantsHTML(r) {
		serve(w)
		return
	}
	pw := &refusalWriter{ResponseWriter: w}
	serve(pw)
	if pw.status == 0 {
		return
	}
	lang := langOf(r)
	h := w.Header()
	h.Del("Content-Length")
	h.Set("Cache-Control", "no-store")
	title := publicT(lang)["err_unavailable_title"]
	writePublicPage(w, r, rend, templates.Target{TenantID: mailTenant(r.Context(), nil), Host: r.Host, Lang: lang},
		"page.error", pw.status, title, map[string]any{
			"error": map[string]any{"code": pw.status, "key": "refused", "title": title, "body": refusalSentence(lang, pw.status, pw.body.Bytes())},
		}, nil)
}

// RefusedDocumentPage gives a refusal made before the handlers - nobody is
// signed in any more, a token without the verb - the same page on the
// addresses a browser opens a document at. It sits in front of the sign-in
// layer, whose JSON was what a person with an ended session saw.
func RefusedDocumentPage(rend *templates.Renderer) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !opensDocument(r) {
				next.ServeHTTP(w, r)
				return
			}
			refusalsAsPage(w, r, rend, func(w http.ResponseWriter) { next.ServeHTTP(w, r) })
		})
	}
}

// opensDocument: the request is for one document's bytes, not for data.
func opensDocument(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	at := r.URL.Path
	if strings.HasSuffix(at, "/api/files/manager") {
		action := r.URL.Query().Get("action")
		return action == "download" || action == "preview"
	}
	return strings.HasSuffix(at, "/api/files/read") || strings.Contains(at, "/api/files/pdf/")
}

// refusalSentence is what a refusal's body says: its `message`, else the
// catalogue's sentence for its code, else the status's.
func refusalSentence(lang string, status int, body []byte) string {
	var b struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &b)
	if b.Message != "" {
		return b.Message
	}
	if s := apierr.Text(lang, b.Error, nil); s != "" {
		return s
	}
	code := "internal_error"
	switch status {
	case http.StatusUnauthorized:
		code = "unauthenticated"
	case http.StatusForbidden:
		code = "permission_denied"
	case http.StatusNotFound:
		code = "file_not_there"
	}
	return apierr.Text(lang, code, nil)
}

// refusalWriter keeps a JSON refusal back; status is 0 when there was none.
type refusalWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
	sent   bool
}

func (w *refusalWriter) WriteHeader(code int) {
	if w.sent || w.status != 0 {
		return
	}
	if code >= 400 && strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		w.status = code
		return
	}
	w.sent = code >= 200
	w.ResponseWriter.WriteHeader(code)
}

func (w *refusalWriter) Write(p []byte) (int, error) {
	if w.status != 0 {
		return w.body.Write(p)
	}
	w.sent = true
	return w.ResponseWriter.Write(p)
}

// Flush is http.Flusher for a handler that asks for it by type.
func (w *refusalWriter) Flush() {
	if w.status == 0 {
		w.sent = true
		_ = http.NewResponseController(w.ResponseWriter).Flush()
	}
}

// Unwrap lets http.ResponseController reach the connection's deadlines.
func (w *refusalWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
