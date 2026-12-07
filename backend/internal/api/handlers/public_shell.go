// Package handlers — public_shell.go
//
// WHICH ANSWER A PUBLIC LINK GIVES.
//
// /s/{token} and /d/{token} have three possible readers and must keep serving
// all three:
//
//  1. a JavaScript browser — gets the SPA shell (the branded public surface:
//     PIN gate, expiry, visit counter, the app page when the link carries one);
//  2. a browser with no JavaScript, or one the shell could not load in — gets
//     the Go pages that have always been here: the file, a PIN form, an
//     explanation. Reduced to that, and kept, because a share link is opened
//     by strangers on whatever browser they have. Such a browser is still
//     answered the shell first (it sends `Accept: text/html` like any other);
//     the shell then sends it on to `?nojs=1` itself (PublicShellFallback,
//     below);
//  3. something that is not a browser at all — `curl -O`, wget, a download
//     manager, a backup script — gets the BYTES, exactly as before.
//
// The rules below are the whole decision. They are written as a function
// rather than as a middleware so both handlers make the same call in one
// place, and so a test can ask the question without a router.
package handlers

import (
	"encoding/json"
	"html/template"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/brf-tech/filex/backend/internal/basepath"
)

// publicShellQueryEscapes are the query parameters that mean "I am not asking
// for a page, I am asking for the thing" — every one of them predates the
// shell and every one of them must keep working unchanged.
var publicShellQueryEscapes = []string{
	"nojs",      // where the shell sends a browser that cannot run it (PublicShellFallback)
	"zip",       // a folder share's "download all"
	"confirmed", // the PIN-accepted page auto-posting the real download
	"pin",       // a PIN supplied in the address (programmatic access)
	"inline",    // "render it, do not attach it"
	"download",  // the shell's own download button
	"thumb",     // the folder page's tiles
}

// wantsPublicShell reports whether this request should be answered with the
// SPA document rather than by the Go handler.
//
// ⚠ The Accept test is the one that keeps `curl -O https://host/s/<token>`
// downloading a file instead of collecting an HTML page: curl sends `*/*` (or
// nothing), a browser navigating sends `text/html` first. It is also why the
// existing tests, which build requests with no Accept header at all, keep
// measuring the Go pages.
//
// ⚠ GET only. The no-JS PIN form and the no-JS upload form POST to the same
// address, and handing those a document would break the only path a
// JavaScript-less visitor has.
func wantsPublicShell(r *http.Request, shell http.Handler) bool {
	if shell == nil || r == nil || r.Method != http.MethodGet {
		return false
	}
	if r.Header.Get("X-Filex-Pin") != "" {
		return false
	}
	q := r.URL.Query()
	for _, k := range publicShellQueryEscapes {
		if q.Has(k) {
			return false
		}
	}
	return acceptsHTML(r.Header.Get("Accept"))
}

// acceptsHTML reports whether the Accept header asks for a document.
//
// ⚠ `*/*` alone is NOT a document request. It is what curl, wget and most
// scripted clients send, and treating it as "browser" is how a download
// endpoint starts answering HTML to everything that automated it.
func acceptsHTML(accept string) bool {
	for _, part := range strings.Split(accept, ",") {
		media := strings.TrimSpace(part)
		if i := strings.IndexByte(media, ';'); i >= 0 {
			media = strings.TrimSpace(media[:i])
		}
		switch strings.ToLower(media) {
		case "text/html", "application/xhtml+xml":
			return true
		}
	}
	return false
}

// PublicShellFallback is the SPA document doc as a public link serves it: with
// the two ways to the Go pages (`?nojs=1`) that reader 2 above takes on its
// own.
//
//   - No JavaScript: a <noscript> in <head> refreshes to the address, and one
//     at the top of <body> says so in a sentence with the same link, for a
//     browser that does not follow a refresh.
//   - JavaScript, but the page cannot run: the app's scripts did not load (an
//     authenticating proxy - Cloudflare Access, Authelia, oauth2-proxy - lets
//     /s/ and /d/ through and answers /admin/assets/ with its sign-in page), a
//     browser without module scripts, an entry module that threw. A small
//     inline script, before the module script in <head>, sends the browser
//     on (shellFallbackJS says when, and why not sooner).
//
// The contract above was written with the shell and nothing carried it out
// until task #421: the SPA's index.html never had a <noscript>, and such a
// visitor got an empty page (GitHub Discussion #154).
//
// ⚠ A public link's document only. The signed-in app (/admin/, /drive/) is the
// same index.html, served by spaHandler, and has no Go page to fall back to.
// api publicShellHandler calls this for every /s/ and /d/ answer, so a share
// and a file request get it from one place; it runs before the page.shell
// template, whose nonce then reaches the script as it reaches the app's own.
//
// The address keeps the base path and every query parameter the link came
// with (?lang=, a campaign tag), plus `nojs=1`. A document without </head> or
// <body> is served as it is.
func PublicShellFallback(doc []byte, r *http.Request) []byte {
	s := string(doc)
	headEnd := strings.Index(strings.ToLower(s), "</head>")
	body := shellBodyOpenRe.FindStringIndex(s)
	if headEnd < 0 || body == nil || body[0] < headEnd {
		return doc
	}
	// Before the first script of <head> (the build's module entry), so the
	// script below listens before that one can fail.
	at := headEnd
	if i := shellScriptRe.FindStringIndex(s[:headEnd]); i != nil {
		at = i[0]
	}
	to := shellNojsAddress(r)
	js, _ := json.Marshal(to) // ⚠ escapes <, > and &: nothing can close the <script>
	lang := ""
	if t, _, ok := ShellPageFrom(r.Context()); ok {
		lang = t.Lang
	}
	if lang == "" {
		lang = publicLocale(r, "")
	}
	say := publicLinkSentence(publicT(lang), "shell_nojs", "shell_nojs_link", "filex-nojs-link", to)

	head := `<noscript><meta http-equiv="refresh" content="0; url=` + template.HTMLEscapeString(to) + `"></noscript>` +
		`<script>` + strings.Replace(shellFallbackJS, "{{to}}", string(js), 1) + `</script>`
	open := `<noscript id="filex-nojs"><p style="margin:2rem 1rem;text-align:center;font:16px/1.5 system-ui,sans-serif">` +
		string(say) + `</p></noscript>`

	var b strings.Builder
	b.Grow(len(s) + len(head) + len(open))
	b.WriteString(s[:at])
	b.WriteString(head)
	b.WriteString(s[at:body[1]])
	b.WriteString(open)
	b.WriteString(s[body[1]:])
	return []byte(b.String())
}

