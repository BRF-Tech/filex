package handlers_test

// Connecting a phone from a QR code (handlers/device_pair.go), over the real
// router: the whole exchange, and every way in that has to stay shut.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

type phoneSide struct {
	t        *testing.T
	base     string
	host     string
	verifier string
	claim    string
	check    string
}

func newPhone(t *testing.T, base string) *phoneSide {
	return &phoneSide{t: t, base: base, verifier: "phone-verifier-" + randToken(t) + randToken(t)}
}

func (p *phoneSide) post(path string, body map[string]any) (int, map[string]any) {
	p.t.Helper()
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, p.base+path, strings.NewReader(string(raw)))
	require.NoError(p.t, err)
	req.Header.Set("Content-Type", "application/json")
	if p.host != "" {
		req.Host = p.host
	}
	res, err := (&http.Client{}).Do(req)
	require.NoError(p.t, err)
	defer res.Body.Close()
	return res.StatusCode, readMap(p.t, res.Body)
}

func readMap(t *testing.T, r io.Reader) map[string]any {
	t.Helper()
	raw, err := io.ReadAll(r)
	require.NoError(t, err)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out
}

func (p *phoneSide) scan(ticket string) (int, map[string]any) {
	p.t.Helper()
	sum := sha256.Sum256([]byte(p.verifier))
	st, out := p.post("/api/auth/device/claim", map[string]any{
		"ticket": ticket, "challenge": base64.RawURLEncoding.EncodeToString(sum[:]), "name": "filex Android - Pixel 8",
	})
	if st == http.StatusOK {
		p.claim, p.check = out["claim"].(string), out["check"].(string)
	}
	return st, out
}

func (p *phoneSide) collect() (int, map[string]any) {
	return p.post("/api/auth/device/exchange", map[string]any{"claim": p.claim, "verifier": p.verifier})
}

func (p *phoneSide) confirm() (int, map[string]any) {
	return p.post("/api/auth/device/confirm", map[string]any{"claim": p.claim, "verifier": p.verifier})
}

// browserCall is a request from the browser that shows the code.
func browserCall(t *testing.T, c *http.Client, method, u string, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, u, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	return res.StatusCode, readMap(t, res.Body)
}

func ticketIn(t *testing.T, started map[string]any) string {
	t.Helper()
	link, err := url.Parse(started["link"].(string))
	require.NoError(t, err)
	require.Equal(t, "filex", link.Scheme)
	require.Equal(t, "connect", link.Host)
	require.NotEmpty(t, link.Query().Get("server"))
	ticket := link.Query().Get("ticket")
	require.Len(t, ticket, 43)
	return ticket
}

func startCode(t *testing.T, c *http.Client, base string) (id, ticket string, out map[string]any) {
	t.Helper()
	st, out := browserCall(t, c, http.MethodPost, base+"/api/auth/device/start", "")
	require.Equal(t, http.StatusOK, st, "%v", out)
	return out["id"].(string), ticketIn(t, out), out
}

func tokensOf(t *testing.T, store interface {
	ListAPITokensByUser(context.Context, int64) ([]*model.APIToken, error)
}, uid int64) []*model.APIToken {
	t.Helper()
	rows, err := store.ListAPITokensByUser(context.Background(), uid)
	require.NoError(t, err)
	return rows
}

