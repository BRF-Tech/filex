package handlers_test

// Where an SSO sign-in ends (task #372, #371): `return_to` on the SSO start,
// against a real OIDC round (fakeidp) through the provider the Identity
// providers page runs.
//
// ⚠ What these hold, each a way the chain "portal → filex SSO → the app"
// could go wrong: an address that is not on the trusted list (by a prefix, a
// user info part, an encoding) must never be where a sign-in ends; the
// address is bound to the round on the server, so the callback's query cannot
// change it; a browser signed in already never reaches the identity provider;
// a round that opens no session goes back marked `filex_sso=failed` instead
// of stopping in filex; and with no list, the sign-in ends where it always did.

import (
	"context"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/returnto"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/testutil/fakeidp"
)

const ssoPortal = "https://portal.example.test"

// ssoServer is a server whose SSO is the fake provider, with `origins` as
// the trusted return addresses.
func ssoServer(t *testing.T, origins ...string) (*httptest.Server, db.Store, *fakeidp.IdP) {
	t.Helper()
	idp := newAdaIssuer(t, "right-secret")
	srv, admin, store, _, _ := liveServer(t, func(d *api.Deps) {
		d.ReturnOrigins = returnto.NewOrigins(origins)
	})
	status, body := patchProvider(t, admin, srv.URL, "oidc", map[string]any{"enabled": true, "config": map[string]any{
		"issuer": idp.Issuer(), "client_id": "filex", "client_secret": "right-secret",
		"redirect_url": srv.URL + "/api/auth/oidc/callback",
	}})
	require.Equal(t, http.StatusOK, status, "%v", body)
	return srv, store, idp
}

// ssoBrowser is a browser that follows redirects between filex and the identity
// provider, and stops at any other address (the return address).
func ssoBrowser(t *testing.T, srvURL string) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	own, _ := url.Parse(srvURL)
	return &http.Client{Jar: jar, Timeout: 20 * time.Second, CheckRedirect: func(req *http.Request, _ []*http.Request) error {
		if req.URL.Host != own.Host && req.URL.Hostname() != "127.0.0.1" {
			return http.ErrUseLastResponse
		}
		return nil
	}}
}

// ssoStart walks an SSO start and answers the last response (status, its
// Location, its body).
func ssoStart(t *testing.T, c *http.Client, srvURL string, q url.Values) (int, string, string) {
	t.Helper()
	resp, err := c.Get(srvURL + "/api/auth/oidc/start?" + q.Encode())
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Location"), string(raw)
}

// ssoBouncesTo reports whether the 200 page that carries the session cookie
// sends the browser to target (html/template escapes it in the meta refresh).
func ssoBouncesTo(body, target string) bool {
	return strings.Contains(body, `content="0;url=`+html.EscapeString(target)+`"`)
}

