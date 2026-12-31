package api

import (
	"io/fs"
	"net/http"
	"regexp"
	"strings"
)

// A page that is open while filex is updated keeps running the files it was
// loaded with. It learns that the server has others from the answers it is
// getting anyway: every /api answer names the build of the web app this
// server carries, and the page compares it with the build it was loaded as
// (packages/core/src/lib/serverBuild.ts).
//
// The build is the stamp the web build wrote into its own index.html
// (web/vite.config.ts, webBuildStamp): a hash of every file it made. Not the
// release version: a release that changes no page has nothing to reload for,
// and two development builds of one version have.
//
// No new question and no new poll: the live socket's ticket after a
// reconnect, the bell's own poll and every click already carry it.

const webBuildHeaderName = "X-Filex-Web-Build"

var webBuildRe = regexp.MustCompile(`<meta name="filex-build" content="([0-9a-f]+)"`)

// webBuildOf reads the stamp of the embedded web app, "" when there is none
// (a binary built without the web app, or with one from before the stamp).
func webBuildOf(embed fs.FS) string {
	if embed == nil {
		return ""
	}
	doc, err := fs.ReadFile(embed, "admin/index.html")
	if err != nil {
		return ""
	}
	if m := webBuildRe.FindSubmatch(doc); m != nil {
		return string(m[1])
	}
	return ""
}

// webBuildHeader names the build on every /api answer. ⚠ An answer a browser
// or a shared cache keeps (a thumbnail, the branding) keeps the build of the
// day it was made, so the page believes only answers that say `no-store`,
// which is every one whose handler sets nothing of its own (no_store.go).
func webBuildHeader(build string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if build == "" {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				w.Header().Set(webBuildHeaderName, build)
			}
			next.ServeHTTP(w, r)
		})
	}
}