func TestDevicePair_APhoneConnectsAndIsDisconnected(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	c, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "qr@test.local")

	id, ticket, started := startCode(t, c, srv.URL)
	assert.Contains(t, started["qr_svg"], "<svg")
	assert.Equal(t, false, started["loopback"], "the address in the code is the server's public one")
	at := srv.URL + "/api/auth/device/" + id
	_, out := browserCall(t, c, http.MethodGet, at, "")
	assert.Equal(t, "waiting", out["state"])

	phone := newPhone(t, srv.URL)
	st, out := phone.scan(ticket)
	require.Equal(t, http.StatusOK, st, "%v", out)
	assert.Equal(t, "qr@test.local", out["email"], "the phone asks about the account by name")
	assert.NotContains(t, out, "person", "the account's full name is not told before the person allowed the phone")
	assert.Len(t, phone.check, 2)

	st, out = phone.collect()
	assert.Equal(t, http.StatusAccepted, st, "nothing before the browser allows it")
	assert.Nil(t, out["token"])
	assert.Empty(t, tokensOf(t, store, uid), "a scan mints nothing")

	_, out = browserCall(t, c, http.MethodGet, at, "")
	assert.Equal(t, "claimed", out["state"])
	assert.Equal(t, "filex Android - Pixel 8", out["name"])
	assert.NotContains(t, out, "check", "which number is right is the phone's to say")
	choices := out["choices"].([]any)
	assert.Len(t, choices, 3)
	assert.Contains(t, choices, phone.check)

	_, out = browserCall(t, c, http.MethodPost, at+"/allow", `{"check":"`+phone.check+`"}`)
	assert.Equal(t, "allowed", out["state"])
	assert.Empty(t, tokensOf(t, store, uid), "the key is made when the phone confirms it")

	st, _ = phone.confirm()
	assert.Equal(t, http.StatusBadRequest, st, "nothing was handed over to confirm")

	st, out = phone.collect()
	require.Equal(t, http.StatusOK, st, "%v", out)
	key := out["token"].(string)
	// Until the phone says it has it, it is no key: one lost on the way leaves
	// nothing behind, and the phone asks again.
	assert.Empty(t, tokensOf(t, store, uid))
	code, _ := callWithToken(t, http.MethodGet, srv.URL+"/api/auth/me", key, "")
	assert.Equal(t, http.StatusUnauthorized, code)
	_, out = browserCall(t, c, http.MethodGet, at, "")
	assert.Equal(t, "allowed", out["state"], "the browser does not say connected yet")
	st, out = phone.collect()
	require.Equal(t, http.StatusOK, st)
	assert.Equal(t, key, out["token"], "asked again, the same answer")
	for range 2 {
		st, out = phone.confirm()
		require.Equal(t, http.StatusOK, st, "%v", out)
	}
	row := onlyDesktopToken(t, store, uid)
	assert.Equal(t, model.TokenKindUser, row.Kind)
	assert.Equal(t, model.TokenSourceDesktop, row.Source)
	assert.Equal(t, "read,write,delete,comments:rw", row.Scopes, "what the app gets when it signs in through a browser, no more")
	assert.Equal(t, "filex Android - Pixel 8", row.Label)

	st, _ = phone.collect()
	assert.Equal(t, http.StatusGone, st, "a confirmed key is not handed over again")

	_, out = browserCall(t, c, http.MethodGet, at, "")
	assert.Equal(t, "connected", out["state"])
	assert.EqualValues(t, row.ID, out["token_id"])

	code, body := callWithToken(t, http.MethodGet, srv.URL+"/api/auth/me", key, "")
	require.Equal(t, http.StatusOK, code, body)
	st, _ = browserCall(t, c, http.MethodDelete, srv.URL+"/api/tokens/"+itoa(row.ID), "")
	require.Less(t, st, 300)
	code, _ = callWithToken(t, http.MethodGet, srv.URL+"/api/auth/me", key, "")
	assert.Equal(t, http.StatusUnauthorized, code, "Disconnect signs the phone out")
}

func TestDevicePair_ACodeIsForOnePhone(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	c, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "qr2@test.local")
	id, ticket, _ := startCode(t, c, srv.URL)

	st, out := newPhone(t, srv.URL).post("/api/auth/device/claim", map[string]any{"ticket": ticket, "challenge": "short"})
	assert.Equal(t, http.StatusBadRequest, st, "%v", out)

	first, second := newPhone(t, srv.URL), newPhone(t, srv.URL)
	st, _ = first.scan(ticket)
	require.Equal(t, http.StatusOK, st, "a broken request did not spend the code")
	st, out = second.scan(ticket)
	assert.Equal(t, http.StatusConflict, st)
	assert.Equal(t, "device_code_used", out["error"])

	st, out = second.scan("not-a-ticket")
	assert.Equal(t, http.StatusGone, st)
	assert.Equal(t, "device_code_expired", out["error"])

	// Whoever saw the claim but holds another verifier ends the pairing and
	// gets nothing, also after an Allow.
	_, _ = browserCall(t, c, http.MethodPost, srv.URL+"/api/auth/device/"+id+"/allow", `{"check":"`+first.check+`"}`)
	thief := newPhone(t, srv.URL)
	thief.claim = first.claim
	st, _ = thief.collect()
	assert.Equal(t, http.StatusForbidden, st)
	st, _ = first.collect()
	assert.Equal(t, http.StatusForbidden, st)
	assert.Empty(t, tokensOf(t, store, uid))
}

