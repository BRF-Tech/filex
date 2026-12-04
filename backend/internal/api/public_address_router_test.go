package api_test

// Task #408: the install's public address - the panel's setting, and what an
// install nobody configured does meanwhile.
//
// ⚠⚠ The rule these tests hold: while nobody named the address, a link handed
// back in the same response to the signed-in person who asked for it may take
// the address that person reached filex at (the share dialog no longer shows
// http://localhost:5212). A link that LEAVES the request - every e-mail, and
// anything an anonymous request makes - never does: the Host header and the
// forwarded headers are the sender's word, and a link built on them and mailed
// to somebody else is Host header injection (a password-reset link pointing
// at the attacker's server).
//
// The forged headers below come from the test client, a loopback peer: the
// trusted proxy of the default set. That is the strongest case - filex
// BELIEVES them (the socket and share answers prove it) - and they still must
// not reach a mail.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/clientip"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/mailer"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

const (
	evilHost  = "evil.example"
	evilProxy = "evil-forwarded.example"
	evilRFC   = "evil-rfc7239.example"
)

// forge puts a forged Host and every forwarded header on req.
func forge(req *http.Request) *http.Request {
	req.Host = evilHost
	req.Header.Set("X-Forwarded-Host", evilProxy)
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("Forwarded", "host="+evilRFC+";proto=https")
	return req
}

func assertNoForgedHost(t *testing.T, got, what string) {
	t.Helper()
	for _, h := range []string{evilHost, evilProxy, evilRFC, "evil"} {
		assert.NotContains(t, got, h, "%s carries a forged host:\n%s", what, got)
	}
}

type addrEnv struct {
	srv    *httptest.Server
	client *http.Client
	store  db.Store
	sink   *addrMailSink
	st     *model.Storage
	root   string
	admin  *model.User
}

// newAddrEnv is an install nobody told its address (no FILEX_PUBLIC_URL, no
// public_url, nothing on the panel), with a real mailer and a local storage.
func newAddrEnv(t *testing.T) *addrEnv {
	t.Helper()
	set, err := clientip.ParseList("loopback")
	require.NoError(t, err)
	t.Cleanup(clientip.SetSource(func() *clientip.Set { return set }))

	e := &addrEnv{sink: newAddrMailSink(t), root: t.TempDir()}
	drv := &local.Driver{}
	require.NoError(t, drv.Init(context.Background(), map[string]any{"root": e.root}))
	var stID int64
	e.srv, e.client, e.store = testutil.NewTestServerWith(t, func(c *config.Config) {
		c.PublicURL, c.PublicURLSet, c.PublicURLFrom = config.DefaultPublicURL, false, ""
	}, func(d *api.Deps) {
		d.StorageResolver = func(id int64) (storage.Driver, error) {
			if id == stID {
				return drv, nil
			}
			return nil, fmt.Errorf("unknown storage %d", id)
		}
		d.Mailer = e.sink.mailer(t, d.Store)
	})
	ctx := context.Background()
	e.st, err = e.store.CreateStorage(ctx, &model.Storage{
		Name: "main", Driver: "local", MountPath: "/main", Enabled: true,
		ConfigJSON: json.RawMessage(`{"root":"` + strings.ReplaceAll(e.root, `\`, `\\`) + `"}`),
	})
	require.NoError(t, err)
	stID = e.st.ID

	email, pw := testutil.SeedAdmin(t, e.store)
	testutil.LoginAs(t, e.srv, e.client, email, pw)
	e.admin, err = e.store.GetUserByEmail(ctx, email)
	require.NoError(t, err)
	return e
}

func (e *addrEnv) node(t *testing.T, name string, typ model.NodeType) *model.Node {
	t.Helper()
	if typ == model.NodeTypeDirectory {
		require.NoError(t, os.MkdirAll(filepath.Join(e.root, name), 0o755))
	} else {
		require.NoError(t, os.WriteFile(filepath.Join(e.root, name), []byte("hello"), 0o644))
	}
	n, err := e.store.CreateNode(context.Background(), &model.Node{
		StorageID: e.st.ID, Name: name, Path: "/" + name, PathHash: pathkey.Hash(e.st.ID, "/"+name), Type: typ,
	})
	require.NoError(t, err)
	return n
}

// call sends a signed-in request with the forged headers.
func (e *addrEnv) call(t *testing.T, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		rd = bytes.NewReader(raw)
	}
	req := forge(testutil.RequestAsHost(t, e.srv, e.client, method, path, evilHost, rd))
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]any{"_raw": string(raw)}
	}
	return resp.StatusCode, out
}

