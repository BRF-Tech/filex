// davlog is a logging reverse proxy between Windows' own WebDAV client (the
// WebClient service) and a filex server on the same runner. It writes one
// JSON line per request: the method, the path, the answer and the headers
// that carry WebDAV locking (If, Lock-Token, Timeout, Depth, Overwrite,
// Destination). Never the Authorization header.
package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"sync"
	"time"
)

type line struct {
	At          string `json:"at"`
	Ms          int64  `json:"ms"`
	Method      string `json:"method"`
	Path        string `json:"path"`
	Status      int    `json:"status"`
	Length      int64  `json:"length"`
	If          string `json:"if,omitempty"`
	LockToken   string `json:"lock_token,omitempty"`
	Granted     string `json:"granted,omitempty"`
	Timeout     string `json:"timeout,omitempty"`
	Depth       string `json:"depth,omitempty"`
	Overwrite   string `json:"overwrite,omitempty"`
	Destination string `json:"destination,omitempty"`
	Agent       string `json:"agent,omitempty"`
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(s int) {
	if r.status == 0 {
		r.status = s
	}
	r.ResponseWriter.WriteHeader(s)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func main() {
	listen := flag.String("listen", "127.0.0.1:18081", "address to listen on")
	target := flag.String("target", "http://127.0.0.1:18080", "the filex server")
	out := flag.String("out", "requests.jsonl", "the log file")
	flag.Parse()
	u, err := url.Parse(*target)
	if err != nil {
		log.Fatal(err)
	}
	f, err := os.OpenFile(*out, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		log.Fatal(err)
	}
	var mu sync.Mutex
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	// The Host the client used goes through as it is: a WebDAV server reads
	// Destination and If against it.
	p := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.Out.URL.Scheme, r.Out.URL.Host = u.Scheme, u.Host
		r.Out.Host = r.In.Host
	}}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		l := line{
			At: start.Format("15:04:05.000"), Method: r.Method, Path: r.URL.Path, Length: r.ContentLength,
			If: r.Header.Get("If"), LockToken: r.Header.Get("Lock-Token"), Timeout: r.Header.Get("Timeout"),
			Depth: r.Header.Get("Depth"), Overwrite: r.Header.Get("Overwrite"),
			Destination: r.Header.Get("Destination"), Agent: r.UserAgent(),
		}
		rec := &recorder{ResponseWriter: w}
		p.ServeHTTP(rec, r)
		l.Status, l.Granted, l.Ms = rec.status, w.Header().Get("Lock-Token"), time.Since(start).Milliseconds()
		mu.Lock()
		defer mu.Unlock()
		_ = enc.Encode(l)
	})
	log.Fatal(http.ListenAndServe(*listen, h))
}
