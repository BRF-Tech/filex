package api_test

// Compress on its own: which answers it compresses, and that an answer that
// streams, is taken over or breaks off behaves as it did without it.

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
)

// compressServer runs h below Compress, as the router does.
func compressServer(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(api.Recoverer(api.Compress(h)))
	t.Cleanup(srv.Close)
	return srv
}

// rawAsk sends a request whose answer Go's client hands over as it arrived:
// it only decompresses an answer to an Accept-Encoding it added itself.
func rawAsk(t *testing.T, c *http.Client, method, url string, hdr ...string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	require.NoError(t, err)
	req.Header.Set("Accept-Encoding", "identity")
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := c.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp, body
}

func gunzip(t *testing.T, b []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	require.NoError(t, err)
	out, err := io.ReadAll(zr)
	require.NoError(t, err)
	return out
}

func TestCompress_WhichAnswers(t *testing.T) {
	big := strings.Repeat("filex ", 1000)
	long := strings.Repeat("filexfil", 1<<20) + "+"
	const js, vary = "application/json", "Accept-Encoding"
	for _, tc := range []struct {
		name   string
		path   string
		req    []string // request headers beside Accept-Encoding: gzip
		status int
		hdr    []string // answer headers
		body   string
		gzip   bool
		vary   string
	}{
		{name: "json", hdr: []string{"Content-Type", js}, gzip: true, vary: vary},
		{name: "charset", hdr: []string{"Content-Type", "Text/HTML; charset=utf-8"}, gzip: true, vary: vary},
		{name: "javascript", hdr: []string{"Content-Type", "application/javascript"}, gzip: true, vary: vary},
		{name: "text javascript", hdr: []string{"Content-Type", "text/javascript"}, gzip: true, vary: vary},
		{name: "css", hdr: []string{"Content-Type", "text/css"}, gzip: true, vary: vary},
		{name: "svg", hdr: []string{"Content-Type", "image/svg+xml"}, gzip: true, vary: vary},
		{name: "manifest", hdr: []string{"Content-Type", "application/manifest+json"}, gzip: true, vary: vary},
		{name: "wasm", hdr: []string{"Content-Type", "application/wasm"}, gzip: true, vary: vary},
		{name: "declared length", hdr: []string{"Content-Type", js, "Content-Length", strconv.Itoa(len(big))}, gzip: true, vary: vary},
		{name: "keeps Vary", hdr: []string{"Content-Type", js, "Vary", "Origin"}, gzip: true, vary: "Origin, " + vary},
		{name: "untyped page", body: "<!DOCTYPE html>" + big, gzip: true, vary: vary},

		{name: "client without gzip", req: []string{"Accept-Encoding", "br"}, hdr: []string{"Content-Type", js}, vary: vary},
		{name: "client refuses gzip", req: []string{"Accept-Encoding", "gzip;q=0, *"}, hdr: []string{"Content-Type", js}, vary: vary},
		{name: "any encoding", req: []string{"Accept-Encoding", "*"}, hdr: []string{"Content-Type", js}, gzip: true, vary: vary},
		{name: "range asked", req: []string{"Range", "bytes=0-9"}, hdr: []string{"Content-Type", js}, vary: vary},
		{name: "upgrade", req: []string{"Connection", "Upgrade", "Upgrade", "h2c"}, hdr: []string{"Content-Type", js}},

		{name: "small", body: `{"ok":true}`, hdr: []string{"Content-Type", js}},
		{name: "small, declared", body: `{"ok":true}`, hdr: []string{"Content-Type", js, "Content-Length", "11"}},
		{name: "one byte short", body: big[:1023], hdr: []string{"Content-Type", js}},
		{name: "just enough", body: big[:1024], hdr: []string{"Content-Type", js}, gzip: true, vary: vary},
		{name: "too long to compress each time", body: long, hdr: []string{"Content-Type", "application/wasm", "Content-Length", strconv.Itoa(len(long))}},
		{name: "picture", hdr: []string{"Content-Type", "image/png"}},
		{name: "text", hdr: []string{"Content-Type", "text/plain"}},
		{name: "untyped text"},
		{name: "events", hdr: []string{"Content-Type", "text/event-stream"}},
		{name: "not a 200", status: http.StatusNotFound, hdr: []string{"Content-Type", js}},
		{name: "already encoded", hdr: []string{"Content-Type", js, "Content-Encoding", "br"}},
		{name: "a range", hdr: []string{"Content-Type", js, "Content-Range", "bytes 0-5999/9000"}},
		{name: "ranges offered", hdr: []string{"Content-Type", js, "Accept-Ranges", "bytes"}},
		{name: "ranges refused", hdr: []string{"Content-Type", js, "Accept-Ranges", "none"}},
		{name: "a file", hdr: []string{"Content-Type", js, "Content-Disposition", "inline"}},
		{name: "validated", hdr: []string{"Content-Type", js, "ETag", `"abc"`}},
		{name: "no-transform", hdr: []string{"Content-Type", js, "Cache-Control", "no-cache, no-transform"}},
		{name: "decided by the handler", hdr: []string{"Content-Type", js, "Vary", vary}, vary: vary},

		{name: "sign-in", path: "/api/auth/login", hdr: []string{"Content-Type", js}},
		{name: "oauth", path: "/api/oauth/token", hdr: []string{"Content-Type", js}},
		{name: "agent download", path: "/api/ai/download", hdr: []string{"Content-Type", js}},
		{name: "document server", path: "/api/files/onlyoffice/fetch", hdr: []string{"Content-Type", js}},
		{name: "webdav", path: "/dav/a.json", hdr: []string{"Content-Type", js}},
		{name: "s3", path: "/s3/bucket/a.json", hdr: []string{"Content-Type", js}},
		{name: "a longer name", path: "/s3-Ab12.js", hdr: []string{"Content-Type", js}, gzip: true, vary: vary},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, status := tc.body, tc.status
			if body == "" {
				body = big
			}
			if status == 0 {
				status = http.StatusOK
			}
			srv := compressServer(t, func(w http.ResponseWriter, _ *http.Request) {
				for i := 0; i+1 < len(tc.hdr); i += 2 {
					w.Header().Set(tc.hdr[i], tc.hdr[i+1])
				}
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				// In two writes: the first alone never settles the length. An
				// answer with no type is named by its first write, so in one.
				first := 7
				if tc.hdr == nil {
					first = len(body)
				}
				_, _ = io.WriteString(w, body[:first])
				if first < len(body) {
					_, _ = io.WriteString(w, body[first:])
				}
			})
			resp, got := rawAsk(t, srv.Client(), http.MethodGet, srv.URL+tc.path, append([]string{"Accept-Encoding", "gzip"}, tc.req...)...)
			assert.Equal(t, status, resp.StatusCode)
			assert.Equal(t, tc.vary, strings.Join(resp.Header.Values("Vary"), ", "))
			if !tc.gzip {
				assert.NotEqual(t, "gzip", resp.Header.Get("Content-Encoding"))
				assert.Equal(t, body, string(got))
				return
			}
			require.Equal(t, "gzip", resp.Header.Get("Content-Encoding"))
			assert.Less(t, len(got), len(body))
			assert.Equal(t, body, string(gunzip(t, got)))
			if cl := resp.Header.Get("Content-Length"); cl != "" {
				assert.Equal(t, strconv.Itoa(len(got)), cl, "the length is the compressed one or none")
			}
		})
	}
}

