package handlers_test

// Connecting an app with "Allow" (task #370): the redirect delivery of the
// desktop sign-in flow - POST /api/auth/connect/check, /complete and
// /exchange - and what it changed for the desktop's deep link.
//
// What these hold:
//   - no token exists before the exchange, for either kind (a code nobody
//     collects leaves nothing behind);
//   - a redirect is parked only with the person's `allow`, and the code goes
//     only to an address the rules accept (https, http only for this machine,
//     no fragment, on the list - and with an empty list no app connects);
//   - the code is one use, bound to its state, challenge and address;
//   - the token is a person's, `connect`, with what the app asked trimmed to
//     what the person may hold, never admin; a viewer's is read only;
//   - an API token cannot connect anything, and access.api decides.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	apitoken "github.com/brf-tech/filex/backend/internal/auth/drivers/apitoken"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/returnto"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

const connectCB = "https://mail.example.test/tr/plugins/oauth/callback"

// connectOrigin is connectCB's origin on the trusted return addresses: an
// app connects only back to a listed origin (0.63, secure by default).
const connectOrigin = "https://mail.example.test"

func connServer(t *testing.T, origins ...string) (*httptest.Server, db.Store) {
	t.Helper()
	srv, _, store := testutil.NewTestServerWith(t, nil, func(d *api.Deps) {
		d.ReturnOrigins = returnto.NewOrigins(origins)
	})
	return srv, store
}

// connectPKCE is an app's verifier, its challenge and a state.
func connectPKCE(t *testing.T) (verifier, challenge, state string) {
	t.Helper()
	verifier = "v-" + strings.Repeat(randToken(t), 3)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:]), "st-" + randToken(t)
}

func connectPost(t *testing.T, c *http.Client, u string, body map[string]any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	resp, err := c.Post(u, "application/json", strings.NewReader(string(raw)))
	require.NoError(t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	if out == nil {
		out = map[string]any{"_raw": string(b)}
	}
	return resp.StatusCode, out
}

func connectExchange(t *testing.T, srvURL string, body map[string]any) (int, map[string]any) {
	t.Helper()
	return connectPost(t, &http.Client{}, srvURL+"/api/auth/connect/exchange", body)
}

func connTokens(t *testing.T, store db.Store, uid int64) []*model.APIToken {
	t.Helper()
	rows, err := store.ListAPITokensByUser(context.Background(), uid)
	require.NoError(t, err)
	return rows
}

func connectAudits(t *testing.T, store db.Store, action string) int {
	t.Helper()
	_, n, err := store.ListAuditFiltered(context.Background(), nil, action, nil, nil, 10, 0)
	require.NoError(t, err)
	return int(n)
}

func TestConnect_AnAllowedAppGetsAPersonalTokenAtTheExchange(t *testing.T) {
	srv, store := connServer(t, connectOrigin)
	client, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "con-user@test.local")
	verifier, challenge, state := connectPKCE(t)

	// The consent step's question: what it would give, where Cancel goes.
	st, chk := connectPost(t, client, srv.URL+"/api/auth/connect/check", map[string]any{
		"state": state, "redirect_uri": connectCB, "name": "Bulwark" + string(rune(0x202e)) + " Mail\n", "scope": "read,write",
	})
	require.Equal(t, http.StatusOK, st, "%v", chk)
	assert.Equal(t, "mail.example.test", chk["host"])
	assert.Equal(t, "Bulwark Mail", chk["name"], "the name a person reads: no control or direction characters")
	assert.Equal(t, "con-user@test.local", chk["email"])
	assert.Equal(t, "read,write", chk["scope"])
	assert.Equal(t, []any{"read", "write"}, chk["verbs"])
	assert.Equal(t, connectCB+"?"+url.Values{"error": {"access_denied"}, "state": {state}}.Encode(), chk["deny_url"])
	assert.Empty(t, connTokens(t, store, uid), "the question mints nothing")

	st, done := connectPost(t, client, srv.URL+"/api/auth/connect/complete", map[string]any{
		"state": state, "challenge": challenge, "redirect_uri": connectCB, "name": "Bulwark Mail", "scope": "read,write", "allow": true,
	})
	require.Equal(t, http.StatusOK, st, "%v", done)
	code, _ := done["code"].(string)
	require.Len(t, code, 64, "32 random bytes")
	assert.Equal(t, connectCB+"?"+url.Values{"code": {code}, "state": {state}}.Encode(), done["redirect"])
	assert.Empty(t, connTokens(t, store, uid), "the token is minted at the exchange, not before")
	assert.Equal(t, 1, connectAudits(t, store, "auth.connect_allowed"))

	st, got := connectExchange(t, srv.URL, map[string]any{"state": state, "code": code, "verifier": verifier, "redirect_uri": connectCB})
	require.Equal(t, http.StatusOK, st, "%v", got)
	token, _ := got["token"].(string)
	require.NotEmpty(t, token)
	assert.Equal(t, "con-user@test.local", got["email"], "the shape the app's credential proxy captures: {token, email}")

	rows := connTokens(t, store, uid)
	require.Len(t, rows, 1)
	assert.Equal(t, model.TokenKindUser, rows[0].Kind)
	assert.Equal(t, model.TokenSourceConnect, rows[0].Source)
	assert.Equal(t, "read,write", rows[0].Scopes)
	assert.Equal(t, "Bulwark Mail (mail.example.test)", rows[0].Label)
	assert.Equal(t, 1, connectAudits(t, store, "auth.connect_token_issued"))

	// The token works, and its owner sees it among the API keys.
	st, body := callWithToken(t, http.MethodGet, srv.URL+"/api/auth/me", token, "")
	assert.Equal(t, http.StatusOK, st, body)
	st, body = callWithToken(t, http.MethodGet, srv.URL+"/api/tokens", token, "")
	assert.Equal(t, http.StatusOK, st, body)
	assert.Contains(t, body, "Bulwark Mail (mail.example.test)")

	// One use.
	st, _ = connectExchange(t, srv.URL, map[string]any{"state": state, "code": code, "verifier": verifier, "redirect_uri": connectCB})
	assert.Equal(t, http.StatusBadRequest, st, "a spent code")
	assert.Len(t, connTokens(t, store, uid), 1)
}

