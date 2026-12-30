package davlogin

import (
	"io"
	"net/http"
	"time"
)

// unreadIdle is how long readOut waits for the next bytes of a body.
var unreadIdle = 30 * time.Second

// Refuse is the 401 of a WebDAV server: it asks for the login of realm, in a
// way a program that has already sent the file sees too (readOut).
func Refuse(w http.ResponseWriter, r *http.Request, realm, text string) {
	readOut(w, r)
	w.Header().Set("WWW-Authenticate", `Basic realm="`+realm+`", charset="UTF-8"`)
	http.Error(w, text, http.StatusUnauthorized)
}

// readOut reads to its end, and forgets, the body of a request that is about to
// be answered with a 401.
//
// KDE's WebDAV (Dolphin, every KIO program) sends each PUT without its login
// first, whole, and only then looks at the answer. net/http closes a
// connection with more than 256 KiB of a body unread, so such a program never
// saw the 401 that has it ask again with the login: it said "Connection to host
// is broken", and no file larger than that could be saved from it. The answer
// waits for the end of the body, as Apache's does: nothing such a program sends
// is lost by it, and one that does look first sends Expect.
//
// A client that sent Expect: 100-continue waits for a word before it sends the
// body: it gets the 401 as that word, and nothing is read.
func readOut(w http.ResponseWriter, r *http.Request) {
	if r.Body == nil || r.Body == http.NoBody || r.Header.Get("Expect") != "" {
		return
	}
	rc := http.NewResponseController(w)
	buf := make([]byte, 64<<10)
	for {
		if rc.SetReadDeadline(time.Now().Add(unreadIdle)) != nil {
			return // not a connection of its own (HTTP/2): nothing to close
		}
		if _, err := r.Body.Read(buf); err != nil {
			if err == io.EOF {
				_ = rc.SetReadDeadline(time.Time{})
			}
			return
		}
	}
}
