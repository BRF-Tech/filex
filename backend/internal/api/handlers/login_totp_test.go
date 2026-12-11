package handlers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"

	authlocal "github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/sealstore"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// TestLoginTOTPEnforcement verifies that once a user has TOTP enabled, the
// password alone is no longer sufficient — a valid second factor is required
// and no session cookie is issued otherwise.
func TestLoginTOTPEnforcement(t *testing.T) {
	srv, client, store := testutil.NewTestServer(t)
	ctx := context.Background()

	email, password := testutil.SeedAdmin(t, store)
	u, err := store.GetUserByEmail(ctx, email)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}

	const secret = "JBSWY3DPEHPK3PXP" // valid base32, no padding
	if err := store.SetTotpPendingSecret(ctx, u.ID, secret, []string{"AAAAA-BBBBB"}); err != nil {
		t.Fatalf("set pending: %v", err)
	}
	if err := store.ActivateTotp(ctx, u.ID); err != nil {
		t.Fatalf("activate: %v", err)
	}

	login := func(body map[string]string) (*http.Response, bool) {
		t.Helper()
		raw, _ := json.Marshal(body)
		resp, err := client.Post(srv.URL+"/api/auth/login", "application/json", bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("login post: %v", err)
		}
		hasCookie := false
		for _, c := range resp.Cookies() {
			if c.Name == authlocal.SessionCookieName && c.Value != "" {
				hasCookie = true
			}
		}
		return resp, hasCookie
	}

	// 1. Correct password, NO code → rejected, no cookie.
	resp, cookie := login(map[string]string{"email": email, "password": password})
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || cookie {
		t.Fatalf("missing TOTP should be 401 with no cookie; got %d cookie=%v", resp.StatusCode, cookie)
	}

	// 2. Correct password, WRONG code → rejected.
	resp, cookie = login(map[string]string{"email": email, "password": password, "totp": "000000"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || cookie {
		t.Fatalf("wrong TOTP should be 401 with no cookie; got %d cookie=%v", resp.StatusCode, cookie)
	}

	// 3. Correct password + valid live code → success + cookie.
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatalf("generate code: %v", err)
	}
	resp, cookie = login(map[string]string{"email": email, "password": password, "totp": code})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !cookie {
		t.Fatalf("valid TOTP should be 200 with cookie; got %d cookie=%v", resp.StatusCode, cookie)
	}
}

// TestLoginNoTOTPUnaffected confirms users without TOTP still log in with
// just email + password.
func TestLoginNoTOTPUnaffected(t *testing.T) {
	srv, client, store := testutil.NewTestServer(t)
	testutil.SeedRegularUser(t, store, "plain@test.local", "PlainPass!1")

	raw, _ := json.Marshal(map[string]string{"email": "plain@test.local", "password": "PlainPass!1"})
	resp, err := client.Post(srv.URL+"/api/auth/login", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
}

// With FILEX_SECRET_KEY the two-factor secret is stored sealed and the
// recovery codes as their digests (internal/sealstore), and sign-in with a
// code works as before; without the key the secret is stored as it was and
// sign-in works the same. The session the sign-in opens is kept by its
// token's digest either way (db.SessionDigest).
func TestLoginTOTP_TheSecretAtRest(t *testing.T) {
	for _, key := range []string{"login-totp-test-key", ""} {
		t.Run("key "+map[bool]string{true: "set", false: "unset"}[key != ""], func(t *testing.T) {
			srv, client, store := testutil.NewTestServerCfg(t, func(c *config.Config) { c.SecretKey = key })
			ctx := context.Background()
			email, password := testutil.SeedAdmin(t, store)
			u, err := store.GetUserByEmail(ctx, email)
			require.NoError(t, err)
			const secret = "JBSWY3DPEHPK3PXP"
			require.NoError(t, store.SetTotpPendingSecret(ctx, u.ID, secret, []string{"AAAAA-BBBBB"}))
			require.NoError(t, store.ActivateTotp(ctx, u.ID))

			ru, err := db.Innermost(store).GetUser(ctx, u.ID)
			require.NoError(t, err)
			require.Equal(t, key != "", strings.HasPrefix(ru.TOTPSecret, "enc:v1:"), "%q", ru.TOTPSecret)
			require.Equal(t, []string{sealstore.RecoveryCodeDigest("AAAAA-BBBBB")}, ru.TOTPRecoveryCodes)

			code, err := totp.GenerateCode(secret, time.Now())
			require.NoError(t, err)
			raw, _ := json.Marshal(map[string]string{"email": email, "password": password, "totp": code})
			resp, err := client.Post(srv.URL+"/api/auth/login", "application/json", bytes.NewReader(raw))
			require.NoError(t, err)
			resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			var cookie string
			for _, c := range resp.Cookies() {
				if c.Name == authlocal.SessionCookieName {
					cookie = c.Value
				}
			}
			require.NotEmpty(t, cookie)
			s, err := store.GetSessionByToken(ctx, cookie)
			require.NoError(t, err)
			require.Equal(t, u.ID, s.UserID)
			_, err = store.GetSessionByToken(ctx, db.SessionDigest(cookie))
			require.Error(t, err, "what the database holds opens nothing")
		})
	}
}