func TestConnect_NothingIsParkedWithoutAllow(t *testing.T) {
	srv, store := connServer(t, connectOrigin)
	client, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "con-noallow@test.local")
	verifier, challenge, state := connectPKCE(t)
	st, out := connectPost(t, client, srv.URL+"/api/auth/connect/complete", map[string]any{
		"state": state, "challenge": challenge, "redirect_uri": connectCB, "name": "App",
	})
	assert.Equal(t, http.StatusBadRequest, st)
	assert.Equal(t, "connect_consent_required", out["error"])
	assert.NotEmpty(t, out["message"], "the sentence is in the catalogue")
	assert.NotContains(t, out, "code")
	st, _ = connectExchange(t, srv.URL, map[string]any{"state": state, "code": strings.Repeat("0", 64), "verifier": verifier, "redirect_uri": connectCB})
	assert.Equal(t, http.StatusBadRequest, st, "nothing waits under that state")
	assert.Empty(t, connTokens(t, store, uid))
	// The desktop's route with a redirect: the same rule (the same handler).
	st, out = connectPost(t, client, srv.URL+"/api/auth/desktop/complete", map[string]any{
		"state": state, "challenge": challenge, "redirect_uri": connectCB,
	})
	assert.Equal(t, http.StatusBadRequest, st)
	assert.Equal(t, "connect_consent_required", out["error"])
}