func TestDevicePair_EitherSideCanSayNo(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	c, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "qr3@test.local")

	id, ticket, _ := startCode(t, c, srv.URL)
	phone := newPhone(t, srv.URL)
	phone.scan(ticket)
	_, out := browserCall(t, c, http.MethodDelete, srv.URL+"/api/auth/device/"+id, "")
	assert.Equal(t, "refused", out["state"])
	st, out := phone.collect()
	assert.Equal(t, http.StatusForbidden, st)
	assert.Equal(t, "device_refused", out["error"])

	id, ticket, _ = startCode(t, c, srv.URL)
	phone = newPhone(t, srv.URL)
	phone.scan(ticket)
	st, _ = phone.post("/api/auth/device/leave", map[string]any{"claim": phone.claim, "verifier": phone.verifier})
	assert.Equal(t, http.StatusOK, st)
	_, out = browserCall(t, c, http.MethodPost, srv.URL+"/api/auth/device/"+id+"/allow", `{"check":"`+phone.check+`"}`)
	assert.Equal(t, "refused", out["state"], "an Allow after the phone said no allows nothing")
	assert.Empty(t, tokensOf(t, store, uid))
}

// The phone asks again while its first question is on the way: one key.
func TestDevicePair_ConfirmedTwiceAtOnceIsOneKey(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	c, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "qr-twice@test.local")
	id, ticket, _ := startCode(t, c, srv.URL)
	phone := newPhone(t, srv.URL)
	phone.scan(ticket)
	browserCall(t, c, http.MethodPost, srv.URL+"/api/auth/device/"+id+"/allow", `{"check":"`+phone.check+`"}`)
	st, _ := phone.collect()
	require.Equal(t, http.StatusOK, st)

	body := `{"claim":"` + phone.claim + `","verifier":"` + phone.verifier + `"}`
	answers := make(chan int, 8)
	for range cap(answers) {
		go func() {
			res, err := http.Post(srv.URL+"/api/auth/device/confirm", "application/json", strings.NewReader(body))
			if err != nil {
				answers <- 0
				return
			}
			res.Body.Close()
			answers <- res.StatusCode
		}()
	}
	for range cap(answers) {
		assert.Contains(t, []int{http.StatusOK, http.StatusAccepted}, <-answers)
	}
	st, _ = phone.confirm()
	assert.Equal(t, http.StatusOK, st)
	assert.Len(t, tokensOf(t, store, uid), 1)
}

// A person who presses without looking is wrong two times in three, and wrong
// once is the end of it.
func TestDevicePair_AWrongNumberEndsIt(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	c, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "qr-wrong@test.local")
	id, ticket, _ := startCode(t, c, srv.URL)
	at := srv.URL + "/api/auth/device/" + id
	phone := newPhone(t, srv.URL)
	phone.scan(ticket)
	_, out := browserCall(t, c, http.MethodGet, at, "")
	seen := map[any]bool{}
	wrong := ""
	for _, n := range out["choices"].([]any) {
		seen[n] = true
		if n != phone.check {
			wrong = n.(string)
		}
	}
	assert.Len(t, seen, 3, "three different numbers")

	_, out = browserCall(t, c, http.MethodPost, at+"/allow", `{"check":"`+wrong+`"}`)
	assert.Equal(t, "refused", out["state"])
	assert.Equal(t, "wrong_number", out["reason"])
	_, out = browserCall(t, c, http.MethodPost, at+"/allow", `{"check":"`+phone.check+`"}`)
	assert.Equal(t, "refused", out["state"], "there is no second pick")
	st, _ := phone.collect()
	assert.Equal(t, http.StatusForbidden, st)
	assert.Empty(t, tokensOf(t, store, uid))
}

