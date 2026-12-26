// Package fakecloud is a small Nextcloud for tests: the sign-in flow, the
// account's name, and its files over WebDAV, with the failures a real one has.
package fakecloud

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The account every fake server has.
const (
	Login    = "ayse@example.test"
	UserID   = "ayse"
	Password = "app-password-of-ayse"
)

type entry struct {
	dir   bool
	data  []byte
	mtime time.Time
	etag  string
}

// Server is one fake cloud.
type Server struct {
	*httptest.Server

	mu        sync.Mutex
	files     map[string]*entry
	fail      map[string]int // path -> the status its reads and listings answer
	cut       map[string]bool
	claim     map[string]int64
	hold      map[string]chan struct{}
	gets      []string
	writes    []string
	allowed   bool
	passwords map[string]bool
	minted    int
	revoked   int
	serial    int
}

// New starts an empty one.
func New(t *testing.T) *Server {
	t.Helper()
	s := &Server{
		files: map[string]*entry{"": {dir: true}}, fail: map[string]int{}, cut: map[string]bool{}, claim: map[string]int64{},
		hold: map[string]chan struct{}{}, passwords: map[string]bool{Password: true},
	}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(func() {
		s.mu.Lock()
		for p, c := range s.hold {
			close(c)
			delete(s.hold, p)
		}
		s.mu.Unlock()
		s.Close()
	})
	return s
}

// Put writes a file (its folders come with it); the etag is a new one.
func (s *Server) Put(p, data string, mtime time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.serial++
	s.mkdir(path.Dir(p))
	s.files[p] = &entry{data: []byte(data), mtime: mtime, etag: fmt.Sprintf("e%d", s.serial)}
}

// Mkdir makes a folder.
func (s *Server) Mkdir(p string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mkdir(p)
}

func (s *Server) mkdir(p string) {
	for ; p != "." && p != "" && s.files[p] == nil; p = path.Dir(p) {
		s.files[p] = &entry{dir: true}
	}
}

// Remove deletes a file.
func (s *Server) Remove(p string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.files, p)
}

// Fail makes reading or listing p answer status; 0 heals it.
func (s *Server) Fail(p string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail[p] = status
}

// Cut makes reading p break off half way.
func (s *Server) Cut(p string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cut[p] = on
}

// Claim makes the listing give size for p whatever it holds; a negative one
// makes it give none.
func (s *Server) Claim(p string, size int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.claim[p] = size
}

// Hold makes reading p wait after its first bytes until the answered func is
// called.
func (s *Server) Hold(p string) (release func()) {
	c := make(chan struct{})
	s.mu.Lock()
	s.hold[p] = c
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.hold[p] == c {
			delete(s.hold, p)
			close(c)
		}
	}
}

// Gets are the files read since the last call.
func (s *Server) Gets() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.gets
	s.gets = nil
	return out
}

// Writes are the requests that would have changed something: always none.
func (s *Server) Writes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.writes...)
}

// Allow is the person allowing the sign-in in their browser.
func (s *Server) Allow() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.allowed = true
}

// Minted is the n-th app password the sign-in flow made, from 1.
func Minted(n int) string { return fmt.Sprintf("minted-password-%d", n) }

// Knows reports whether password still signs in.
func (s *Server) Knows(password string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.passwords[password]
}

// Revoked counts the app passwords taken back.
func (s *Server) Revoked() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.revoked
}

// ForgetPasswords makes every password a wrong one.
func (s *Server) ForgetPasswords() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.passwords = map[string]bool{}
}