func TestCompress_AMegabyteOfJSONComesBackEqual(t *testing.T) {
	want := listingJSON(10_000)
	require.Greater(t, len(want), 1<<20)
	srv := compressServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		for rest := want; len(rest) > 0; {
			n := min(len(rest), 32<<10)
			_, _ = w.Write(rest[:n])
			rest = rest[n:]
		}
	})
	resp, got := rawAsk(t, srv.Client(), http.MethodGet, srv.URL, "Accept-Encoding", "gzip")
	require.Equal(t, "gzip", resp.Header.Get("Content-Encoding"))
	assert.True(t, bytes.Equal(want, gunzip(t, got)))
}

func TestCompress_HeadAndAnswersWithoutABody(t *testing.T) {
	srv := compressServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/304":
			w.WriteHeader(http.StatusNotModified)
		case "/head":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", "5000")
			w.WriteHeader(http.StatusOK)
		}
	})
	resp, _ := rawAsk(t, srv.Client(), http.MethodHead, srv.URL+"/head", "Accept-Encoding", "gzip")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Empty(t, resp.Header.Get("Content-Encoding"))
	assert.Equal(t, "5000", resp.Header.Get("Content-Length"))
	assert.Equal(t, "Accept-Encoding", resp.Header.Get("Vary"), "a GET would vary")

	for path, status := range map[string]int{"/304": http.StatusNotModified, "/silent": http.StatusOK} {
		resp, body := rawAsk(t, srv.Client(), http.MethodGet, srv.URL+path, "Accept-Encoding", "gzip")
		assert.Equal(t, status, resp.StatusCode, path)
		assert.Empty(t, body, path)
		assert.Empty(t, resp.Header.Get("Content-Encoding"), path)
	}
}