func TestPublicAddress_AForgedHostNeverReachesAnEmail(t *testing.T) {
	e := newAddrEnv(t)

	// ── The echo: believed, because it goes back to its own sender. ──
	code, ws := e.call(t, http.MethodPost, "/api/files/ws-ticket", nil)
	require.Equal(t, http.StatusOK, code, "%v", ws)
	assert.Equal(t, "wss://"+evilProxy+"/api/ws", ws["ws_url"],
		"the socket address follows the trusted proxy's headers: the forged ones ARE believed here")

	file := e.node(t, "report.pdf", model.NodeTypeFile)
	code, created := e.call(t, http.MethodPost, "/api/files/share", map[string]any{"node_id": file.ID})
	require.Equal(t, http.StatusOK, code, "%v", created)
	token, _ := created["token"].(string)
	require.NotEmpty(t, token)
	assert.Equal(t, "https://"+evilProxy+"/s/"+token, created["url"],
		"the share dialog shows the address its own sender reached filex at")

	// ── 1. Share by e-mail, from the same signed-in sender. ──
	code, out := e.call(t, http.MethodPost, "/api/files/permissions/share-mail",
		map[string]any{"share": token, "email": "friend@example.test", "locale": "en"})
	require.Equal(t, http.StatusOK, code, "%v", out)
	got := e.sink.only(t)
	assertNoForgedHost(t, got, "the share e-mail")
	assert.Contains(t, got, config.DefaultPublicURL+"/s/"+token, "unset: the mail keeps the built-in address, as before 0.64")

	// ── 2. An account made by an administrator, with its invitation. ──
	code, out = e.call(t, http.MethodPost, "/api/admin/users",
		map[string]any{"email": "newcomer@example.test", "role": "user", "send_invite": true})
	require.Equal(t, http.StatusOK, code, "%v", out)
	got = e.sink.only(t)
	assertNoForgedHost(t, got, "the account invitation")
	assert.Contains(t, got, config.DefaultPublicURL+"/admin/")

	// ── 3. An anonymous upload to a file request: the owner's notice. ──
	inbox := e.node(t, "inbox", model.NodeTypeDirectory)
	drop, err := share.NewService(e.store).Create(context.Background(), share.CreateOpts{
		NodeID: inbox.ID, Kind: model.ShareKindDrop, CreatedBy: &e.admin.ID,
	})
	require.NoError(t, err)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file[]", "hello.txt")
	require.NoError(t, err)
	_, _ = io.WriteString(part, "hello world")
	require.NoError(t, mw.Close())
	req, err := http.NewRequest(http.MethodPost, e.srv.URL+"/d/"+drop.Token, &body)
	require.NoError(t, err)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(forge(req))
	require.NoError(t, err)
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, "%s", raw)
	got = e.sink.only(t)
	assertNoForgedHost(t, got, "the file-request notice")
	assert.Contains(t, got, config.DefaultPublicURL+"/admin/")
}