// shellNojsAddress is the request's own address with `nojs=1`, under the base.
func shellNojsAddress(r *http.Request) string {
	q := r.URL.Query()
	q.Set("nojs", "1")
	return basepath.Path(r.Context(), r.URL.EscapedPath()) + "?" + q.Encode()
}

var (
	shellBodyOpenRe = regexp.MustCompile(`(?is)<body(\s[^>]*)?>`)
	shellScriptRe   = regexp.MustCompile(`(?i)<script(\s|>)`)
)

// shellFallbackAfterMS is how long the app may take to mount once the browser
// has run its entry module (shellFallbackJS), in milliseconds.
const shellFallbackAfterMS = 10_000

// shellFallbackJS leaves the page for the Go one ({{to}}) only while the app
// has not mounted - #app carries Vue's `data-v-app` from the moment it has -
// and on one of three things:
//
//   - an `error` from a <script> or a <link rel=modulepreload>, caught on
//     window in the capture phase (a load error does not bubble). A proxy's
//     redirect to its sign-in page, a 401/403/404, or an HTML page answered
//     for the module all end here the moment the browser knows it, whatever
//     the network's speed: nothing is timed;
//   - a browser that knows no module scripts ("noModule" unknown), at once: it
//     would never run the app and never say so;
//   - under both, the app still not mounted shellFallbackAfterMS after
//     DOMContentLoaded. ⚠ The clock starts only once the browser has fetched
//     and run the entry module and its imports - DOMContentLoaded waits for
//     module scripts - so a slow network's download time is never counted,
//     and web/src/main.ts mounts synchronously at the end of that run, so on a
//     page that works the app is mounted before the clock could start. What
//     it catches is an entry that threw. A request that never answers holds
//     DOMContentLoaded back until the browser gives up on it, which is an
//     `error` again.
//
// Once mounted it does nothing: the app answers its own failures from then on.
// location.replace keeps the empty page out of the history, so Back leaves
// the link. Where the Go answer is a download (a file share), the browser stays
// on this page: it then shows the <noscript>'s sentence (whose markup is its
// text while scripts run). ES5, for the old browsers this is for.
var shellFallbackJS = `(function(){` +
	`var to={{to}},gone=false;` +
	`function mounted(){var a=document.getElementById("app");return !!(a&&a.hasAttribute("data-v-app"))}` +
	`function say(){var n=document.getElementById("filex-nojs"),d;if(!n||!document.body)return;` +
	`d=document.createElement("div");d.innerHTML=n.textContent;document.body.insertBefore(d,document.body.firstChild)}` +
	`function fall(){if(gone||mounted())return;gone=true;location.replace(to);` +
	`if(document.readyState==="loading")document.addEventListener("DOMContentLoaded",say);else say()}` +
	`if(!("noModule" in document.createElement("script"))){fall();return}` +
	`addEventListener("error",function(e){var t=e.target;` +
	`if(t&&(t.tagName==="SCRIPT"||(t.tagName==="LINK"&&/modulepreload/i.test(t.rel))))fall()},true);` +
	`document.addEventListener("DOMContentLoaded",function(){if(!mounted())setTimeout(fall,` + strconv.Itoa(shellFallbackAfterMS) + `)})` +
	`})();`

// RetiredPagePrefix answers the retired /p/<token> address.
//
// An app plugin's public page is a share now, so its link is /s/<token>. The
// old prefix redirects there permanently: a link already sitting in somebody's
// inbox then lands on a page that can explain itself (and, for the pages that
// existed before the change, say honestly that they are gone) instead of on a
// 404 with no context.
//
// ⚠ 301 and not a rewrite. The address changed for good, and a redirect is
// what makes a browser, a mail client and a crawler all agree on that.
func RetiredPagePrefix() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, basepath.Path(r.Context(), "/s/"+retiredToken(r.URL.Path)), http.StatusMovedPermanently)
	})
}

// RetiredPageAPI answers the retired /api/p/<token>/… addresses. The JSON
// surface moved to /api/public/s/<token>, so the redirect points there.
func RetiredPageAPI() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/api/p/")
		token, tail, _ := strings.Cut(rest, "/")
		target := "/api/public/s/" + token
		// `/view` was the opening surface; it is an ordinary event now.
		if tail != "" && tail != "view" {
			target += "/" + tail
		}
		http.Redirect(w, r, basepath.Path(r.Context(), target), http.StatusMovedPermanently)
	})
}

// retiredToken pulls the token out of a /p/<token>[/...] path.
func retiredToken(p string) string {
	rest := strings.TrimPrefix(p, "/p/")
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		rest = rest[:i]
	}
	return rest
}