func TestConnect_TheCodeIsBoundToItsStateChallengeAndAddress(t *testing.T) {
	srv, store := connServer(t, connectOrigin)
	client, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "con-bound@test.local")
	park := func() (string, string, string) {
		verifier, challenge, state := connectPKCE(t)
		st, done := connectPost(t, client, srv.URL+"/api/auth/connect/complete", map[string]any{
			"state": state, "challenge": challenge, "redirect_uri": connectCB, "scope": "read", "allow": true,
		})
		require.Equal(t, http.StatusOK, st, "%v", done)
		return verifier, state, done["code"].(string)
	}
	for name, mutate := range map[string]func(m map[string]any){
		"another address":     func(m map[string]any) { m["redirect_uri"] = "https://evil.example/cb" },
		"no address":          func(m map[string]any) { delete(m, "redirect_uri") },
		"a wrong verifier":    func(m map[string]any) { m["verifier"] = m["verifier"].(string) + "x" },
		"a wrong code":        func(m map[string]any) { m["code"] = strings.Repeat("a", 64) },
		"the desktop's route": nil,
	} {
		t.Run(name, func(t *testing.T) {
			verifier, state, code := park()
			body := map[string]any{"state": state, "code": code, "verifier": verifier, "redirect_uri": connectCB}
			u := srv.URL + "/api/auth/connect/exchange"
			if mutate != nil {
				mutate(body)
			} else {
				// The deep link's door takes a redirect grant only with its address.
				delete(body, "redirect_uri")
				u = srv.URL + "/api/auth/desktop/exchange"
			}
			st, _ := connectPost(t, &http.Client{}, u, body)
			assert.Equal(t, http.StatusForbidden, st)
			// Spent whatever the outcome: the right request now finds nothing.
			st, _ = connectExchange(t, srv.URL, map[string]any{"state": state, "code": code, "verifier": verifier, "redirect_uri": connectCB})
			assert.Equal(t, http.StatusBadRequest, st)
		})
	}
	assert.Empty(t, connTokens(t, store, uid), "no refused exchange minted anything")
	assert.Positive(t, connectAudits(t, store, "auth.connect_exchange_refused"), "the owner can see that somebody tried")
}

func TestConnect_TheAddressRules(t *testing.T) {
	srv, store := connServer(t, connectOrigin, "http://127.0.0.1:43123", "http://localhost:8080")
	client, _, _ := desktopSession(t, srv.URL, store, model.RoleUser, "con-rules@test.local")
	_, _, state := connectPKCE(t)
	for raw, code := range map[string]string{
		"http://mail.example.test/cb":         "connect_redirect_invalid",
		"https://mail.example.test/cb#x":      "connect_redirect_invalid",
		"https://user@mail.example.test/cb":   "connect_redirect_invalid",
		"https://mail.example.test\\@evil/cb": "connect_redirect_invalid",
		"filex://auth":                        "connect_redirect_invalid",
		"/relative":                           "connect_redirect_invalid",
	} {
		st, out := connectPost(t, client, srv.URL+"/api/auth/connect/check", map[string]any{"state": state, "redirect_uri": raw})
		assert.Equal(t, http.StatusBadRequest, st, raw)
		assert.Equal(t, code, out["error"], raw)
	}
	// Only the listed origins, compared parsed; http only for this machine.
	for _, ok := range []string{"http://127.0.0.1:43123/cb", "http://localhost:8080/cb", connectCB} {
		st, out := connectPost(t, client, srv.URL+"/api/auth/connect/check", map[string]any{"state": state, "redirect_uri": ok})
		assert.Equal(t, http.StatusOK, st, "%s %v", ok, out)
	}
	for _, raw := range []string{"https://mail.example.test.evil.example/cb", "http://127.0.0.1:43124/cb", "https://other.example.test/cb"} {
		st, out := connectPost(t, client, srv.URL+"/api/auth/connect/check", map[string]any{"state": state, "redirect_uri": raw})
		assert.Equal(t, http.StatusBadRequest, st, raw)
		assert.Equal(t, "connect_redirect_not_listed", out["error"], raw)
	}
	st, out := connectPost(t, client, srv.URL+"/api/auth/connect/check", map[string]any{"state": state, "redirect_uri": "https://mail.example.test.evil.example/cb"})
	assert.Equal(t, http.StatusBadRequest, st)
	assert.Contains(t, out["message"], "mail.example.test.evil.example", "the sentence names the host")
}