// What a handler flushes is at the client before the handler returns: an event
// stream and a short JSON piece as they are, a compressed answer decodable up
// to there.
func TestCompress_AFlushReachesTheClientAtOnce(t *testing.T) {
	big := strings.Repeat(`{"a":1},`, 500)
	for _, tc := range []struct {
		name, contentType, first string
		gzip, byType             bool
	}{
		{name: "events", contentType: "text/event-stream", first: "data: 1\n\n"},
		{name: "short json", contentType: "application/json", first: `{"a":1}`},
		{name: "short json, http.Flusher", contentType: "application/json", first: `{"a":1}`, byType: true},
		{name: "long json", contentType: "application/json", first: big, gzip: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			release := make(chan struct{})
			srv := compressServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				_, _ = io.WriteString(w, tc.first)
				if tc.byType {
					w.(http.Flusher).Flush()
				} else {
					assert.NoError(t, http.NewResponseController(w).Flush())
				}
				<-release
				_, _ = io.WriteString(w, big)
			})
			done := sync.OnceFunc(func() { close(release) })
			t.Cleanup(done) // runs before the server's Close, which waits for the handler

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
			require.NoError(t, err)
			req.Header.Set("Accept-Encoding", "gzip")
			resp, err := srv.Client().Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()

			var body io.Reader = resp.Body
			if tc.gzip {
				require.Equal(t, "gzip", resp.Header.Get("Content-Encoding"))
				body, err = gzip.NewReader(resp.Body)
				require.NoError(t, err)
			} else {
				require.Empty(t, resp.Header.Get("Content-Encoding"))
			}
			first := make([]byte, len(tc.first))
			_, err = io.ReadFull(body, first)
			require.NoError(t, err, "the flushed piece did not arrive while the handler was running")
			assert.Equal(t, tc.first, string(first))
			done()
			rest, err := io.ReadAll(body)
			require.NoError(t, err)
			assert.Equal(t, big, string(rest))
		})
	}
}

func TestCompress_AWebSocketUpgradeGoesThrough(t *testing.T) {
	srv := compressServer(t, func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if !assert.NoError(t, err) {
			return
		}
		defer func() { _ = c.CloseNow() }()
		assert.NoError(t, c.Write(r.Context(), websocket.MessageText, []byte("hello")))
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, srv.URL, &websocket.DialOptions{HTTPHeader: http.Header{"Accept-Encoding": {"gzip"}}})
	require.NoError(t, err)
	defer func() { _ = c.CloseNow() }()
	_, msg, err := c.Read(ctx)
	require.NoError(t, err)
	assert.Equal(t, "hello", string(msg))
}

// A handler may take the connection over without an Upgrade header; what it
// flushed before is on the wire, and nothing of filex's comes after.
func TestCompress_AHandlerMayTakeTheConnectionOver(t *testing.T) {
	srv := compressServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "held")
		assert.NoError(t, http.NewResponseController(w).Flush())
		conn, rw, err := http.NewResponseController(w).Hijack()
		if !assert.NoError(t, err) {
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("raw")
		_ = rw.Flush()
	})
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetDeadline(time.Now().Add(10*time.Second)))
	_, err = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: x\r\nAccept-Encoding: gzip\r\n\r\n")
	require.NoError(t, err)
	all, err := io.ReadAll(conn)
	require.NoError(t, err)
	assert.Contains(t, string(all), "held")
	assert.True(t, strings.HasSuffix(string(all), "raw"), "%q", all)
}

func TestCompress_AnAnswerCutShortNeverLooksComplete(t *testing.T) {
	big := strings.Repeat("filex ", 50_000)
	for name, h := range map[string]http.HandlerFunc{
		"panic": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, big)
			panic("half way")
		},
		"panic after a flush": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, big)
			_ = http.NewResponseController(w).Flush()
			panic("half way")
		},
		"shorter than declared": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(len(big)+1))
			_, _ = io.WriteString(w, big)
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := compressServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				h(w, r)
			})
			req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
			require.NoError(t, err)
			req.Header.Set("Accept-Encoding", "gzip")
			resp, err := srv.Client().Do(req)
			if err != nil {
				return // the connection broke before the headers were out
			}
			defer resp.Body.Close()
			_, err = io.ReadAll(resp.Body)
			assert.Error(t, err, "the body must break off, not end")
		})
	}
}

func TestCompress_APanicBeforeAnythingWentOutIsA500(t *testing.T) {
	srv := compressServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"half":`)
		panic(errors.New("before the threshold"))
	})
	resp, body := rawAsk(t, srv.Client(), http.MethodGet, srv.URL, "Accept-Encoding", "gzip")
	assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)
	assert.Empty(t, resp.Header.Get("Content-Encoding"))
	assert.JSONEq(t, `{"error":"internal server error"}`, string(body))
}

// The pooled writers do not mix one answer with another.
func TestCompress_ConcurrentAnswersStayApart(t *testing.T) {
	srv := compressServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, strings.Repeat(r.URL.Query().Get("n")+",", 3000))
		if r.URL.Query().Get("panic") != "" {
			panic("gives its writer back too")
		}
	})
	var wg sync.WaitGroup
	for n := range 64 {
		wg.Go(func() {
			if n%8 == 0 {
				if resp, err := srv.Client().Get(srv.URL + "?panic=1&n=x"); err == nil {
					resp.Body.Close()
				}
				return
			}
			resp, err := srv.Client().Get(fmt.Sprintf("%s?n=%d", srv.URL, n)) // decompressed by the client
			if !assert.NoError(t, err) {
				return
			}
			defer resp.Body.Close()
			got, err := io.ReadAll(resp.Body)
			assert.NoError(t, err)
			assert.True(t, resp.Uncompressed)
			assert.Equal(t, strings.Repeat(strconv.Itoa(n)+",", 3000), string(got))
		})
	}
	wg.Wait()
}
