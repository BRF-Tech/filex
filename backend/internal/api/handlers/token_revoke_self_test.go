package handlers_test

// Task #454 (the phone app's plan, shared code point 4): a pairing is listed
// under the client's own name, and an app's "Sign out" ends its key on the
// server too.
//
// What these guard, measured on the phone app's proof of concept: every
// pairing was listed as "filex desktop - <navigator.platform>" (a phone read
// "filex desktop - Linux armv81"), and signing out only forgot the key on the
// device - a reinstall left three live keys on the server.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apitoken "github.com/brf-tech/filex/backend/internal/auth/drivers/apitoken"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// pairLabelled runs both halves of a deep-link pairing with the given label
// (what the page sends: the app's `client`) and returns the token handed over.
func pairLabelled(t *testing.T, srvURL string, client *http.Client, label string) string {
	t.Helper()
	verifier := "desktop-verifier-" + randToken(t)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	state := "state-" + randToken(t)
	body, err := json.Marshal(map[string]string{"state": state, "challenge": challenge, "label": label})
	require.NoError(t, err)
	st, out := postWith(t, client)(srvURL+"/api/auth/desktop/complete", string(body))
	require.Equal(t, http.StatusOK, st, "complete: %s", out)
	var parked struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &parked))
	ex, err := json.Marshal(map[string]string{"state": state, "code": parked.Code, "verifier": verifier})
	require.NoError(t, err)
	resp, err := (&http.Client{}).Post(srvURL+"/api/auth/desktop/exchange", "application/json", strings.NewReader(string(ex)))
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusOK, resp.StatusCode, "exchange: %s", raw)
	var handed struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(raw, &handed))
	require.NotEmpty(t, handed.Token)
	return handed.Token
}

// bearerCall sends one request with `Authorization: Bearer <token>`, the
// header the apps use, on a client without a cookie jar.
func bearerCall(t *testing.T, method, url, token string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{}).Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// seedScopedToken writes a token row of the given kind and scopes.
func seedScopedToken(t *testing.T, store db.Store, userID int64, kind, scopes, label string) (string, *model.APIToken) {
	t.Helper()
	plain := "tok_" + randToken(t)
	row, err := store.CreateAPIToken(context.Background(), &model.APIToken{
		UserID: userID, Label: label, TokenHash: apitoken.HashToken(plain), Scopes: scopes, Kind: kind,
	})
	require.NoError(t, err)
	return plain, row
}

func tokenIDs(t *testing.T, store db.Store, userID int64) map[int64]string {
	t.Helper()
	rows, err := store.ListAPITokensByUser(context.Background(), userID)
	require.NoError(t, err)
	out := map[int64]string{}
	for _, r := range rows {
		out[r.ID] = r.Label
	}
	return out
}

func TestDesktopPairing_ListedUnderTheClientsOwnName(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	client, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "pair-name@test.local")

	rlo := string(rune(0x202e))
	bell := string(rune(0x07))
	long := strings.Repeat("x", 200)
	for _, tc := range []struct{ name, label, want string }{
		{"the app's own name", "filex Android - Google Pixel 8", "filex Android - Google Pixel 8"},
		{"spaces collapsed, ends trimmed", "  filex   desktop -\tWindows  ", "filex desktop - Windows"},
		{"no control or format characters", "filex " + rlo + "Android" + bell + " - X", "filex Android - X"},
		{"nothing usable", rlo + "  " + bell, "filex desktop"},
		{"nothing sent", "", "filex desktop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := tokenIDs(t, store, uid)
			pairLabelled(t, srv.URL, client, tc.label)
			after := tokenIDs(t, store, uid)
			require.Len(t, after, len(before)+1)
			for id, label := range after {
				if _, old := before[id]; !old {
					assert.Equal(t, tc.want, label)
				}
			}
		})
	}

	t.Run("a long name is cut to 80 characters", func(t *testing.T) {
		before := tokenIDs(t, store, uid)
		pairLabelled(t, srv.URL, client, "filex Android - "+long)
		for id, label := range tokenIDs(t, store, uid) {
			if _, old := before[id]; !old {
				assert.Equal(t, 80, utf8.RuneCountInString(label), "label %q", label)
				assert.True(t, strings.HasPrefix(label, "filex Android - x"))
			}
		}
	})
}