// Secure by default (0.63, the owner's decision on task #370): with no trusted
// return address at all, no app connects - the consent question is never
// answered, nothing is parked, and the refusal names the host and where an
// administrator turns it on. A bad address still says why it is bad, and the
// desktop app's deep link does not need the list.
func TestConnect_AnEmptyListConnectsNoApp(t *testing.T) {
	srv, store := connServer(t)
	client, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "con-nolist@test.local")
	verifier, challenge, state := connectPKCE(t)

	st, out := connectPost(t, client, srv.URL+"/api/auth/connect/check", map[string]any{"state": state, "redirect_uri": connectCB, "name": "Bulwark Mail"})
	assert.Equal(t, http.StatusForbidden, st, "%v", out)
	assert.Equal(t, "connect_not_enabled", out["error"])
	assert.Contains(t, out["message"], "mail.example.test", "the sentence names the host")
	assert.Contains(t, out["message"], "Trusted return addresses", "the sentence says where it is turned on")
	assert.NotContains(t, out, "deny_url", "nothing to answer")

	st, out = connectPost(t, client, srv.URL+"/api/auth/connect/complete", map[string]any{
		"state": state, "challenge": challenge, "redirect_uri": connectCB, "name": "Bulwark Mail", "scope": "read", "allow": true,
	})
	assert.Equal(t, http.StatusForbidden, st, "%v", out)
	assert.Equal(t, "connect_not_enabled", out["error"])
	assert.NotContains(t, out, "code", "nothing is parked")
	st, out = connectExchange(t, srv.URL, map[string]any{"state": state, "code": strings.Repeat("0", 64), "verifier": verifier, "redirect_uri": connectCB})
	assert.Equal(t, http.StatusForbidden, st, "%v", out)
	assert.Equal(t, "connect_not_enabled", out["error"])
	assert.Equal(t, 0, connectAudits(t, store, "auth.connect_allowed"))

	// An app's probe of the door (an empty request) learns it is closed, in
	// words that name no host it was not given; the desktop's door is open.
	st, out = connectExchange(t, srv.URL, map[string]any{})
	assert.Equal(t, http.StatusForbidden, st, "%v", out)
	assert.Equal(t, "connect_not_enabled", out["error"])
	assert.Contains(t, out["message"], "Trusted return addresses")
	st, out = connectPost(t, &http.Client{}, srv.URL+"/api/auth/desktop/exchange", map[string]any{})
	assert.Equal(t, http.StatusBadRequest, st, "the desktop's door answers as before: %v", out)

	st, out = connectPost(t, client, srv.URL+"/api/auth/connect/check", map[string]any{"state": state, "redirect_uri": "https://mail.example.test/cb#x"})
	assert.Equal(t, http.StatusBadRequest, st)
	assert.Equal(t, "connect_redirect_invalid", out["error"], "the shape is judged first: %v", out)

	// The deep link is the desktop app's own door, and needs no list.
	_, dchallenge, dstate := connectPKCE(t)
	st, done := connectPost(t, client, srv.URL+"/api/auth/desktop/complete", map[string]any{"state": dstate, "challenge": dchallenge})
	assert.Equal(t, http.StatusOK, st, "%v", done)
	assert.Empty(t, connTokens(t, store, uid), "no key exists before an exchange")

	// With a list the door is open again (a second server: last, since it
	// takes the first one's sessions with it).
	listed, _ := connServer(t, connectOrigin)
	st, out = connectExchange(t, listed.URL, map[string]any{})
	assert.Equal(t, http.StatusBadRequest, st, "with a list the door is open: %v", out)
}

func TestConnect_WhatTheAppAsksIsTrimmed(t *testing.T) {
	srv, store := connServer(t, connectOrigin)
	user, _, _ := desktopSession(t, srv.URL, store, model.RoleUser, "con-scope@test.local")
	viewer, _, _ := desktopSession(t, srv.URL, store, model.RoleViewer, "con-viewer@test.local")
	_, _, state := connectPKCE(t)
	for _, tc := range []struct {
		who   *http.Client
		asked string
		want  string
	}{
		{user, "read,write,delete", "read,write,delete"},
		{user, "read write admin", "read,write"},
		{user, "", "read"},
		{user, "write", "read,write"},
		{user, "read,comments", "read,comments:rw"},
		{user, "read,root:Files://x", "read"},
		{viewer, "read,write,delete,admin,comments", "read"},
	} {
		st, out := connectPost(t, tc.who, srv.URL+"/api/auth/connect/check", map[string]any{"state": state, "redirect_uri": connectCB, "scope": tc.asked})
		require.Equal(t, http.StatusOK, st, "%v", out)
		assert.Equal(t, tc.want, out["scope"], "asked %q", tc.asked)
	}
}