// Admin → Settings → General → Public address: the suggestion is the address
// the administrator reached filex at, never saved by itself; saved, it applies
// at once - the next link and the next e-mail take it, a forged Host does not
// move either - and the change is in the audit log.
func TestPublicAddress_ThePanelsSettingAppliesAtOnce(t *testing.T) {
	e := newAddrEnv(t)

	code, view := e.call(t, http.MethodGet, "/api/admin/public-address", nil)
	require.Equal(t, http.StatusOK, code, "%v", view)
	assert.Equal(t, false, view["set"])
	assert.Equal(t, "", view["source"])
	assert.Equal(t, config.DefaultPublicURL, view["url"])
	assert.Equal(t, "https://"+evilProxy, view["suggestion"], "the suggestion is the caller's own address")
	n, err := e.store.GetSetting(context.Background(), "public_url")
	assert.True(t, err != nil || n == "", "a suggestion is never saved by itself")

	code, out := e.call(t, http.MethodPut, "/api/admin/public-address", map[string]any{"url": "https://files.example.com/?x=1"})
	require.Equal(t, http.StatusBadRequest, code)
	assert.Equal(t, "query", out["code"])
	assert.NotEmpty(t, out["message"])

	code, out = e.call(t, http.MethodPut, "/api/admin/settings/public_url", map[string]any{"value": "https://sideways.example"})
	assert.Equal(t, http.StatusBadRequest, code, "the generic settings API does not write the address: %v", out)

	code, view = e.call(t, http.MethodPut, "/api/admin/public-address", map[string]any{"url": "HTTPS://Files.Example.com/"})
	require.Equal(t, http.StatusOK, code, "%v", view)
	assert.Equal(t, true, view["set"])
	assert.Equal(t, "panel", view["source"])
	assert.Equal(t, "https://files.example.com", view["url"])
	assert.Equal(t, "https://files.example.com", view["stored"])

	// The next link and the next mail: the saved address, whatever the Host.
	file := e.node(t, "plan.pdf", model.NodeTypeFile)
	code, created := e.call(t, http.MethodPost, "/api/files/share", map[string]any{"node_id": file.ID})
	require.Equal(t, http.StatusOK, code, "%v", created)
	token, _ := created["token"].(string)
	assert.Equal(t, "https://files.example.com/s/"+token, created["url"])
	code, _ = e.call(t, http.MethodPost, "/api/files/permissions/share-mail",
		map[string]any{"share": token, "email": "friend@example.test", "locale": "en"})
	require.Equal(t, http.StatusOK, code)
	got := e.sink.only(t)
	assertNoForgedHost(t, got, "the share e-mail")
	assert.Contains(t, got, "https://files.example.com/s/"+token)

	// The capabilities answer says it is set: the banner goes.
	code, caps := e.call(t, http.MethodGet, "/api/capabilities", nil)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, true, caps["public_url_configured"], "%v", caps)

	rows, err := e.store.ListAuditRecent(context.Background(), 50)
	require.NoError(t, err)
	var found *model.AuditEntry
	for _, r := range rows {
		if r.Action == "public_address.update" {
			found = r
			break
		}
	}
	require.NotNil(t, found, "the change is in the audit log")
	assert.Equal(t, "https://files.example.com", found.Metadata["after"])
	assert.Equal(t, "", found.Metadata["before"])

	// Cleared: back to the built-in address and the banner.
	code, view = e.call(t, http.MethodPut, "/api/admin/public-address", map[string]any{"url": ""})
	require.Equal(t, http.StatusOK, code, "%v", view)
	assert.Equal(t, false, view["set"])
	assert.Equal(t, config.DefaultPublicURL, view["url"])
}

// FILEX_PUBLIC_URL / public_url pin the address: the panel shows it read-only
// with its source, and a change there is refused.
func TestPublicAddress_ADeploymentAddressIsReadOnlyOnThePanel(t *testing.T) {
	srv, client, store := testutil.NewTestServerWith(t, func(c *config.Config) {
		c.PublicURL, c.PublicURLSet, c.PublicURLFrom = "https://pinned.example.com", true, config.PublicURLFromEnv
	}, nil)
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)

	do := func(method string, body any) (int, map[string]any) {
		var rd io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rd = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, srv.URL+"/api/admin/public-address", rd)
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		var out map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
		return resp.StatusCode, out
	}
	code, view := do(http.MethodGet, nil)
	require.Equal(t, http.StatusOK, code, "%v", view)
	assert.Equal(t, true, view["pinned"])
	assert.Equal(t, "env", view["source"])
	assert.Equal(t, "https://pinned.example.com", view["url"])
	assert.Equal(t, "", view["suggestion"], "nothing to suggest while it is pinned")

	code, out := do(http.MethodPut, map[string]any{"url": "https://other.example.com"})
	assert.Equal(t, http.StatusConflict, code, "%v", out)
	assert.Equal(t, "public_address_pinned", out["error"])
}