func TestRevokeSelf_APairedAppSignsOutForGood(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	client, uid, _ := desktopSession(t, srv.URL, store, model.RoleUser, "pair-revoke@test.local")
	keep := pairLabelled(t, srv.URL, client, "filex desktop - Windows (OFFICE)")
	phone := pairLabelled(t, srv.URL, client, "filex Android - Google Pixel 8")
	require.Len(t, tokenIDs(t, store, uid), 2)

	st, body := bearerCall(t, http.MethodGet, srv.URL+"/api/auth/me", phone)
	require.Equal(t, http.StatusOK, st, "the key works before: %s", body)

	st, body = bearerCall(t, http.MethodDelete, srv.URL+"/api/auth/token", phone)
	require.Equal(t, http.StatusOK, st, "body: %s", body)
	var out struct {
		OK bool  `json:"ok"`
		ID int64 `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &out))
	assert.True(t, out.OK)
	assert.NotZero(t, out.ID)

	left := tokenIDs(t, store, uid)
	require.Len(t, left, 1, "only the key that called ended")
	_, gone := left[out.ID]
	assert.False(t, gone, "the answered id is the key that ended")
	for _, label := range left {
		assert.Equal(t, "filex desktop - Windows (OFFICE)", label)
	}

	st, _ = bearerCall(t, http.MethodGet, srv.URL+"/api/auth/me", phone)
	assert.Equal(t, http.StatusUnauthorized, st, "the ended key opens nothing")
	st, _ = bearerCall(t, http.MethodDelete, srv.URL+"/api/auth/token", phone)
	assert.Equal(t, http.StatusUnauthorized, st, "a second sign-out finds the key already gone")
	st, body = bearerCall(t, http.MethodGet, srv.URL+"/api/auth/me", keep)
	assert.Equal(t, http.StatusOK, st, "the other device keeps its key: %s", body)

	entries, err := store.ListAuditRecent(context.Background(), 50)
	require.NoError(t, err)
	found := false
	for _, e := range entries {
		if e.Action == "auth.token_revoked_self" {
			found = true
			require.NotNil(t, e.UserID)
			assert.Equal(t, uid, *e.UserID)
			assert.Equal(t, "filex Android - Google Pixel 8", e.Metadata["label"])
			assert.Equal(t, model.TokenSourceDesktop, e.Metadata["source"])
		}
	}
	assert.True(t, found, "the sign-out is in the audit log")
}

func TestRevokeSelf_APersonsReadKeyEndsItself(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	uid, _ := testutil.SeedAdminUser(t, store)
	plain, row := seedScopedToken(t, store, uid, model.TokenKindUser, "read", "my read key")

	st, body := bearerCall(t, http.MethodDelete, srv.URL+"/api/auth/token", plain)
	require.Equal(t, http.StatusOK, st, "a `read` key may end itself: %s", body)
	_, still := tokenIDs(t, store, uid)[row.ID]
	assert.False(t, still)
}

func TestRevokeSelf_AnAppKeyIsRefused(t *testing.T) {
	srv, _, store := testutil.NewTestServer(t)
	uid, _ := testutil.SeedAdminUser(t, store)
	plain, row := seedScopedToken(t, store, uid, model.TokenKindApp, "read,write,delete", "the proxy's key")

	st, body := bearerCall(t, http.MethodDelete, srv.URL+"/api/auth/token", plain)
	require.Equal(t, http.StatusForbidden, st, "body: %s", body)
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &out))
	assert.Equal(t, "app_token", out["reason"])
	_, still := tokenIDs(t, store, uid)[row.ID]
	assert.True(t, still, "an integration's key is the administrator's to retire")
}

func TestRevokeSelf_ASessionHasNoKeyToEnd(t *testing.T) {
	srv, client, store := testutil.NewTestServer(t)
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)

	req, err := http.NewRequest(http.MethodDelete, srv.URL+"/api/auth/token", nil)
	require.NoError(t, err)
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode, "body: %s", raw)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	assert.Equal(t, "token_required", out["reason"])

	st, body := func() (int, string) {
		r, err := client.Get(srv.URL + "/api/auth/me")
		require.NoError(t, err)
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b)
	}()
	assert.Equal(t, http.StatusOK, st, "the session itself is untouched: %s", body)
}

func TestCapabilities_SayTheKeyMayEndItself(t *testing.T) {
	srv, _, _ := testutil.NewTestServer(t)
	resp, err := (&http.Client{}).Get(srv.URL + "/api/files/capabilities")
	require.NoError(t, err)
	defer resp.Body.Close()
	var caps map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&caps))
	assert.Equal(t, true, caps["token_self_revoke"], "an anonymous probe learns it before signing in")
}
