package activity

import (
	"net/http"
	"slices"
	"strings"
)

// The program a file operation came from, beside the protocol that says which
// door it took: the web app, the desktop app, a mounted drive and a sync
// folder all speak the REST API.
const (
	ClientBrowser = "browser"
	ClientDesktop = "desktop"
	ClientMobile  = "mobile"
	ClientMount   = "mount"
	ClientSync    = "sync"
	ClientCLI     = "cli"
)

// Clients is every client, in the order the panel's filter offers them.
var Clients = []string{ClientBrowser, ClientDesktop, ClientMobile, ClientMount, ClientSync, ClientCLI}

// ClientHeader is where filex's own programs say which one they are. A
// browser says nothing: a header of its own would cost an embedded explorer a
// preflight on every request.
const ClientHeader = "X-Filex-Client"

// ClientOf is the program that made r, "" for one that is none of filex's.
// ⚠ It is what the program says about itself, and decides nothing.
func ClientOf(r *http.Request) string {
	if c := strings.ToLower(strings.TrimSpace(r.Header.Get(ClientHeader))); slices.Contains(Clients, c) {
		return c
	}
	if strings.HasPrefix(r.UserAgent(), "Mozilla/") {
		return ClientBrowser
	}
	return ""
}