// ───────────────────────── in-process SMTP sink ─────────────────────────

// addrMailSink keeps every message it receives, so the assertions read the
// bytes a recipient gets.
type addrMailSink struct {
	addr string
	mu   sync.Mutex
	msgs []string
}

func newAddrMailSink(t *testing.T) *addrMailSink {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	s := &addrMailSink{addr: ln.Addr().String()}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s
}

func (s *addrMailSink) serve(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	say := func(l string) { _, _ = fmt.Fprintf(c, "%s\r\n", l) }
	say("220 sink ESMTP")
	var body strings.Builder
	inData := false
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if inData {
			if line == "." {
				inData = false
				s.mu.Lock()
				s.msgs = append(s.msgs, body.String())
				s.mu.Unlock()
				body.Reset()
				say("250 2.0.0 Ok")
				continue
			}
			body.WriteString(line + "\r\n")
			continue
		}
		switch strings.ToUpper(strings.SplitN(line, " ", 2)[0]) {
		case "EHLO", "HELO":
			say("250-sink")
			say("250 8BITMIME")
		case "DATA":
			inData = true
			say("354 End data with <CR><LF>.<CR><LF>")
		case "QUIT":
			say("221 Bye")
			return
		default:
			say("250 2.0.0 Ok")
		}
	}
}

func (s *addrMailSink) mailer(t *testing.T, store db.Store) *mailer.Service {
	t.Helper()
	ctx := context.Background()
	host, port, err := net.SplitHostPort(s.addr)
	require.NoError(t, err)
	for k, v := range map[string]string{
		mailer.KeyHost: host, mailer.KeyPort: port,
		mailer.KeyFrom: "filex@example.test", mailer.KeyTLS: "none",
	} {
		require.NoError(t, store.UpsertSetting(ctx, k, v))
	}
	m := mailer.New(store)
	require.NoError(t, m.Verify(ctx))
	return m
}

// only is the one message received since the last call, decoded: its
// headers and every text part, quoted-printable and base64 undone.
func (s *addrMailSink) only(t *testing.T) string {
	t.Helper()
	s.mu.Lock()
	msgs := s.msgs
	s.msgs = nil
	s.mu.Unlock()
	require.Len(t, msgs, 1, "expected exactly one e-mail")
	return decodeMail(t, msgs[0])
}

func decodeMail(t *testing.T, raw string) string {
	t.Helper()
	m, err := mail.ReadMessage(strings.NewReader(raw))
	require.NoError(t, err)
	var out strings.Builder
	for k, vs := range m.Header {
		out.WriteString(k + ": " + strings.Join(vs, ", ") + "\n")
	}
	var walk func(ct, cte string, r io.Reader)
	walk = func(ct, cte string, r io.Reader) {
		mt, params, err := mime.ParseMediaType(ct)
		if err == nil && strings.HasPrefix(mt, "multipart/") {
			mr := multipart.NewReader(r, params["boundary"])
			for {
				p, err := mr.NextPart()
				if err != nil {
					return
				}
				walk(p.Header.Get("Content-Type"), p.Header.Get("Content-Transfer-Encoding"), p)
			}
		}
		switch strings.ToLower(cte) {
		case "quoted-printable":
			r = quotedprintable.NewReader(r)
		case "base64":
			b, _ := io.ReadAll(r)
			dec, err := decodeBase64Lines(string(b))
			if err == nil {
				out.Write(dec)
				return
			}
			out.Write(b)
			return
		}
		b, _ := io.ReadAll(r)
		out.Write(b)
		out.WriteString("\n")
	}
	walk(m.Header.Get("Content-Type"), m.Header.Get("Content-Transfer-Encoding"), m.Body)
	return out.String()
}

func decodeBase64Lines(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(strings.Join(strings.Fields(s), ""))
}