func ssoSignedIn(t *testing.T, c *http.Client, srvURL string) bool {
	t.Helper()
	resp, err := c.Get(srvURL + "/api/auth/me")
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func ssoRefusals(t *testing.T, store db.Store) []map[string]any {
	t.Helper()
	rows, _, err := store.ListAuditFiltered(context.Background(), nil, "auth.return_refused", nil, nil, 100, 0)
	require.NoError(t, err)
	var out []map[string]any
	for _, r := range rows {
		out = append(out, r.Entry.Metadata)
	}
	return out
}

func TestSSOReturn_EndsAtTheListedAddressThenSkipsTheProvider(t *testing.T) {
	srv, _, idp := ssoServer(t, ssoPortal)
	browser := ssoBrowser(t, srv.URL)
	target := ssoPortal + "/go/bulwark/continue?c=a%2Fb&n=1"

	status, _, body := ssoStart(t, browser, srv.URL, url.Values{"return_to": {target}})
	require.Equal(t, http.StatusOK, status, body)
	assert.True(t, ssoBouncesTo(body, target), "the round ends at the address, bytes kept: %s", body)
	assert.True(t, ssoSignedIn(t, browser, srv.URL), "the session is open before the browser leaves")
	require.Len(t, idp.Authorizes(), 1)
	assert.Empty(t, idp.Authorizes()[0].Get("prompt"), "no silent round was asked for")

	// Signed in already: straight on, the provider not asked again.
	status, loc, _ := ssoStart(t, browser, srv.URL, url.Values{"return_to": {target}, "silent": {"1"}})
	assert.Equal(t, http.StatusSeeOther, status)
	assert.Equal(t, target, loc)
	assert.Len(t, idp.Authorizes(), 1, "a browser with a session never reaches the identity provider")
}

func TestSSOReturn_SilentRoundWithNobodySignedInGoesBackMarked(t *testing.T) {
	srv, _, idp := ssoServer(t, ssoPortal)
	idp.SetSignedOut(true)
	browser := ssoBrowser(t, srv.URL)

	status, loc, body := ssoStart(t, browser, srv.URL, url.Values{"return_to": {ssoPortal + "/go?x=1"}, "silent": {"1"}})
	require.Equal(t, http.StatusSeeOther, status, body)
	assert.Equal(t, ssoPortal+"/go?x=1&filex_sso=failed", loc, "the chain goes on, marked")
	require.Len(t, idp.Authorizes(), 1)
	assert.Equal(t, "none", idp.Authorizes()[0].Get("prompt"), "silent=1 asks the provider for no form")
	assert.False(t, ssoSignedIn(t, browser, srv.URL), "no session was opened")
}

func TestSSOReturn_AddressesThatAreNotOnTheListEndInFilex(t *testing.T) {
	srv, store, _ := ssoServer(t, ssoPortal)
	for raw, reason := range map[string]string{
		"https://portal.example.test.evil.example/":   returnto.ReasonNotListed,
		"https://evil.example/" + ssoPortal:           returnto.ReasonNotListed,
		"https://portal.example.test:8443/":           returnto.ReasonNotListed,
		"http://portal.example.test/":                 returnto.ReasonScheme,
		"https://evil.example@portal.example.test/":   returnto.ReasonAuthority,
		"https://portal.example.test@evil.example/":   returnto.ReasonAuthority,
		"https://portal.example.test%2f@evil.example": returnto.ReasonAuthority,
		"https://portal.example.test/#x":              returnto.ReasonFragment,
		"https://portal.example.test\\@evil.example/": returnto.ReasonBackslash,
		"//portal.example.test/":                      returnto.ReasonScheme,
		"/\\evil.example/":                            returnto.ReasonBackslash,
		"javascript:alert(1)":                         returnto.ReasonScheme,
	} {
		t.Run(raw, func(t *testing.T) {
			before := len(ssoRefusals(t, store))
			browser := ssoBrowser(t, srv.URL)
			status, loc, body := ssoStart(t, browser, srv.URL, url.Values{"return_to": {raw}})
			require.Equal(t, http.StatusOK, status, "%s %s", loc, body)
			assert.True(t, ssoBouncesTo(body, "/admin/"), "the sign-in ends in filex: %s", body)
			assert.NotContains(t, body, "evil.example")
			rows := ssoRefusals(t, store)
			require.Len(t, rows, before+1, "a refusal writes an audit row")
			assert.Equal(t, reason, rows[0]["reason"])
		})
	}
}

func TestSSOReturn_WithoutAListTheReturnIsIgnored(t *testing.T) {
	srv, store, _ := ssoServer(t)
	browser := ssoBrowser(t, srv.URL)
	status, _, body := ssoStart(t, browser, srv.URL, url.Values{"return_to": {ssoPortal + "/go"}})
	require.Equal(t, http.StatusOK, status)
	assert.True(t, ssoBouncesTo(body, "/admin/"), "today's end: %s", body)
	rows := ssoRefusals(t, store)
	require.Len(t, rows, 1)
	assert.Equal(t, returnto.ReasonNoList, rows[0]["reason"])
}

func TestSSOReturn_ThePanelsOwnPathIsLeftAlone(t *testing.T) {
	srv, store, _ := ssoServer(t, ssoPortal)
	browser := ssoBrowser(t, srv.URL)
	// What the sign-in page has sent on every start: never read, not a refusal.
	status, _, body := ssoStart(t, browser, srv.URL, url.Values{"provider": {"oidc"}, "return_to": {"/explore"}})
	require.Equal(t, http.StatusOK, status)
	assert.True(t, ssoBouncesTo(body, "/admin/"), body)
	assert.Empty(t, ssoRefusals(t, store))
}

func TestSSOReturn_TheCallbacksQueryCannotMoveTheEnd(t *testing.T) {
	srv, _, _ := ssoServer(t, ssoPortal)
	jar, _ := cookiejar.New(nil)
	manual := &http.Client{Jar: jar, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	// filex → the provider → filex's callback, one step at a time.
	resp, err := manual.Get(srv.URL + "/api/auth/oidc/start?" + url.Values{"return_to": {ssoPortal + "/a"}}.Encode())
	require.NoError(t, err)
	_ = resp.Body.Close()
	resp, err = manual.Get(resp.Header.Get("Location"))
	require.NoError(t, err)
	_ = resp.Body.Close()
	cb, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	q := cb.Query()
	q.Set("return_to", "https://evil.example/")
	cb.RawQuery = q.Encode()

	// A second browser carrying the first one's callback has no round of its
	// own: it does not end at the first one's address either.
	other := ssoBrowser(t, srv.URL)
	resp, err = other.Get(cb.String())
	require.NoError(t, err)
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	assert.NotContains(t, string(raw), "portal.example.test", "another browser does not get this round's end")
	assert.NotContains(t, resp.Header.Get("Location"), "portal.example.test")

	// The browser that started it: the address the START named, whatever the
	// callback's query says.
	resp, err = manual.Get(cb.String())
	require.NoError(t, err)
	raw, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
	assert.True(t, ssoBouncesTo(string(raw), ssoPortal+"/a"), string(raw))
	assert.NotContains(t, string(raw), "evil.example")

	// Spent: the same callback again ends in filex (the state was used).
	resp, err = manual.Get(cb.String())
	require.NoError(t, err)
	raw, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	assert.NotContains(t, string(raw)+resp.Header.Get("Location"), "portal.example.test")
}

func TestSSOReturn_TheClosePageNeedsNoList(t *testing.T) {
	srv, _, idp := ssoServer(t)
	browser := ssoBrowser(t, srv.URL)
	status, _, body := ssoStart(t, browser, srv.URL, url.Values{"return_to": {"/api/auth/oidc/done"}})
	require.Equal(t, http.StatusOK, status)
	assert.True(t, ssoBouncesTo(body, "/api/auth/oidc/done"), body)

	resp, err := browser.Get(srv.URL + "/api/auth/oidc/done")
	require.NoError(t, err)
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Content-Type"), "text/html")
	assert.Contains(t, string(raw), `BroadcastChannel("filex-sso")`)
	assert.Contains(t, string(raw), "postMessage(m,location.origin)", "the opener is told on filex's own origin only")
	assert.NotContains(t, string(raw), "token", "nothing but the fact travels")

	// Signed in already, the window closes at once: on to the close page,
	// the provider not asked again.
	status, _, body = ssoStart(t, browser, srv.URL, url.Values{"return_to": {"/api/auth/oidc/done"}})
	assert.Equal(t, http.StatusOK, status)
	assert.Contains(t, body, `BroadcastChannel("filex-sso")`)
	assert.Len(t, idp.Authorizes(), 1)
}

func TestSSOReturn_NoSSOAtAllStillGoesBack(t *testing.T) {
	srv, _, _, _, _ := liveServer(t, func(d *api.Deps) { d.ReturnOrigins = returnto.NewOrigins([]string{ssoPortal}) })
	browser := ssoBrowser(t, srv.URL)
	status, loc, _ := ssoStart(t, browser, srv.URL, url.Values{"return_to": {ssoPortal + "/go"}})
	assert.Equal(t, http.StatusSeeOther, status)
	assert.Equal(t, ssoPortal+"/go?filex_sso=failed", loc, "an install without SSO does not stop the chain")
}

// A round whose account's tenant has an address of its own ends there (the
// handoff ticket): the return travels in the ticket, and the tenant's address
// answers it to its sign-in page, which goes on to it.
func TestSSOReturn_TheHandoffCarriesTheReturn(t *testing.T) {
	srv, client, store := testutil.NewTestServerWith(t, func(c *config.Config) {
		c.MultiTenant = true
		c.SecretKey = liveTestKey
	}, func(d *api.Deps) { d.ReturnOrigins = returnto.NewOrigins([]string{ssoPortal}) })
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)
	base := srv.URL
	idp := fakeidp.New(t, fakeidp.WithClient("acme-files", "acme-secret"))
	idp.SignIn("ayse@acme.example", "ayse-1")
	_, err := store.CreateProvider(context.Background(), &model.Provider{
		Slug: "acme", Name: "Acme", Enabled: true, Host: "files.acme.example", AuthType: model.AuthTypeOIDC,
		OIDCIssuer: idp.Issuer(), OIDCClientID: "acme-files", OIDCClientSecret: "acme-secret",
		OIDCRedirectURL: base + "/api/auth/oidc/callback",
	})
	require.NoError(t, err)

	b := browser(base)
	resp, err := b.Get(base + "/api/auth/oidc/start?" + url.Values{"instance": {"tenant"}, "realm": {"acme"}, "return_to": {ssoPortal + "/next"}}.Encode())
	require.NoError(t, err)
	raw := string(readAll(t, resp))
	require.Equal(t, http.StatusOK, resp.StatusCode, raw)
	mm := bounceTarget.FindStringSubmatch(raw)
	require.Len(t, mm, 2, raw)
	target := html.UnescapeString(mm[1])
	require.True(t, strings.HasPrefix(target, "http://files.acme.example/admin/login#handoff="), target)

	code := strings.TrimPrefix(target[strings.Index(target, "#"):], "#handoff=")
	req, _ := http.NewRequest(http.MethodPost, base+"/api/auth/handoff", strings.NewReader(`{"code":"`+code+`"}`))
	req.Host = "files.acme.example"
	req.Header.Set("Content-Type", "application/json")
	hr, err := browser(base).Do(req)
	require.NoError(t, err)
	body := string(readAll(t, hr))
	require.Equal(t, http.StatusOK, hr.StatusCode, body)
	assert.Contains(t, body, `"return_to":"`+ssoPortal+`/next"`)
}