// A pairing is the session's that started it: once that session is over, or the
// password is another, the phone gets nothing, wherever it had got to.
func TestDevicePair_EndsWithTheSessionThatStartedIt(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	password := func(c *http.Client) {
		st, out := browserCall(t, c, http.MethodPost, srv.URL+"/api/auth/password",
			`{"current_password":"`+desktopPW+`","new_password":"Another-Passw0rd-1"}`)
		require.Less(t, st, 300, "%v", out)
	}
	for name, end := range map[string]func(c *http.Client, uid int64, email string){
		"signed out": func(c *http.Client, _ int64, _ string) {
			st, _ := browserCall(t, c, http.MethodPost, srv.URL+"/api/auth/logout", "")
			require.Equal(t, http.StatusOK, st)
		},
		"password changed here": func(c *http.Client, _ int64, _ string) { password(c) },
		"password changed in another browser": func(_ *http.Client, _ int64, email string) {
			password(signInAgain(t, srv.URL, email))
		},
		"every session ended": func(_ *http.Client, uid int64, _ string) {
			require.NoError(t, store.DeleteSessionsForUser(context.Background(), uid, ""))
		},
	} {
		for _, at := range []string{"scanning", "collecting", "confirming"} {
			t.Run(name+" before "+at, func(t *testing.T) {
				email := "qr-" + randToken(t)[:10] + "@test.local"
				c, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, strings.ToLower(email))
				id, ticket, _ := startCode(t, c, srv.URL)
				phone := newPhone(t, srv.URL)
				if at == "scanning" {
					end(c, uid, strings.ToLower(email))
					st, _ := phone.scan(ticket)
					assert.Equal(t, http.StatusGone, st)
					return
				}
				st, _ := phone.scan(ticket)
				require.Equal(t, http.StatusOK, st)
				browserCall(t, c, http.MethodPost, srv.URL+"/api/auth/device/"+id+"/allow", `{"check":"`+phone.check+`"}`)
				if at == "confirming" {
					st, _ = phone.collect()
					require.Equal(t, http.StatusOK, st)
				}
				end(c, uid, strings.ToLower(email))
				if at == "confirming" {
					st, _ = phone.confirm()
				} else {
					st, _ = phone.collect()
				}
				assert.Equal(t, http.StatusForbidden, st)
				assert.Empty(t, tokensOf(t, store, uid))
			})
		}
	}
}

func signInAgain(t *testing.T, base, email string) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	c := &http.Client{Jar: jar}
	st, out := browserCall(t, c, http.MethodPost, base+"/api/auth/login", `{"email":"`+email+`","password":"`+desktopPW+`"}`)
	require.Equal(t, http.StatusOK, st, "%v", out)
	return c
}

// The same person signed in elsewhere does not answer for this browser.
func TestDevicePair_AnotherSessionOfThePersonDoesNotAllow(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	c, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "qr-two@test.local")
	second := signInAgain(t, srv.URL, "qr-two@test.local")
	id, ticket, _ := startCode(t, c, srv.URL)
	phone := newPhone(t, srv.URL)
	phone.scan(ticket)
	st, _ := browserCall(t, second, http.MethodPost, srv.URL+"/api/auth/device/"+id+"/allow", `{"check":"`+phone.check+`"}`)
	assert.Equal(t, http.StatusGone, st)
	st, _ = phone.collect()
	assert.Equal(t, http.StatusAccepted, st)
	assert.Empty(t, tokensOf(t, store, uid))
}

func TestDevicePair_OnlyThePersonsOwnBrowser(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	c, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "qr4@test.local")
	other, _, _ := desktopSession(t, srv.URL, store, model.RoleAdmin, "qr4-other@test.local")
	id, ticket, _ := startCode(t, c, srv.URL)
	phone := newPhone(t, srv.URL)
	phone.scan(ticket)
	at := srv.URL + "/api/auth/device/" + id

	// Another account, an administrator too, does not know the code.
	for _, m := range []string{http.MethodGet, http.MethodDelete} {
		st, _ := browserCall(t, other, m, at, "")
		assert.Equal(t, http.StatusGone, st, m)
	}
	st, _ := browserCall(t, other, http.MethodPost, at+"/allow", `{"check":"`+phone.check+`"}`)
	assert.Equal(t, http.StatusGone, st)

	// Nobody signed in, and an API key.
	anon := &http.Client{}
	st, _ = browserCall(t, anon, http.MethodPost, srv.URL+"/api/auth/device/start", "")
	assert.Equal(t, http.StatusUnauthorized, st)
	_, _, tok := desktopPair(t, srv.URL, postWith(t, c))
	for _, call := range [][2]string{{http.MethodPost, srv.URL + "/api/auth/device/start"}, {http.MethodGet, at}, {http.MethodPost, at + "/allow"}, {http.MethodDelete, at}} {
		code, body := callWithToken(t, call[0], call[1], tok, `{"check":"`+phone.check+`"}`)
		assert.Equal(t, http.StatusForbidden, code, "%s %s", call[0], call[1])
		assert.Contains(t, body, "session_required")
	}
	st, _ = phone.collect()
	assert.Equal(t, http.StatusAccepted, st, "still nobody's yes")
	assert.Len(t, tokensOf(t, store, uid), 1, "the desktop's own key only")
}

