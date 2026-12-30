package mountdav

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/davlogin"
	"github.com/brf-tech/filex/backend/internal/mountfs/mounttest"
)

// webClient asks what Windows' WebDAV client asks, in its order: the sequences
// are those of the WebClient service under Word and Excel (filex-windows-lab run
// 52079799376). It is the drive as the programs of one computer see it.
type webClient struct {
	t *testing.T
	// user, password: what its server asks for, "" where it asks for nothing.
	user, password string
	base           string // http://localhost:1234/secret/

	mu sync.Mutex
	// caches: files are kept after they are read, and one that is there is not
	// read again when it is opened for writing.
	caches bool
	cache  map[string]string
	log    []string
}

func newWebClient(t *testing.T, base string, login *davlogin.Login) *webClient {
	b, err := io.ReadAll(login.Input())
	must(t, err)
	who := strings.Split(string(b), "\n")
	return &webClient{t: t, base: base, user: who[0], password: who[1], cache: map[string]string{}}
}

type reply struct {
	status int
	head   http.Header
	body   string
}

func (c *webClient) at(name string) string { return c.base + url.PathEscape(name) }

func (c *webClient) do(method, name, body string, head map[string]string) reply {
	c.t.Helper()
	r, err := http.NewRequest(method, c.at(name), strings.NewReader(body))
	if err != nil {
		c.t.Error(err)
		return reply{status: 999}
	}
	if c.user != "" {
		r.SetBasicAuth(c.user, c.password)
	}
	for k, v := range head {
		r.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return reply{status: 599, body: err.Error()}
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	out := reply{res.StatusCode, res.Header, string(b)}
	if err != nil {
		out.status = 598 // the content ended early
	}
	c.mu.Lock()
	c.log = append(c.log, fmt.Sprintf("%s %s %d", method, name, out.status))
	c.mu.Unlock()
	return out
}

func (r reply) err(what string) error {
	switch {
	case r.status < 400:
		return nil
	case r.status == http.StatusNotFound:
		return fmt.Errorf("%s: %w", what, fs.ErrNotExist)
	case r.status == http.StatusLocked || r.status == http.StatusForbidden:
		return fmt.Errorf("%s: %d: %w", what, r.status, fs.ErrPermission)
	case r.status == http.StatusPreconditionFailed:
		return fmt.Errorf("%s: %w", what, fs.ErrExist)
	}
	return fmt.Errorf("%s: %d %s", what, r.status, r.body)
}

const allprop = `<?xml version="1.0" encoding="utf-8"?><propfind xmlns="DAV:"><allprop/></propfind>`

func (c *webClient) propfind(name, depth string) reply {
	return c.do("PROPFIND", name, allprop, map[string]string{"Depth": depth})
}

func (c *webClient) lock(name string) (token string, err error) {
	r := c.do("LOCK", name, `<?xml version="1.0"?><lockinfo xmlns="DAV:"><lockscope><exclusive/></lockscope><locktype><write/></locktype><owner><href>PC\ayse</href></owner></lockinfo>`,
		map[string]string{"Timeout": "Second-3600"})
	return r.head.Get("Lock-Token"), r.err("lock " + name)
}

// file is one the program has open. The client works on a copy of its own and
// sends it when the program closes it.
type clientFile struct {
	c     *webClient
	name  string
	token string // locked: open for writing
	b     []byte
	dirty bool
}

func (c *webClient) open(name string, edit, content bool) (*clientFile, error) {
	if err := c.propfind(name, "0").err("open " + name); err != nil {
		return nil, err
	}
	f := &clientFile{c: c, name: name}
	if edit {
		var err error
		if f.token, err = c.lock(name); err != nil {
			return nil, err
		}
	}
	if !content {
		f.dirty = true
		return f, nil
	}
	c.mu.Lock()
	had, ok := c.cache[name]
	c.mu.Unlock()
	if edit && c.caches && ok {
		f.b = []byte(had)
		return f, nil
	}
	r := c.do("GET", name, "", nil)
	if err := r.err("read " + name); err != nil {
		f.unlock()
		return nil, err
	}
	f.b = []byte(r.body)
	c.keep(name, r.body)
	return f, nil
}

func (c *webClient) keep(name, content string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cache[name] = content
}

func (f *clientFile) unlock() {
	if f.token != "" {
		f.c.do("UNLOCK", f.name, "", map[string]string{"Lock-Token": f.token})
	}
}

func (f *clientFile) ReadAt(p []byte, off int64) (int, error) {
	return bytes.NewReader(f.b).ReadAt(p, off)
}

func (f *clientFile) WriteAt(p []byte, off int64) (int, error) {
	if f.token == "" {
		return 0, fs.ErrPermission
	}
	if need := int(off) + len(p); need > len(f.b) {
		f.b = append(f.b, make([]byte, need-len(f.b))...)
	}
	f.dirty = true
	return copy(f.b[off:], p), nil
}

func (f *clientFile) Truncate(size int64) error {
	f.dirty = true
	f.b = append(f.b[:min(int(size), len(f.b))], make([]byte, max(0, int(size)-len(f.b)))...)
	return nil
}

func (f *clientFile) send() error {
	if !f.dirty {
		return nil
	}
	f.dirty = false
	held := map[string]string{"If": "(" + f.token + ")"}
	f.c.do("HEAD", f.name, "", nil)
	if err := f.c.do("PUT", f.name, string(f.b), held).err("write " + f.name); err != nil {
		return err
	}
	f.c.keep(f.name, string(f.b))
	r := f.c.do("PROPPATCH", f.name, `<?xml version="1.0"?><D:propertyupdate xmlns:D="DAV:" xmlns:Z="urn:schemas-microsoft-com:"><D:set><D:prop><Z:Win32LastModifiedTime>Sun, 27 Dec 2026 09:00:00 GMT</Z:Win32LastModifiedTime></D:prop></D:set></D:propertyupdate>`, held)
	return r.err("date " + f.name)
}

func (f *clientFile) Close() error {
	err := f.send()
	f.unlock()
	f.token = ""
	return err
}

func (c *webClient) Read(name string) ([]byte, error) {
	f, err := c.open(name, false, true)
	if err != nil {
		return nil, err
	}
	return f.b, nil
}

func (c *webClient) Create(name string) (mounttest.File, error) {
	switch r := c.propfind(name, "0"); {
	case r.status == http.StatusNotFound:
		if err := c.do("PUT", name, "", nil).err("create " + name); err != nil {
			return nil, err
		}
	case r.status >= 400:
		return nil, r.err("create " + name)
	}
	token, err := c.lock(name)
	if err != nil {
		return nil, err
	}
	return &clientFile{c: c, name: name, token: token, dirty: true}, nil
}

func (c *webClient) Write(name string, content []byte) error {
	f, err := c.Create(name)
	if err != nil {
		return err
	}
	_, err = f.WriteAt(content, 0)
	return errors.Join(err, f.Close())
}

func (c *webClient) Open(name string, edit bool) (mounttest.File, error) {
	f, err := c.open(name, edit, true)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// Rename replaces a file that has the name, as rename(2) does.
func (c *webClient) Rename(from, to string) error { return c.move(from, to, "T", "") }

func (c *webClient) move(from, to, overwrite, token string) error {
	head := map[string]string{"Destination": c.at(to), "Overwrite": overwrite}
	if token != "" {
		head["If"] = "(" + token + ")"
	}
	err := c.do("MOVE", from, "", head).err("rename " + from)
	if err == nil {
		c.mu.Lock()
		if b, ok := c.cache[from]; ok {
			c.cache[to] = b
		} else {
			delete(c.cache, to)
		}
		delete(c.cache, from)
		c.mu.Unlock()
	}
	return err
}

func (c *webClient) Remove(name string) error {
	return c.do("DELETE", name, "", nil).err("delete " + name)
}

// eventually is mounttest.WaitFor for a shorter time.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Errorf("timed out: %s", what)
}