func TestConnect_OnlyABrowserSessionWithAccessAPI(t *testing.T) {
	srv, store := connServer(t, connectOrigin)
	client, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "con-perm@test.local")
	_, challenge, state := connectPKCE(t)
	plain := "tok_" + randToken(t)
	_, err := store.CreateAPIToken(context.Background(), &model.APIToken{
		UserID: uid, Label: "cli", TokenHash: apitoken.HashToken(plain), Scopes: "read,write,delete", Kind: model.TokenKindUser,
	})
	require.NoError(t, err)
	body := `{"state":"` + state + `","challenge":"` + challenge + `","redirect_uri":"` + connectCB + `","allow":true}`
	for _, path := range []string{"/api/auth/connect/check", "/api/auth/connect/complete"} {
		st, raw := callWithToken(t, http.MethodPost, srv.URL+path, plain, body)
		assert.Equal(t, http.StatusForbidden, st, raw)
		assert.Contains(t, raw, "session_required", path)
	}

	require.NoError(t, store.SetUserPermissionOverrides(context.Background(), uid, map[string]string{string(perm.AccessAPI): model.PermDeny}, nil))
	st, out := connectPost(t, client, srv.URL+"/api/auth/connect/check", map[string]any{"state": state, "redirect_uri": connectCB})
	assert.Equal(t, http.StatusForbidden, st, "%v", out)
	assert.Equal(t, "permission_denied", out["error"])
	st, out = connectPost(t, client, srv.URL+"/api/auth/connect/complete", map[string]any{"state": state, "challenge": challenge, "redirect_uri": connectCB, "allow": true})
	assert.Equal(t, http.StatusForbidden, st, "%v", out)
	assert.Len(t, connTokens(t, store, uid), 1, "only the CLI token")
}

func TestDesktopPairing_TheTokenIsMintedAtTheExchange(t *testing.T) {
	srv, store := connServer(t)
	client, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "desk-late@test.local")
	verifier, challenge, state := connectPKCE(t)
	st, done := connectPost(t, client, srv.URL+"/api/auth/desktop/complete", map[string]any{"state": state, "challenge": challenge, "label": "filex desktop - test"})
	require.Equal(t, http.StatusOK, st, "%v", done)
	assert.NotContains(t, done, "redirect", "the deep link is the desktop's own: no address")
	assert.Empty(t, connTokens(t, store, uid), "an abandoned pairing leaves nothing behind")

	// The deep link's code is not taken through the redirect door's rule.
	st, _ = connectExchange(t, srv.URL, map[string]any{"state": state, "code": done["code"], "verifier": verifier, "redirect_uri": connectCB})
	assert.Equal(t, http.StatusForbidden, st)
	assert.Empty(t, connTokens(t, store, uid))

	_, challenge, state = connectPKCE(t)
	verifier2 := "v-" + strings.Repeat(randToken(t), 3)
	sum := sha256.Sum256([]byte(verifier2))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	st, done = connectPost(t, client, srv.URL+"/api/auth/desktop/complete", map[string]any{"state": state, "challenge": challenge})
	require.Equal(t, http.StatusOK, st)
	st, got := connectPost(t, &http.Client{}, srv.URL+"/api/auth/desktop/exchange", map[string]any{"state": state, "code": done["code"], "verifier": verifier2})
	require.Equal(t, http.StatusOK, st, "%v", got)
	rows := connTokens(t, store, uid)
	require.Len(t, rows, 1)
	assert.Equal(t, model.TokenSourceDesktop, rows[0].Source)
	assert.Equal(t, "filex desktop", rows[0].Label)
}