func TestDevicePair_TheKeyFollowsTheAccount(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	ctx := context.Background()

	viewer, vid, _ := desktopSession(t, srv.URL, store, model.RoleViewer, "qr-viewer@test.local")
	id, ticket, _ := startCode(t, viewer, srv.URL)
	phone := newPhone(t, srv.URL)
	phone.scan(ticket)
	browserCall(t, viewer, http.MethodPost, srv.URL+"/api/auth/device/"+id+"/allow", `{"check":"`+phone.check+`"}`)
	st, _ := phone.collect()
	require.Equal(t, http.StatusOK, st)
	st, _ = phone.confirm()
	require.Equal(t, http.StatusOK, st)
	assert.Equal(t, "read,write,comments:rw", onlyDesktopToken(t, store, vid).Scopes, "a viewer's phone is a viewer's")

	// Closed between the Allow and the confirmation: nothing is minted.
	c, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "qr-closed@test.local")
	id, ticket, _ = startCode(t, c, srv.URL)
	phone = newPhone(t, srv.URL)
	phone.scan(ticket)
	browserCall(t, c, http.MethodPost, srv.URL+"/api/auth/device/"+id+"/allow", `{"check":"`+phone.check+`"}`)
	st, _ = phone.collect()
	require.Equal(t, http.StatusOK, st)
	require.NoError(t, store.SetUserEnabled(ctx, uid, false))
	st, _ = phone.confirm()
	assert.Equal(t, http.StatusForbidden, st)
	assert.Empty(t, tokensOf(t, store, uid))
}

func TestDevicePair_ClaimsAreRateLimited(t *testing.T) {
	srv, _, _ := testutil.NewTestServer(t)
	phone := newPhone(t, srv.URL)
	last := 0
	for i := 0; i < 40 && last != http.StatusTooManyRequests; i++ {
		last, _ = phone.scan("guess-" + randToken(t))
	}
	assert.Equal(t, http.StatusTooManyRequests, last)
}

// A code belongs to the address it was shown at: at another tenant's, and at
// the platform's, it is unknown, and the QR names the tenant's own address.
func TestDevicePair_ACodeStaysInItsTenant(t *testing.T) {
	f := mtoServer(t)
	acme := f.browser(t, mtoAcme)
	acme.signIn("ada@acme.local", "")
	st, started := acme.json(http.MethodPost, "/api/auth/device/start", map[string]any{})
	require.Equal(t, http.StatusOK, st, "%v", started)
	link, err := url.Parse(started["link"].(string))
	require.NoError(t, err)
	assert.Equal(t, "https://"+mtoAcme, link.Query().Get("server"))
	ticket := ticketIn(t, started)

	for _, host := range []string{mtoBeta, mtoPlatform} {
		stray := newPhone(t, f.srv.URL)
		stray.host = host
		st, out := stray.scan(ticket)
		assert.Equal(t, http.StatusGone, st, "%s: %v", host, out)
	}
	phone := newPhone(t, f.srv.URL)
	phone.host = mtoAcme
	st, _ = phone.scan(ticket)
	require.Equal(t, http.StatusOK, st, "and the strays did not spend it")

	beta := f.browser(t, mtoBeta)
	beta.signIn("bo@beta.local", "")
	id := started["id"].(string)
	st, _ = beta.json(http.MethodPost, "/api/auth/device/"+id+"/allow", map[string]any{"check": phone.check})
	assert.Equal(t, http.StatusGone, st)
	st, _ = acme.json(http.MethodPost, "/api/auth/device/"+id+"/allow", map[string]any{"check": phone.check})
	assert.Equal(t, http.StatusOK, st)
	phone.host = mtoBeta
	st, _ = phone.collect()
	assert.Equal(t, http.StatusGone, st, "the key is not collected at another tenant's address")
	phone.host = mtoAcme
	st, _ = phone.collect()
	assert.Equal(t, http.StatusOK, st)
	phone.host = mtoBeta
	st, _ = phone.confirm()
	assert.Equal(t, http.StatusGone, st)
	phone.host = mtoAcme
	st, _ = phone.confirm()
	assert.Equal(t, http.StatusOK, st)
}