const davRoot = "/remote.php/dav/files/" + UserID

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/index.php/login/v2" && r.Method == http.MethodPost:
		// The page is named with an address of the server's own idea.
		fmt.Fprint(w, `{"poll":{"token":"poll-token","endpoint":"http://internal.invalid/poll"},"login":"http://internal.invalid/index.php/login/v2/flow/abc"}`)
		return
	case r.URL.Path == "/index.php/login/v2/poll" && r.Method == http.MethodPost:
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.PostFormValue("token") != "poll-token" || !s.allowed {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `[]`)
			return
		}
		s.allowed = false // handed out once
		s.minted++
		s.passwords[Minted(s.minted)] = true
		fmt.Fprintf(w, `{"server":"http://internal.invalid","loginName":%q,"appPassword":%q}`, Login, Minted(s.minted))
		return
	}
	user, pass, _ := r.BasicAuth()
	s.mu.Lock()
	ok := user == Login && s.passwords[pass]
	s.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch {
	case r.URL.Path == "/ocs/v2.php/cloud/user":
		fmt.Fprintf(w, `{"ocs":{"meta":{"status":"ok"},"data":{"id":%q}}}`, UserID)
	case r.URL.Path == "/ocs/v2.php/core/apppassword" && r.Method == http.MethodDelete:
		s.mu.Lock()
		delete(s.passwords, pass)
		s.revoked++
		s.mu.Unlock()
		fmt.Fprint(w, `{}`)
	case strings.HasPrefix(r.URL.Path, davRoot):
		s.dav(w, r, strings.Trim(strings.TrimPrefix(r.URL.Path, davRoot), "/"))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *Server) dav(w http.ResponseWriter, r *http.Request, p string) {
	s.mu.Lock()
	if r.Method != "PROPFIND" && r.Method != http.MethodGet && r.Method != http.MethodHead {
		s.writes = append(s.writes, r.Method+" "+p)
		s.mu.Unlock()
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	e, status, cut, hold := s.files[p], s.fail[p], s.cut[p], s.hold[p]
	if status != 0 && (r.Method == http.MethodGet || (e != nil && e.dir)) {
		s.mu.Unlock()
		w.WriteHeader(status)
		return
	}
	if e == nil {
		s.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.Method == "PROPFIND" {
		body := s.listing(p, e, r.Header.Get("Depth") != "0")
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusMultiStatus)
		fmt.Fprint(w, body)
		return
	}
	if r.Method == http.MethodGet {
		s.gets = append(s.gets, p)
	}
	s.mu.Unlock()
	w.Header().Set("ETag", `"`+e.etag+`"`)
	w.Header().Set("Last-Modified", e.mtime.UTC().Format(http.TimeFormat))
	w.Header().Set("Content-Length", strconv.Itoa(len(e.data)))
	if r.Method == http.MethodHead {
		return
	}
	half := len(e.data) / 2
	_, _ = w.Write(e.data[:half])
	if hold != nil {
		w.(http.Flusher).Flush()
		select {
		case <-hold:
		case <-r.Context().Done():
			return
		}
	}
	if cut {
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
	_, _ = w.Write(e.data[half:])
}

func (s *Server) listing(p string, e *entry, children bool) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns">`)
	row := func(p string, e *entry) {
		href := davRoot + "/"
		if p != "" {
			parts := strings.Split(p, "/")
			for i := range parts {
				parts[i] = strings.ReplaceAll(url.PathEscape(parts[i]), "&", "&amp;")
			}
			href += strings.Join(parts, "/")
		}
		b.WriteString(`<d:response><d:href>`)
		if e.dir {
			b.WriteString(strings.TrimRight(href, "/") + `/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype><d:getetag>&quot;dir&quot;</d:getetag>`)
		} else {
			size := fmt.Sprintf(`<d:getcontentlength>%d</d:getcontentlength>`, len(e.data))
			if n, lies := s.claim[p]; lies && n < 0 {
				size = ""
			} else if lies {
				size = fmt.Sprintf(`<d:getcontentlength>%d</d:getcontentlength>`, n)
			}
			fmt.Fprintf(&b, `%s</d:href><d:propstat><d:prop><d:resourcetype/>%s<d:getetag>&quot;%s&quot;</d:getetag><d:getlastmodified>%s</d:getlastmodified><d:getcontenttype>text/html</d:getcontenttype>`,
				href, size, e.etag, e.mtime.UTC().Format(http.TimeFormat))
		}
		b.WriteString(`</d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`)
	}
	row(p, e)
	if children && e.dir {
		var names []string
		for q := range s.files {
			if q != "" && q != p && (path.Dir(q) == p || p == "" && path.Dir(q) == ".") {
				names = append(names, q)
			}
		}
		sort.Strings(names)
		for _, q := range names {
			row(q, s.files[q])
		}
	}
	b.WriteString(`</d:multistatus>`)
	return b.String()
}
